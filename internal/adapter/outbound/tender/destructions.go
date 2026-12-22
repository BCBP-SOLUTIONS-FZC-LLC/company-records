package tender

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

var _ port.DestructionRegister = (*Destructions)(nil)

// registerPageSize is the largest page the register gives (contract §5.3).
const registerPageSize = 500

// Destructions reads the Tender Service's key destruction register as the system caller with no tenant, with one retry
// (contract §5.3, LLD §7.1 item 6).
type Destructions struct {
	peer    *peer.Client
	timeout time.Duration
}

func NewDestructions(p *peer.Client, timeout time.Duration) *Destructions {
	return &Destructions{peer: p, timeout: timeout}
}

// keyDestructionPage is the part of the contract's KeyDestructionPage the read uses. Either key of a departed tenant, in
// either state, shows that the tenant left.
type keyDestructionPage struct {
	Items []struct {
		TenantID uuid.UUID `json:"tenant_id"`
	} `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

func (d *Destructions) DepartedTenants(ctx context.Context, changedAfter time.Time) ([]uuid.UUID, error) {
	var out []uuid.UUID
	var cursor string
	var used []string
	for {
		q := url.Values{"changed_after": {changedAfter.UTC().Format(time.RFC3339Nano)}, "limit": {strconv.Itoa(registerPageSize)}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var page keyDestructionPage
		err := d.peer.Do(ctx, peer.Call{
			Method: http.MethodGet, Path: "/api/v1/internal/key-destructions?" + q.Encode(), Caller: peer.SystemInternal,
			Timeout: d.timeout, Retries: 1, Operation: "key_destructions", Response: &page,
		})
		if err != nil {
			return nil, fmt.Errorf("destruction register read: %w", err)
		}
		for _, it := range page.Items {
			out = append(out, it.TenantID)
		}
		if page.NextCursor == nil || *page.NextCursor == "" {
			break
		}
		if slices.Contains(used, *page.NextCursor) {
			return nil, errors.New("destruction register read: the cursor repeats")
		}
		cursor = *page.NextCursor
		used = append(used, cursor)
	}
	slices.SortFunc(out, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	return slices.Compact(out), nil
}
