package auditlog

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port/mocks"
)

var (
	tenant = uuid.MustParse("00000000-0000-7000-8000-0000000000a1")
	from   = time.Date(2030, 5, 6, 7, 8, 9, 123456789, time.UTC)
	types  = []string{"company_records.privacy.contact_erasure", "company_records.tenant.records_deleted"}
)

// stubAudit answers each request by the handler of the test and keeps what it was asked.
type stubAudit struct {
	mu      sync.Mutex
	queries []map[string][]string
	headers []http.Header
	srv     *httptest.Server
}

func newStub(t *testing.T, answer func(q map[string][]string, w http.ResponseWriter)) *stubAudit {
	t.Helper()
	s := &stubAudit{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/api/v1/internal/audit/events", r.URL.Path)
		q := map[string][]string(r.URL.Query())
		s.mu.Lock()
		s.queries = append(s.queries, q)
		s.headers = append(s.headers, r.Header.Clone())
		s.mu.Unlock()
		answer(q, w)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *stubAudit) client(now time.Time) *Client {
	c := New(peer.New("audit-log", s.srv.URL, nil), 2*time.Second)
	c.now = func() time.Time { return now }
	return c
}

func page(w http.ResponseWriter, next string, events ...string) {
	body := `{"events":[`
	for i, e := range events {
		if i > 0 {
			body += ","
		}
		body += e
	}
	body += `],"next_cursor":`
	if next == "" {
		body += "null"
	} else {
		body += strconv.Quote(next)
	}
	_, _ = w.Write([]byte(body + "}"))
}

func event(id, at, entryType, metadata string) string {
	return fmt.Sprintf(`{"id":%q,"occurred_at":%q,"entry_type":%q,"metadata":%s}`, id, at, entryType, metadata)
}

func tooLarge(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(http.StatusUnprocessableEntity)
	_, _ = w.Write([]byte(`{"status":422,"errorCode":"RANGE_TOO_LARGE"}`))
}

func TestTenantEntriesReadsEachPageAsTheServiceAccountAndGivesTheOldestFirst(t *testing.T) {
	s := newStub(t, func(q map[string][]string, w http.ResponseWriter) {
		if len(q["cursor"]) == 0 {
			page(w, "c1", event("e3", "2030-05-08T00:00:00Z", types[0], `{"n":3}`), event("e2", "2030-05-07T00:00:00Z", types[1], `{"n":2}`))
			return
		}
		page(w, "", event("e1", "2030-05-06T08:00:00Z", types[0], `{"n":1}`))
	})

	got, err := s.client(from.Add(time.Hour)).TenantEntries(context.Background(), tenant, from, types)

	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.Equal(t, []string{"e1", "e2", "e3"}, []string{got[0].ID, got[1].ID, got[2].ID})
	assert.Equal(t, types[0], got[0].EntryType)
	assert.JSONEq(t, `{"n":1}`, string(got[0].Metadata))
	assert.True(t, time.Date(2030, 5, 6, 8, 0, 0, 0, time.UTC).Equal(got[0].OccurredAt))

	require.Len(t, s.queries, 2)
	first := s.queries[0]
	assert.Equal(t, []string{tenant.String()}, first["tenant_id"])
	assert.Equal(t, []string{"2030-05-06T07:08:09.123456789Z"}, first["from"])
	assert.Equal(t, types, first["entry_type"])
	assert.Equal(t, []string{"200"}, first["limit"])
	assert.Empty(t, first["to"], "the first read names no end")
	assert.Equal(t, []string{"c1"}, s.queries[1]["cursor"])
	for _, h := range s.headers {
		assert.Equal(t, "00000000-0000-0000-0000-0000000000c1", h.Get("x-user-id"))
		assert.Equal(t, "iam-system", h.Get("x-tenant-roles"))
		assert.Empty(t, h.Get("x-tenant-id"))
	}
}

func TestTheEntryReadIsTimedUnderItsOperationName(t *testing.T) {
	s := newStub(t, func(_ map[string][]string, w http.ResponseWriter) { page(w, "") })
	m := mocks.NewMockMetrics(gomock.NewController(t))
	m.EXPECT().DependencyRequest("audit-log", "events_read", "success", gomock.Any())
	c := New(peer.New("audit-log", s.srv.URL, nil, peer.WithMetrics(m)), 2*time.Second)
	c.now = func() time.Time { return from.Add(time.Hour) }

	_, err := c.TenantEntries(context.Background(), tenant, from, types)

	require.NoError(t, err)
}

func TestTenantEntriesOfAnEmptyRangeGiveNone(t *testing.T) {
	s := newStub(t, func(_ map[string][]string, w http.ResponseWriter) { page(w, "") })

	got, err := s.client(from).TenantEntries(context.Background(), tenant, from, types)

	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestTenantEntriesStopsWhenTheCursorRepeats(t *testing.T) {
	s := newStub(t, func(_ map[string][]string, w http.ResponseWriter) {
		page(w, "same", event("e1", "2030-05-06T08:00:00Z", types[0], `{}`))
	})

	_, err := s.client(from).TenantEntries(context.Background(), tenant, from, types)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "cursor repeats")
}

func TestTenantEntriesReadsARangeTooLargeInHalves(t *testing.T) {
	now := from.Add(8 * time.Hour)
	s := newStub(t, func(q map[string][]string, w http.ResponseWriter) {
		to := now
		if len(q["to"]) > 0 {
			var err error
			to, err = time.Parse(time.RFC3339Nano, q["to"][0])
			require.NoError(t, err)
		}
		start, err := time.Parse(time.RFC3339Nano, q["from"][0])
		require.NoError(t, err)
		if len(q["to"]) == 0 || to.Sub(start) > 4*time.Hour {
			tooLarge(w)
			return
		}
		switch {
		case start.Equal(from):
			page(w, "", event("late", "2030-05-06T09:00:00Z", types[0], `{}`), event("early", "2030-05-06T08:00:00Z", types[0], `{}`))
		default:
			// "late" is read again, as an entry on the edge of two ranges is.
			page(w, "", event("later", "2030-05-06T13:00:00Z", types[1], `{}`), event("late", "2030-05-06T09:00:00Z", types[0], `{}`))
		}
	})

	got, err := s.client(now).TenantEntries(context.Background(), tenant, from, types)

	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.Equal(t, []string{"early", "late", "later"}, []string{got[0].ID, got[1].ID, got[2].ID})
	var narrowed [][]string
	for _, q := range s.queries[1:] {
		narrowed = append(narrowed, []string{q["from"][0], q["to"][0]})
	}
	assert.Equal(t, [][]string{
		{"2030-05-06T07:08:09.123456789Z", "2030-05-06T11:08:09.123456789Z"},
		{"2030-05-06T11:08:09.123456789Z", "2030-05-06T15:08:09.123456789Z"},
	}, narrowed)
}

func TestTenantEntriesGivesNothingWhenTheSecondHalfFailsAfterTheFirstWasRead(t *testing.T) {
	var halves atomic.Int32
	s := newStub(t, func(q map[string][]string, w http.ResponseWriter) {
		switch {
		case len(q["to"]) == 0:
			tooLarge(w)
		case q["from"][0] == from.Format(time.RFC3339Nano):
			halves.Add(1)
			page(w, "", event("early", "2030-05-06T08:00:00Z", types[0], `{}`))
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	})

	got, err := s.client(from.Add(8*time.Hour)).TenantEntries(context.Background(), tenant, from, types)

	require.Error(t, err)
	assert.Nil(t, got)
	assert.EqualValues(t, 1, halves.Load(), "the first half was read before the second failed")
}

func TestTenantEntriesFailsWhenARangeCannotBeHalvedAnyFurther(t *testing.T) {
	s := newStub(t, func(_ map[string][]string, w http.ResponseWriter) { tooLarge(w) })

	_, err := s.client(from.Add(time.Hour)).TenantEntries(context.Background(), tenant, from, types)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "range too large")
}

func TestTenantEntriesFailsOnARefusalAndOnAnOutage(t *testing.T) {
	for name, status := range map[string]int{"refused": http.StatusForbidden, "down": http.StatusServiceUnavailable} {
		t.Run(name, func(t *testing.T) {
			s := newStub(t, func(_ map[string][]string, w http.ResponseWriter) { w.WriteHeader(status) })

			_, err := s.client(from).TenantEntries(context.Background(), tenant, from, types)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "audit log read")
		})
	}
}

func TestTenantEntriesRetriesAnOutageOnce(t *testing.T) {
	var calls atomic.Int32
	s := newStub(t, func(_ map[string][]string, w http.ResponseWriter) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		page(w, "", event("e1", "2030-05-06T08:00:00Z", types[0], `{}`))
	})

	got, err := s.client(from).TenantEntries(context.Background(), tenant, from, types)

	require.NoError(t, err)
	assert.Len(t, got, 1)
}
