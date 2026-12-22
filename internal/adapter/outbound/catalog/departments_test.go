package catalog

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port/mocks"
)

// timedMetrics is a mock that takes the timing of every call; the test states the counts it expects.
func timedMetrics(t *testing.T) *mocks.MockMetrics {
	m := mocks.NewMockMetrics(gomock.NewController(t))
	m.EXPECT().DependencyRequest(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()
	return m
}

func TestResolve(t *testing.T) {
	bd, proc, con := uuid.New(), uuid.New(), uuid.New()
	var calls atomic.Int32
	var down atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "/api/v1/internal/departments", r.URL.Path)
		assert.Equal(t, "iam-system", r.Header.Get("x-user-id"))
		assert.Equal(t, "iam-system", r.Header.Get("x-tenant-roles"))
		if down.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"departments":[{"id":"` + bd.String() + `","code":"TENDER_BD"},` +
			`{"id":"` + proc.String() + `","code":"PROCUREMENT"},` +
			`{"id":"` + con.String() + `","code":"CONTRACTS"},` +
			`{"id":"` + uuid.NewString() + `","code":"FINANCE"}]}`))
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	d := NewDepartments(peer.New("catalog", srv.URL, nil), time.Second)
	d.now = func() time.Time { return now }
	tenant := uuid.New()
	ctx := context.Background()

	ids, err := d.Resolve(ctx, tenant)
	require.NoError(t, err)
	assert.Equal(t, bd, ids.TenderBD)
	assert.Equal(t, proc, ids.Procurement)
	assert.Equal(t, con, ids.Contracts)

	now = now.Add(599 * time.Second)
	_, err = d.Resolve(ctx, tenant)
	require.NoError(t, err)
	assert.Equal(t, int32(1), calls.Load(), "fresh for 600 s")

	down.Store(true)
	now = now.Add(2 * time.Second)
	ids, err = d.Resolve(ctx, tenant)
	require.NoError(t, err, "stale-if-error after a failed read")
	assert.Equal(t, bd, ids.TenderBD)
	known, err := d.Has(ctx, tenant, proc)
	require.NoError(t, err)
	assert.True(t, known, "the department check works from the stale set")
	known, err = d.Has(ctx, tenant, uuid.New())
	require.NoError(t, err)
	assert.False(t, known)

	now = now.Add(24 * time.Hour)
	_, err = d.Resolve(ctx, tenant)
	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.DepartmentsUnavailable, e.Code, "past the stale window (LLD §7.3)")
	_, err = d.Has(ctx, tenant, proc)
	e, ok = errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.DepartmentsUnavailable, e.Code)
}

func TestTheDepartmentReadIsTimedUnderItsOperationName(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"departments":[{"id":"` + uuid.NewString() + `","code":"TENDER_BD"},` +
			`{"id":"` + uuid.NewString() + `","code":"PROCUREMENT"},{"id":"` + uuid.NewString() + `","code":"CONTRACTS"}]}`))
	}))
	defer srv.Close()
	m := mocks.NewMockMetrics(gomock.NewController(t))
	m.EXPECT().DependencyRequest("catalog", "departments", "success", gomock.Any())
	d := NewDepartments(peer.New("catalog", srv.URL, nil, peer.WithMetrics(m)), time.Second)

	_, err := d.Resolve(context.Background(), uuid.New())

	require.NoError(t, err)
}

func TestResolve_ACodeTheCatalogNoLongerKnows_IsCountedAndAdmitsNobody(t *testing.T) {
	bd := uuid.New()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"departments":[{"id":"` + bd.String() + `","code":"TENDER_BD"}]}`))
	}))
	defer srv.Close()
	m := timedMetrics(t)
	m.EXPECT().CatalogCodeMissing("PROCUREMENT")
	m.EXPECT().CatalogCodeMissing("CONTRACTS")
	d := NewDepartments(peer.New("catalog", srv.URL, nil), time.Second).WithMetrics(m)

	ids, err := d.Resolve(context.Background(), uuid.New())

	require.NoError(t, err)
	assert.Equal(t, bd, ids.TenderBD)
	assert.Equal(t, uuid.Nil, ids.Procurement)
}

func TestResolveCountsARefusalThatIsNotMapped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer srv.Close()
	m := timedMetrics(t)
	m.EXPECT().PeerUnmapped("catalog", "403")
	d := NewDepartments(peer.New("catalog", srv.URL, nil, peer.WithMetrics(m)), time.Second)

	_, err := d.Resolve(context.Background(), uuid.New())

	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.InternalError, e.Code, "a refusal is no outage")
}

func TestHasAnswersFromTheSameCachedReadAsResolve(t *testing.T) {
	finance := uuid.New()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"departments":[{"id":"` + finance.String() + `","code":"FINANCE"}]}`))
	}))
	defer srv.Close()
	d := NewDepartments(peer.New("catalog", srv.URL, nil), time.Second)
	tenant, ctx := uuid.New(), context.Background()

	known, err := d.Has(ctx, tenant, finance)
	require.NoError(t, err)
	assert.True(t, known, "any department of the tenant counts, not only the three system ones")

	known, err = d.Has(ctx, tenant, uuid.New())
	require.NoError(t, err)
	assert.False(t, known)

	_, err = d.Resolve(ctx, tenant)
	require.NoError(t, err)
	assert.Equal(t, int32(1), calls.Load(), "one read serves both")
}

func TestHasWithTheCatalogDownAndNothingCachedIsUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	defer srv.Close()
	d := NewDepartments(peer.New("catalog", srv.URL, nil), time.Second)

	_, err := d.Has(context.Background(), uuid.New(), uuid.New())

	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.DepartmentsUnavailable, e.Code)
}

func TestResolveWithNothingCached(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	defer srv.Close()
	d := NewDepartments(peer.New("catalog", srv.URL, nil), time.Second)

	_, err := d.Resolve(context.Background(), uuid.New())

	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.DepartmentsUnavailable, e.Code)
}
