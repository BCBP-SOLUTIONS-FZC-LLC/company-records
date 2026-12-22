// Package auditlog reads a tenant's entries from Audit Log's internal read, AL-7, for the restore repair (LLD §7.1
// item 6).
package auditlog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

var _ port.AuditLog = (*Client)(nil)

// pageSize keeps a page under the 4 MiB the peer client reads: an entry's metadata is cut at 8 KB.
const pageSize = 200

// actor is the service account Audit Log reserves for automated actions of services outside IAM (LLD §2.6 item 5).
const actor = "00000000-0000-0000-0000-0000000000c1"

// minRange is the narrowest range worth halving.
const minRange = 2 * time.Microsecond

var errRangeTooLarge = errors.New("range too large")

// Client reads the Audit Log's tenant entry route as the service account with the role iam-system, with one retry, under
// the peer's timeout.
type Client struct {
	peer    *peer.Client
	timeout time.Duration
	now     func() time.Time
}

func New(p *peer.Client, timeout time.Duration) *Client {
	return &Client{peer: p, timeout: timeout, now: time.Now}
}

type answer struct {
	Events []struct {
		ID         string          `json:"id"`
		OccurredAt time.Time       `json:"occurred_at"`
		EntryType  string          `json:"entry_type"`
		Metadata   json.RawMessage `json:"metadata"`
	} `json:"events"`
	NextCursor *string `json:"next_cursor"`
}

// TenantEntries follows the cursor to the end. Audit Log answers newest first, so the list is turned round. A range
// Audit Log refuses as too large is read in halves.
func (c *Client) TenantEntries(ctx context.Context, tenantID uuid.UUID, from time.Time, entryTypes []string) ([]port.AuditEvent, error) {
	events, err := c.read(ctx, tenantID, from, time.Time{}, entryTypes)
	if errors.Is(err, errRangeTooLarge) {
		events, err = c.halves(ctx, tenantID, from, c.now().UTC(), entryTypes)
	}
	if err != nil {
		return nil, fmt.Errorf("audit log read: %w", err)
	}
	slices.Reverse(events)
	slices.SortStableFunc(events, func(a, b port.AuditEvent) int { return a.OccurredAt.Compare(b.OccurredAt) })
	seen := make(map[string]struct{}, len(events))
	return slices.DeleteFunc(events, func(e port.AuditEvent) bool {
		_, dup := seen[e.ID]
		seen[e.ID] = struct{}{}
		return dup
	}), nil
}

// halves reads [from, to) as two ranges, each halved again while Audit Log still refuses it.
func (c *Client) halves(ctx context.Context, tenantID uuid.UUID, from, to time.Time, entryTypes []string) ([]port.AuditEvent, error) {
	if to.Sub(from) < minRange {
		return nil, errRangeTooLarge
	}
	mid := from.Add(to.Sub(from) / 2)
	var out []port.AuditEvent
	for _, r := range [][2]time.Time{{from, mid}, {mid, to}} {
		got, err := c.read(ctx, tenantID, r[0], r[1], entryTypes)
		if errors.Is(err, errRangeTooLarge) {
			got, err = c.halves(ctx, tenantID, r[0], r[1], entryTypes)
		}
		if err != nil {
			return nil, err
		}
		out = append(out, got...)
	}
	return out, nil
}

// read gives one range newest first. A zero to leaves the end open.
func (c *Client) read(ctx context.Context, tenantID uuid.UUID, from, to time.Time, entryTypes []string) ([]port.AuditEvent, error) {
	var out []port.AuditEvent
	var cursor string
	var used []string
	for {
		q := url.Values{"tenant_id": {tenantID.String()}, "from": {from.UTC().Format(time.RFC3339Nano)}, "limit": {strconv.Itoa(pageSize)}}
		q["entry_type"] = entryTypes
		if !to.IsZero() {
			q.Set("to", to.UTC().Format(time.RFC3339Nano))
		}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var got answer
		err := c.peer.Do(ctx, peer.Call{
			Method: http.MethodGet, Path: "/api/v1/internal/audit/events?" + q.Encode(), Caller: peer.SystemInternal,
			Header: http.Header{"X-User-Id": {actor}}, Timeout: c.timeout, Retries: 1, Operation: "events_read", Response: &got,
		})
		var se *peer.StatusError
		if errors.As(err, &se) && se.Status == http.StatusUnprocessableEntity && strings.EqualFold(se.Code, "range_too_large") {
			return nil, errRangeTooLarge
		}
		if err != nil {
			return nil, err
		}
		for _, e := range got.Events {
			out = append(out, port.AuditEvent{ID: e.ID, OccurredAt: e.OccurredAt, EntryType: e.EntryType, Metadata: e.Metadata})
		}
		if got.NextCursor == nil || *got.NextCursor == "" {
			return out, nil
		}
		if slices.Contains(used, *got.NextCursor) {
			return nil, errors.New("the cursor repeats")
		}
		cursor = *got.NextCursor
		used = append(used, cursor)
	}
}
