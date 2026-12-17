//go:build integration

package postgres_test

import (
	"bytes"
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	pgtrade "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/trade"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/trade"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

type tradeFixture struct {
	tr     *postgres.Transactor
	store  *pgtrade.Store
	tenant uuid.UUID
}

func newTradeFixture(t *testing.T) tradeFixture {
	t.Helper()
	pool := longLockPool(t)
	return tradeFixture{tr: postgres.NewTransactor(pool, port.NopMetrics{}), store: pgtrade.NewStore(pool), tenant: newID()}
}

func (f tradeFixture) in(t *testing.T, tenant uuid.UUID, fn func(ctx context.Context) error) error {
	t.Helper()
	return f.tr.RunInTenantTx(context.Background(), tenant, fn)
}

func (f tradeFixture) add(t *testing.T, tr trade.Trade) trade.Trade {
	t.Helper()
	if tr.ID == uuid.Nil {
		tr.ID = newID()
	}
	if tr.TenantID == uuid.Nil {
		tr.TenantID = f.tenant
	}
	tr.RecordVersion = 1
	tr.CreatedAt = time.Date(2030, 1, 2, 3, 4, 5, 123456000, time.UTC)
	tr.UpdatedAt = tr.CreatedAt
	require.NoError(t, f.in(t, tr.TenantID, func(ctx context.Context) error { return f.store.Insert(ctx, tr) }))
	return tr
}

func tradeNamed(name string) trade.Trade { return trade.Trade{Name: name} }

func TestATradeRoundTripsEveryField(t *testing.T) {
	f := newTradeFixture(t)
	retired := time.Date(2030, 2, 3, 4, 5, 6, 789000000, time.UTC)
	want := f.add(t, trade.Trade{Name: "Civil works", RetiredAt: &retired})

	got, err := f.store.Get(tenant2ctx(f.tenant), f.tenant, want.ID)

	require.NoError(t, err)
	assert.Equal(t, want, got)

	plain := f.add(t, tradeNamed("Plain"))
	got, err = f.store.Get(tenant2ctx(f.tenant), f.tenant, plain.ID)
	require.NoError(t, err)
	assert.Nil(t, got.RetiredAt)
}

func TestAMissingTradeAndAnotherTenantsTradeAnswerNotFound(t *testing.T) {
	f := newTradeFixture(t)
	mine := f.add(t, tradeNamed("Mine"))

	_, errMissing := f.store.Get(tenant2ctx(f.tenant), f.tenant, newID())
	_, errOther := f.store.Get(tenant2ctx(newID()), newID(), mine.ID)
	errLock := f.in(t, f.tenant, func(ctx context.Context) error { _, err := f.store.Lock(ctx, f.tenant, newID()); return err })
	errCross := f.in(t, f.tenant, func(ctx context.Context) error { _, err := f.store.Lock(ctx, newID(), mine.ID); return err })

	for _, err := range []error{errMissing, errOther, errLock, errCross} {
		assert.Equal(t, errcode.TradeNotFound, codeOf(t, err))
	}
}

func TestATradeNameIsUniqueIgnoringCaseRetiredTradesIncludedAndFreeInAnotherTenant(t *testing.T) {
	f := newTradeFixture(t)
	retired := time.Date(2030, 2, 3, 4, 5, 6, 0, time.UTC)
	f.add(t, trade.Trade{Name: "Civil", RetiredAt: &retired})
	second := f.add(t, tradeNamed("Electrical"))

	err := f.in(t, f.tenant, func(ctx context.Context) error {
		return f.store.Insert(ctx, trade.Trade{ID: newID(), TenantID: f.tenant, Name: "CIVIL", RecordVersion: 1, CreatedAt: retired, UpdatedAt: retired})
	})
	assert.Equal(t, errcode.TradeNameTaken, codeOf(t, err), "a retired trade keeps its name")

	second.Name, second.RecordVersion = "civil", 2
	err = f.in(t, f.tenant, func(ctx context.Context) error { return f.store.Update(ctx, second) })
	assert.Equal(t, errcode.TradeNameTaken, codeOf(t, err))

	other := newID()
	f.add(t, trade.Trade{TenantID: other, Name: "Civil"})
}

func TestAnUpdateAppliesOnlyToTheVersionBeforeAndEveryWriteNeedsATransaction(t *testing.T) {
	f := newTradeFixture(t)
	tr := f.add(t, tradeNamed("Civil"))
	next := tr
	next.Name, next.RecordVersion, next.UpdatedAt = "Civil works", 2, tr.UpdatedAt.Add(time.Hour)
	stale := next
	stale.Name = "Civil again"

	require.NoError(t, f.in(t, f.tenant, func(ctx context.Context) error { return f.store.Update(ctx, next) }))
	err := f.in(t, f.tenant, func(ctx context.Context) error { return f.store.Update(ctx, stale) })
	assert.Equal(t, errcode.OptimisticLockConflict, codeOf(t, err), "a second write that read version 1 finds the row at version 2")

	got, err := f.store.Get(tenant2ctx(f.tenant), f.tenant, tr.ID)
	require.NoError(t, err)
	assert.Equal(t, next, got)

	ctx := context.Background()
	assert.ErrorIs(t, f.store.Insert(ctx, tr), postgres.ErrNoTx)
	assert.ErrorIs(t, f.store.Update(ctx, tr), postgres.ErrNoTx)
	_, err = f.store.Lock(ctx, f.tenant, tr.ID)
	assert.ErrorIs(t, err, postgres.ErrNoTx)
	_, err = f.store.LockShared(ctx, f.tenant, []uuid.UUID{tr.ID})
	assert.ErrorIs(t, err, postgres.ErrNoTx)
}

func TestTheListPagesByNameInsideTheTenantAndHidesRetiredTradesUnlessAsked(t *testing.T) {
	f := newTradeFixture(t)
	retired := time.Date(2030, 2, 3, 4, 5, 6, 0, time.UTC)
	for _, n := range []string{"beta", "Alpha", "gamma"} {
		f.add(t, tradeNamed(n))
	}
	f.add(t, trade.Trade{Name: "Delta", RetiredAt: &retired})
	f.add(t, trade.Trade{TenantID: newID(), Name: "Aardvark"})
	ctx := tenant2ctx(f.tenant)

	first, err := f.store.List(ctx, f.tenant, trade.ListQuery{Limit: 2})
	require.NoError(t, err)
	require.Len(t, first, 3, "one more than the page, which says another page follows")
	after := first[1].Position()
	rest, err := f.store.List(ctx, f.tenant, trade.ListQuery{Limit: 2, After: &after})
	require.NoError(t, err)
	all, err := f.store.List(ctx, f.tenant, trade.ListQuery{Limit: 10, IncludeRetired: true})
	require.NoError(t, err)

	names := func(es []trade.Entry) (out []string) {
		for _, e := range es {
			out = append(out, e.Name)
		}
		return out
	}
	assert.Equal(t, []string{"Alpha", "beta", "gamma"}, names(first))
	assert.Equal(t, []string{"gamma"}, names(rest))
	assert.Equal(t, []string{"Alpha", "beta", "Delta", "gamma"}, names(all))
	assert.Equal(t, "alpha", first[0].NameKey)
}

func TestFindAndLockSharedAnswerTheTenantsOwnTradesInIdOrder(t *testing.T) {
	f := newTradeFixture(t)
	a, b := f.add(t, tradeNamed("A")), f.add(t, tradeNamed("B"))
	foreign := f.add(t, trade.Trade{TenantID: newID(), Name: "C"})
	ids := []uuid.UUID{b.ID, a.ID, foreign.ID, newID()}
	want := []uuid.UUID{a.ID, b.ID}
	slices.SortFunc(want, func(x, y uuid.UUID) int { return bytes.Compare(x[:], y[:]) })

	found, err := f.store.Find(tenant2ctx(f.tenant), f.tenant, ids)
	require.NoError(t, err)
	var locked []trade.Trade
	require.NoError(t, f.in(t, f.tenant, func(ctx context.Context) (err error) {
		locked, err = f.store.LockShared(ctx, f.tenant, ids)
		return err
	}))

	for _, got := range [][]trade.Trade{found, locked} {
		var gotIDs []uuid.UUID
		for _, tr := range got {
			gotIDs = append(gotIDs, tr.ID)
		}
		assert.Equal(t, want, gotIDs, "another tenant's trade and an unknown id are absent")
	}
}

func TestASharedLockOnATradeMakesARetirementWaitForIt(t *testing.T) {
	f := newTradeFixture(t)
	tr := f.add(t, tradeNamed("Civil"))
	locked, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	let := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(let)
	var wg sync.WaitGroup
	var holdErr, retireErr error

	wg.Add(1)
	go func() {
		defer wg.Done()
		holdErr = f.in(t, f.tenant, func(ctx context.Context) error {
			if _, err := f.store.LockShared(ctx, f.tenant, []uuid.UUID{tr.ID}); err != nil {
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked
	wg.Add(1)
	go func() {
		defer wg.Done()
		at := time.Date(2030, 3, 4, 5, 6, 7, 0, time.UTC)
		retired := tr
		retired.RetiredAt, retired.RecordVersion = &at, 2
		retireErr = f.in(t, f.tenant, func(ctx context.Context) error { return f.store.Update(ctx, retired) })
	}()
	waitForBlockedBackend(t, "UPDATE trade")
	let()
	wg.Wait()

	require.NoError(t, holdErr)
	require.NoError(t, retireErr)
	got, err := f.store.Get(tenant2ctx(f.tenant), f.tenant, tr.ID)
	require.NoError(t, err)
	assert.True(t, got.Retired())
}
