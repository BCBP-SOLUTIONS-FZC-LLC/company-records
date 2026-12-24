// Package transit adapts the platform encryption library to the service's encryption port: sealing and opening of the
// protected object of a row, the keyed contact hash and the latest key version under the tenant's erasure key
// (LLD §6.2). The restore epoch entry is read by Epoch, independent of the library.
package transit

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-encryption/pkg/encerr"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-encryption/pkg/field"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-encryption/pkg/keys"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-encryption/pkg/lookup"
	enctransit "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-encryption/pkg/transit"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

var _ port.Encrypter = (*Client)(nil)

// Reasons of a failed decrypt.
const (
	reasonUnavailable     = "engine_unavailable"
	reasonKeyMissing      = "key_missing"
	reasonContextMismatch = "context_mismatch"
)

type Client struct {
	service   *enctransit.Client
	protector *field.Protector
	hasher    *lookup.Hasher
	metrics   port.Metrics
}

// New builds the library's transit client and the field and lookup helpers over it. Any failure is a configuration
// error of the library.
func New(tc enctransit.Config, fieldOpts []field.Option, opts ...enctransit.Option) (*Client, error) {
	service, err := enctransit.New(tc, opts...)
	if err != nil {
		return nil, err
	}
	protector, err := field.NewProtector(service, service, fieldOpts...)
	if err != nil {
		return nil, err
	}
	hasher, err := lookup.NewHasher(service)
	if err != nil {
		return nil, err
	}
	return &Client{service: service, protector: protector, hasher: hasher, metrics: port.NopMetrics{}}, nil
}

// WithMetrics sets where a failed decrypt is counted by reason (LLD §7.4).
func (c *Client) WithMetrics(m port.Metrics) *Client {
	c.metrics = m
	return c
}

// Service is the library's transit client, for its readiness probe.
func (c *Client) Service() *enctransit.Client { return c.service }

func (c *Client) Encrypt(ctx context.Context, tenantID uuid.UUID, table string, rowID uuid.UUID, plaintext []byte) (string, error) {
	binding, err := keys.NewBinding(tenantID, keys.PurposeRecords, table, rowID)
	if err != nil {
		return "", c.failed(err)
	}
	token, err := c.protector.Seal(ctx, binding, json.RawMessage(plaintext))
	if err != nil {
		return "", c.failed(err)
	}
	return string(token), nil
}

func (c *Client) Decrypt(ctx context.Context, tenantID uuid.UUID, items []port.Protected) ([][]byte, error) {
	if len(items) == 0 {
		return nil, nil
	}
	batch := make([]keys.DecryptItem, len(items))
	for i, it := range items {
		binding, err := keys.NewBinding(tenantID, keys.PurposeRecords, it.Table, it.RowID)
		if err != nil {
			return nil, c.failed(err)
		}
		batch[i] = keys.DecryptItem{Binding: binding, Ciphertext: it.Ciphertext}
	}
	results, err := c.protector.OpenBatch(ctx, batch)
	if err != nil {
		return nil, c.failedDecrypt(err)
	}
	out := make([][]byte, len(results))
	for i, r := range results {
		if r.Err != nil {
			for _, done := range results {
				clear(done.Plaintext)
			}
			return nil, c.failedDecrypt(r.Err)
		}
		out[i] = r.Plaintext
	}
	return out, nil
}

// Hash is the keyed hash of value under the given key version, written "v<n>:<digest>" (LLD §6.2 item 4).
func (c *Client) Hash(ctx context.Context, tenantID uuid.UUID, keyVersion int, value string) (string, error) {
	hash, err := c.hasher.HashAt(ctx, tenantID, keyVersion, []byte(value))
	if err != nil {
		return "", c.failed(err)
	}
	return hash, nil
}

// LatestKeyVersion reads the tenant key's latest version (LLD §6.2 item 4).
func (c *Client) LatestKeyVersion(ctx context.Context, tenantID uuid.UUID) (int, error) {
	version, err := c.hasher.LatestVersion(ctx, tenantID)
	if err != nil {
		return 0, c.failed(err)
	}
	return version, nil
}

// failed counts an absent tenant key and gives the answer of err.
func (c *Client) failed(err error) error {
	if encerr.KindOf(err) == encerr.KeyMissing {
		c.metrics.DecryptFailure(reasonKeyMissing)
	}
	return answer(err)
}

// failedDecrypt counts a failed decrypt once by its reason and gives the answer of err.
func (c *Client) failedDecrypt(err error) error {
	c.metrics.DecryptFailure(decryptReason(err))
	return answer(err)
}

func decryptReason(err error) string {
	kind := encerr.KindOf(err)
	if kind == encerr.KeyMissing {
		return reasonKeyMissing
	}
	if kind == encerr.ContextMismatch || kind == encerr.Tampered {
		return reasonContextMismatch
	}
	return reasonUnavailable
}

// answer maps a library error: a refused input is the route's validation error, a configuration fault is an internal
// error, and every runtime failure is 503 ENCRYPTION_UNAVAILABLE (LLD §6.2 item 7).
func answer(err error) error {
	kind := encerr.KindOf(err)
	if kind == encerr.InvalidInput {
		return errcode.Wrap(errcode.ValidationFailed, "", err)
	}
	if kind == encerr.Config {
		return errcode.Wrap(errcode.InternalError, "", err)
	}
	if kind == encerr.ContextMismatch || kind == encerr.Tampered {
		err = fmt.Errorf("%w: %w", port.ErrDamagedValue, err)
	}
	return errcode.Wrap(errcode.EncryptionUnavailable, "", err)
}
