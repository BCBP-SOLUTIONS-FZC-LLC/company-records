// Package protect seals and opens the encrypted object of a client or a vendor under the tenant's erasure key
// (LLD §6.2). The key service is called before a transaction begins and never inside it.
package protect

import (
	"context"
	"encoding/json"
	"maps"
	"slices"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/contact"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

// Sealed is an encrypted object with the keyed hashes of its contact addresses. Hashes is never nil.
type Sealed struct {
	Ciphertext string
	Hashes     []string
}

// Seal encrypts raw as the object of a row, bound to its tenant, table and row id (LLD §6.2 item 2). A nil raw is
// not kept. Each of emails is hashed under the latest key version (§2.3 item 1); none are hashed when there are none.
func Seal(ctx context.Context, crypto port.Encrypter, tenantID uuid.UUID, table string, rowID uuid.UUID, raw []byte, emails []string) (Sealed, error) {
	out := Sealed{Hashes: []string{}}
	if raw != nil {
		var err error
		if out.Ciphertext, err = crypto.Encrypt(ctx, tenantID, table, rowID, raw); err != nil {
			return Sealed{}, err
		}
	}
	if len(emails) == 0 {
		return out, nil
	}
	version, err := crypto.LatestKeyVersion(ctx, tenantID)
	if err != nil {
		return Sealed{}, err
	}
	for _, email := range emails {
		h, err := crypto.Hash(ctx, tenantID, version, email)
		if err != nil {
			return Sealed{}, err
		}
		out.Hashes = append(out.Hashes, h)
	}
	return out, nil
}

// findAttempts is how many searches Find makes while the key versions of the lookup move under it.
const findAttempts = 3

// Find hashes the address under each key version the tenant's lookup holds and under the key's latest, and reads the
// clients and vendors that hold any of the hashes (LLD §2.3 items 2 and 3). The hashes are every one searched with, and
// none when the lookup holds none.
func Find(ctx context.Context, finder port.ContactFinder, crypto port.Encrypter, tenantID uuid.UUID, email string) ([]string, []port.RecordRef, error) {
	versions, err := finder.KeyVersions(ctx, tenantID)
	if err != nil {
		return nil, nil, err
	}
	if len(versions) == 0 {
		return []string{}, nil, nil
	}
	latest, err := crypto.LatestKeyVersion(ctx, tenantID)
	if err != nil {
		return nil, nil, err
	}
	versions = append(versions, latest)
	address := contact.NormalizeEmail(email)
	hashed := map[int]string{}
	for range findAttempts {
		for _, v := range versions {
			if _, done := hashed[v]; done {
				continue
			}
			if hashed[v], err = crypto.Hash(ctx, tenantID, v, address); err != nil {
				return nil, nil, err
			}
		}
		hashes := make([]string, 0, len(hashed))
		for _, v := range slices.Sorted(maps.Keys(hashed)) {
			hashes = append(hashes, hashed[v])
		}
		refs, err := finder.Find(ctx, tenantID, hashes)
		if err != nil {
			return nil, nil, err
		}
		// A re-hash that committed during the search shows as a version not yet hashed (LLD §2.3 item 2, S3-8).
		if versions, err = finder.KeyVersions(ctx, tenantID); err != nil {
			return nil, nil, err
		}
		if !slices.ContainsFunc(versions, func(v int) bool { _, ok := hashed[v]; return !ok }) {
			return hashes, refs, nil
		}
	}
	return nil, nil, errcode.New(errcode.ServiceUnavailable, "The contact hashes kept changing while they were searched.")
}

// Open decrypts the object of a row into dst. A row that holds none leaves dst as it is.
func Open(ctx context.Context, crypto port.Encrypter, tenantID uuid.UUID, table string, rowID uuid.UUID, ciphertext string, dst any) error {
	if ciphertext == "" {
		return nil
	}
	plain, err := crypto.Decrypt(ctx, tenantID, []port.Protected{{Table: table, RowID: rowID, Ciphertext: ciphertext}})
	if err != nil {
		return err
	}
	if len(plain) != 1 {
		return errcode.New(errcode.InternalError, "")
	}
	if err := json.Unmarshal(plain[0], dst); err != nil {
		return errcode.Wrap(errcode.InternalError, "", err)
	}
	return nil
}
