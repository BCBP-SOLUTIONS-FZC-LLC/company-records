package transit

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/peer"
)

// KeyName is the name of the tenant's erasure key (LLD §6.2 item 1).
func (c *Client) KeyName(tenantID uuid.UUID) string {
	return strings.ReplaceAll(c.cfg.ErasureKeyTemplate, "{tenant_id}", tenantID.String())
}

// Hash is the engine's HMAC of value under the given key version, written "v<n>:<digest>" (LLD §6.2 item 4).
func (c *Client) Hash(ctx context.Context, tenantID uuid.UUID, keyVersion int, value string) (string, error) {
	var resp struct {
		Data struct {
			HMAC string `json:"hmac"`
		} `json:"data"`
	}
	err := c.operation(ctx, "hmac", tenantID, map[string]any{
		"input":       base64.StdEncoding.EncodeToString([]byte(value)),
		"key_version": keyVersion,
		"algorithm":   "sha2-256",
	}, &resp)
	if err != nil {
		return "", err
	}
	// The engine writes "vault:v<n>:<digest>".
	digest, ok := strings.CutPrefix(resp.Data.HMAC, fmt.Sprintf("vault:v%d:", keyVersion))
	if !ok || digest == "" {
		return "", unavailable(fmt.Errorf("transit hmac answered a value without version %d", keyVersion))
	}
	return fmt.Sprintf("v%d:%s", keyVersion, digest), nil
}

// LatestKeyVersion reads the tenant key's latest version (LLD §6.2 item 5).
func (c *Client) LatestKeyVersion(ctx context.Context, tenantID uuid.UUID) (int, error) {
	var resp struct {
		Data struct {
			LatestVersion int `json:"latest_version"`
		} `json:"data"`
	}
	path := fmt.Sprintf("/v1/%s/keys/%s", c.cfg.Mount, url.PathEscape(c.KeyName(tenantID)))
	if err := c.do(ctx, http.MethodGet, path, nil, &resp); err != nil {
		var se *peer.StatusError
		if errors.As(err, &se) && se.Status == http.StatusNotFound {
			c.metrics.DecryptFailure(reasonKeyMissing)
		}
		return 0, err
	}
	if resp.Data.LatestVersion < 1 {
		return 0, unavailable(fmt.Errorf("transit key answered latest version %d", resp.Data.LatestVersion))
	}
	return resp.Data.LatestVersion, nil
}
