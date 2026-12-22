package tender

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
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
	leaver1 = uuid.MustParse("00000000-0000-7000-8000-0000000000d1")
	leaver2 = uuid.MustParse("00000000-0000-7000-8000-0000000000d2")
	point   = time.Date(2030, 5, 6, 7, 8, 9, 123456789, time.UTC)
)

func registerItem(tenantID uuid.UUID, purpose, state string) string {
	destroyed := "null"
	if state == "destroyed" {
		destroyed = `"2030-05-07T00:00:00Z"`
	}
	return fmt.Sprintf(`{"key_destruction_id":%q,"tenant_id":%q,"key_purpose":%q,"approved_at":"2030-05-06T08:00:00Z","destroyed_at":%s,"state":%q}`,
		uuid.NewString(), tenantID, purpose, destroyed, state)
}

func registerPage(next string, items ...string) string {
	body := `{"as_of":"2030-05-08T00:00:00Z","items":[`
	for i, it := range items {
		if i > 0 {
			body += ","
		}
		body += it
	}
	body += `],"next_cursor":`
	if next == "" {
		return body + "null}"
	}
	return body + fmt.Sprintf("%q}", next)
}

type stubRegister struct {
	mu      sync.Mutex
	queries []map[string][]string
	headers []http.Header
	srv     *httptest.Server
}

func newRegister(t *testing.T, answer func(q map[string][]string, w http.ResponseWriter)) *stubRegister {
	t.Helper()
	s := &stubRegister{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/api/v1/internal/key-destructions", r.URL.Path)
		s.mu.Lock()
		s.queries = append(s.queries, map[string][]string(r.URL.Query()))
		s.headers = append(s.headers, r.Header.Clone())
		s.mu.Unlock()
		answer(map[string][]string(r.URL.Query()), w)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *stubRegister) client() *Destructions {
	return NewDestructions(peer.New("tender-service", s.srv.URL, nil), time.Second)
}

func TestDepartedTenantsListsEachTenantOnceInIDOrderWhateverKeyOrStateIsListed(t *testing.T) {
	s := newRegister(t, func(q map[string][]string, w http.ResponseWriter) {
		if len(q["cursor"]) == 0 {
			_, _ = w.Write([]byte(registerPage("next", registerItem(leaver2, "records", "authorized"), registerItem(leaver2, "documents", "authorized"))))
			return
		}
		_, _ = w.Write([]byte(registerPage("", registerItem(leaver1, "records", "destroyed"), registerItem(leaver2, "records", "destroyed"))))
	})

	got, err := s.client().DepartedTenants(context.Background(), point)

	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{leaver1, leaver2}, got)
	require.Len(t, s.queries, 2)
	assert.Equal(t, []string{"2030-05-06T07:08:09.123456789Z"}, s.queries[0]["changed_after"])
	assert.Equal(t, []string{"500"}, s.queries[0]["limit"])
	assert.Equal(t, []string{"next"}, s.queries[1]["cursor"])
	for _, h := range s.headers {
		assert.Equal(t, "iam-system", h.Get("x-user-id"))
		assert.Equal(t, "iam-system", h.Get("x-tenant-roles"))
		assert.Empty(t, h.Get("x-tenant-id"), "the route belongs to no tenant")
	}
}

func TestTheRegisterReadIsTimedUnderItsOperationName(t *testing.T) {
	s := newRegister(t, func(_ map[string][]string, w http.ResponseWriter) { _, _ = w.Write([]byte(registerPage(""))) })
	m := mocks.NewMockMetrics(gomock.NewController(t))
	m.EXPECT().DependencyRequest("tender-service", "key_destructions", "success", gomock.Any())

	_, err := NewDestructions(peer.New("tender-service", s.srv.URL, nil, peer.WithMetrics(m)), time.Second).DepartedTenants(context.Background(), point)

	require.NoError(t, err)
}

func TestDepartedTenantsOfAnEmptyRegisterGiveNone(t *testing.T) {
	s := newRegister(t, func(_ map[string][]string, w http.ResponseWriter) { _, _ = w.Write([]byte(registerPage(""))) })

	got, err := s.client().DepartedTenants(context.Background(), point)

	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestDepartedTenantsStopsWhenTheCursorRepeats(t *testing.T) {
	s := newRegister(t, func(_ map[string][]string, w http.ResponseWriter) {
		_, _ = w.Write([]byte(registerPage("same", registerItem(leaver1, "records", "authorized"))))
	})

	_, err := s.client().DepartedTenants(context.Background(), point)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "cursor repeats")
}

func TestDepartedTenantsFailsOnARefusalAndOnAnOutage(t *testing.T) {
	for name, status := range map[string]int{"refused": http.StatusForbidden, "down": http.StatusServiceUnavailable} {
		t.Run(name, func(t *testing.T) {
			s := newRegister(t, func(_ map[string][]string, w http.ResponseWriter) { w.WriteHeader(status) })

			_, err := s.client().DepartedTenants(context.Background(), point)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "destruction register read")
		})
	}
}

func TestDepartedTenantsRetriesAnOutageOnce(t *testing.T) {
	var calls atomic.Int32
	s := newRegister(t, func(_ map[string][]string, w http.ResponseWriter) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(registerPage("", registerItem(leaver1, "records", "authorized"))))
	})

	got, err := s.client().DepartedTenants(context.Background(), point)

	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{leaver1}, got)
}
