//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/audittrail"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	pgidem "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/idempotency"
	pgstate "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/state"
	pgtrade "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/trade"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/access"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/trade"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/trades"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

type tradesFixture struct {
	svc    *trades.Service
	depts  *testDepartments
	faults *faults
	sys    access.SystemDepartments
	tenant uuid.UUID
}

func newTradesFixture(t *testing.T) *tradesFixture {
	t.Helper()
	return newTradesFixtureOn(t, longLockPool(t))
}

func newTradesFixtureOn(t *testing.T, pool *pgcommon.Pool) *tradesFixture {
	t.Helper()
	enq, err := audittrail.NewEnqueuer(auditConfig(t), nopLog{})
	require.NoError(t, err)
	f := &tradesFixture{faults: &faults{}, tenant: newID(), sys: access.SystemDepartments{TenderBD: newID(), Procurement: newID(), Contracts: newID()}}
	f.depts = &testDepartments{sys: f.sys}
	clock := fixedClock{at: time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)}
	runner := write.NewRunner(postgres.NewTransactor(pool, &securityEvents{}), pgidem.NewStore(pool, clock), clock)
	f.svc = trades.New(trades.Deps{
		Run: runner, Store: pgtrade.NewStore(pool), Epoch: faultyEpoch{pgstate.NewStore(pool), f.faults},
		Audit: faultyAudit{audittrail.New(enq, 0), f.faults}, Departments: f.depts, Clock: clock,
	})
	return f
}

func (f *tradesFixture) ctx(tenant uuid.UUID) context.Context {
	return postgres.WithTenant(context.Background(), tenant)
}

func (f *tradesFixture) admin() identity.Identity {
	return identity.Identity{TenantID: f.tenant, UserID: newID(), Roles: []string{identity.RoleTenantAdmin}}
}

func (f *tradesFixture) procurement(l identity.Level) identity.Identity {
	return identity.Identity{TenantID: f.tenant, UserID: newID(), Departments: map[uuid.UUID]identity.Level{f.sys.Procurement: l}}
}

func (f *tradesFixture) create(t *testing.T, name string) trade.Trade {
	t.Helper()
	res, err := f.svc.Create(f.ctx(f.tenant), f.admin(), nil, name)
	require.NoError(t, err)
	return res.Trade
}

type tradeTally struct{ trades, events, audits, keys int }

func tradeTallyOf(t *testing.T, tenant uuid.UUID) tradeTally {
	t.Helper()
	var n tradeTally
	for sql, into := range map[string]*int{
		`SELECT count(*) FROM trade WHERE tenant_id = $1`:                 &n.trades,
		`SELECT count(*) FROM outbox_events WHERE tenant_id = $1`:         &n.events,
		`SELECT count(*) FROM pending_audit_entries WHERE tenant_id = $1`: &n.audits,
		`SELECT count(*) FROM idempotency_key WHERE tenant_id = $1`:       &n.keys,
	} {
		require.NoError(t, admin(t).QueryRow(context.Background(), sql, tenant).Scan(into))
	}
	return n
}

func tradeRowOf(t *testing.T, id uuid.UUID) (name string, version int64, retired bool) {
	t.Helper()
	require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT name, record_version, retired_at IS NOT NULL FROM trade WHERE id = $1`, id).Scan(&name, &version, &retired))
	return name, version, retired
}

func TestATradeLivesItsWholeLifeThroughTheServiceWithAnAuditEntryAndNoEvent(t *testing.T) {
	f := newTradesFixture(t)
	ctx, admin := f.ctx(f.tenant), f.admin()

	created, err := f.svc.Create(ctx, admin, nil, "Civil")
	require.NoError(t, err)
	id := created.Trade.ID
	renamed, err := f.svc.Update(ctx, admin, id, 1, "Civil works")
	require.NoError(t, err)
	assert.Equal(t, "Civil works", renamed.Trade.Name)
	retired, err := f.svc.Retire(ctx, admin, id, 2)
	require.NoError(t, err)
	assert.NotNil(t, retired.Trade.RetiredAt)
	_, err = f.svc.Retire(ctx, admin, id, 3)
	assert.Equal(t, "TRADE_RETIRED", codeNameOf(t, err))
	renamedAgain, err := f.svc.Update(ctx, admin, id, 3, "Highways")
	require.NoError(t, err, "a retired trade is renamed")
	assert.True(t, renamedAgain.Trade.Retired())
	restored, err := f.svc.Restore(ctx, admin, id, 4)
	require.NoError(t, err)
	assert.Nil(t, restored.Trade.RetiredAt)
	_, err = f.svc.Restore(ctx, admin, id, 5)
	assert.Equal(t, "TRADE_NOT_RETIRED", codeNameOf(t, err))

	name, version, retiredNow := tradeRowOf(t, id)
	assert.Equal(t, "Highways", name)
	assert.EqualValues(t, 5, version)
	assert.False(t, retiredNow)
	assert.ElementsMatch(t, []string{
		"company_records.trade.created", "company_records.trade.renamed", "company_records.trade.retired",
		"company_records.trade.renamed", "company_records.trade.returned",
	}, auditActions(t, f.tenant))
	assert.Equal(t, tradeTally{trades: 1, audits: 5}, tradeTallyOf(t, f.tenant), "a trade has no event and no key row without a key")
}

func TestATradeOfOneTenantIsInvisibleToAnotherAndNamesAreUniquePerTenant(t *testing.T) {
	f := newTradesFixture(t)
	mine := f.create(t, "Shared Name")
	other := newID()
	stranger := identity.Identity{TenantID: other, UserID: newID(), Roles: []string{identity.RoleTenantAdmin}}

	_, err := f.svc.Update(f.ctx(other), stranger, mine.ID, 1, "Taken over")
	assert.Equal(t, "TRADE_NOT_FOUND", codeNameOf(t, err))
	_, err = f.svc.Retire(f.ctx(other), stranger, mine.ID, 1)
	assert.Equal(t, "TRADE_NOT_FOUND", codeNameOf(t, err))
	_, err = f.svc.Restore(f.ctx(other), stranger, mine.ID, 1)
	assert.Equal(t, "TRADE_NOT_FOUND", codeNameOf(t, err))
	page, err := f.svc.List(f.ctx(other), stranger, trade.ListQuery{Limit: 10, IncludeRetired: true})
	require.NoError(t, err)
	assert.Empty(t, page.Items)

	theirs, err := f.svc.Create(f.ctx(other), stranger, nil, "shared name")
	require.NoError(t, err, "the name is free in another tenant")
	assert.NotEqual(t, mine.ID, theirs.Trade.ID)
	name, version, _ := tradeRowOf(t, mine.ID)
	assert.Equal(t, "Shared Name", name)
	assert.EqualValues(t, 1, version)
}

func TestATradeNameIsUniqueIgnoringCaseAndARefusedWriteLeavesNothing(t *testing.T) {
	f := newTradesFixture(t)
	first := f.create(t, "Civil")
	second := f.create(t, "Electrical")
	before := tradeTallyOf(t, f.tenant)

	_, err := f.svc.Create(f.ctx(f.tenant), f.admin(), key("key-taken-t1", "fp-1"), "CIVIL")
	assert.Equal(t, "TRADE_NAME_TAKEN", codeNameOf(t, err))
	_, err = f.svc.Update(f.ctx(f.tenant), f.admin(), second.ID, 1, "civil")
	assert.Equal(t, "TRADE_NAME_TAKEN", codeNameOf(t, err))

	assert.Equal(t, before, tradeTallyOf(t, f.tenant), "no row, no audit entry and no key")
	_, err = f.svc.Update(f.ctx(f.tenant), f.admin(), first.ID, 1, "CIVIL")
	require.NoError(t, err, "a change of case alone is the trade's own name")
}

func TestARepeatOfACreateKeyAnswersTheTradeAsItStandsNowAndAnotherBodyIsRefused(t *testing.T) {
	f := newTradesFixture(t)
	ctx, admin := f.ctx(f.tenant), f.admin()
	k := key("key-repeat-t1", "fingerprint-a")

	first, err := f.svc.Create(ctx, admin, k, "Civil")
	require.NoError(t, err)
	assert.False(t, first.Replayed)
	_, err = f.svc.Update(ctx, admin, first.Trade.ID, 1, "Civil works")
	require.NoError(t, err)

	again, err := f.svc.Create(ctx, admin, k, "Civil")
	require.NoError(t, err)
	assert.True(t, again.Replayed)
	assert.Equal(t, first.Trade.ID, again.Trade.ID)
	assert.Equal(t, "Civil works", again.Trade.Name)

	_, err = f.svc.Create(ctx, admin, key("key-repeat-t1", "fingerprint-b"), "Other")
	assert.Equal(t, "IDEMPOTENCY_KEY_REUSED", codeNameOf(t, err))
	assert.Equal(t, tradeTally{trades: 1, audits: 2, keys: 1}, tradeTallyOf(t, f.tenant))
}

func TestARenameToTheSameNameWritesNothing(t *testing.T) {
	f := newTradesFixture(t)
	created := f.create(t, "Civil")
	before := tradeTallyOf(t, f.tenant)

	res, err := f.svc.Update(f.ctx(f.tenant), f.admin(), created.ID, 1, "Civil")

	require.NoError(t, err)
	assert.EqualValues(t, 1, res.Trade.RecordVersion)
	assert.Equal(t, before, tradeTallyOf(t, f.tenant))
	_, version, _ := tradeRowOf(t, created.ID)
	assert.EqualValues(t, 1, version)
}

func TestEveryFailingDependencyOfATradeWriteLeavesTheTradeAsItWas(t *testing.T) {
	boom := errors.New("boom")
	cases := []struct {
		name string
		set  func(f *tradesFixture)
	}{
		{"the restore epoch cannot be read", func(f *tradesFixture) { f.faults.epoch = boom }},
		{"the audit entry fails", func(f *tradesFixture) { f.faults.audit = boom }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newTradesFixture(t)
			created := f.create(t, "Civil")
			before := tradeTallyOf(t, f.tenant)
			c.set(f)

			_, err := f.svc.Update(f.ctx(f.tenant), f.admin(), created.ID, 1, "Renamed")
			assert.ErrorIs(t, err, boom)
			_, err = f.svc.Create(f.ctx(f.tenant), f.admin(), key("key-fault-t1", "fp"), "New")
			assert.ErrorIs(t, err, boom)

			assert.Equal(t, before, tradeTallyOf(t, f.tenant))
			name, version, _ := tradeRowOf(t, created.ID)
			assert.Equal(t, "Civil", name)
			assert.EqualValues(t, 1, version)
		})
	}
}

func TestARenameWhoseRowLockTimesOutAnswersServiceUnavailableAndLeavesTheTradeAsItWas(t *testing.T) {
	f := newTradesFixtureOn(t, appPool(t))
	created := f.create(t, "Civil")
	before := tradeTallyOf(t, f.tenant)
	holder := begin(t, "cr_app", f.tenant)
	exec(t, holder, `SELECT 1 FROM trade WHERE id = $1 FOR UPDATE`, created.ID)

	_, err := f.svc.Update(f.ctx(f.tenant), f.admin(), created.ID, 1, "Civil works")

	assert.Equal(t, "SERVICE_UNAVAILABLE", codeNameOf(t, err), "the pool's lock timeout ends the wait")
	assert.Equal(t, before, tradeTallyOf(t, f.tenant), "no audit entry")
	name, version, _ := tradeRowOf(t, created.ID)
	assert.Equal(t, "Civil", name)
	assert.EqualValues(t, 1, version)
}

func TestTheRoleDecidesBeforeTheCatalogIsAsked(t *testing.T) {
	f := newTradesFixture(t)
	f.depts.err = errcode.New(errcode.DepartmentsUnavailable, "")

	_, err := f.svc.Create(f.ctx(f.tenant), f.admin(), nil, "Civil")
	require.NoError(t, err, "a Tenant Admin is decided by the role, with no Catalog call")
	_, err = f.svc.Create(f.ctx(f.tenant), f.procurement(identity.LevelApprover), nil, "Electrical")
	assert.Equal(t, "DEPARTMENTS_UNAVAILABLE", codeNameOf(t, err), "an approver needs the department")
	page, err := f.svc.List(f.ctx(f.tenant), f.procurement(identity.LevelPreparator), trade.ListQuery{Limit: 5})
	require.NoError(t, err, "every member reads, and a list asks nothing")
	assert.Len(t, page.Items, 1)

	f.depts.err = nil
	_, err = f.svc.Create(f.ctx(f.tenant), f.procurement(identity.LevelApprover), nil, "Electrical")
	require.NoError(t, err)
	_, err = f.svc.Create(f.ctx(f.tenant), f.procurement(identity.LevelReviewer), nil, "Plumbing")
	assert.Equal(t, "ROLE_INSUFFICIENT", codeNameOf(t, err))
	_, err = f.svc.Create(f.ctx(f.tenant), identity.Identity{TenantID: f.tenant, UserID: newID(), Roles: []string{identity.RoleTenderAdmin}}, nil, "Plumbing")
	assert.Equal(t, "ROLE_INSUFFICIENT", codeNameOf(t, err), "a Tender Admin does not maintain the trade list")
}

func TestAClosedTenantRefusesEveryTradeWrite(t *testing.T) {
	f := newTradesFixture(t)
	live := f.create(t, "Civil")
	retired := f.create(t, "Electrical")
	_, err := f.svc.Retire(f.ctx(f.tenant), f.admin(), retired.ID, 1)
	require.NoError(t, err)
	before := tradeTallyOf(t, f.tenant)
	commitAs(t, "cr_app", f.tenant, func(tx pgx.Tx) { exec(t, tx, `INSERT INTO tenant_closure (tenant_id) VALUES ($1)`, f.tenant) })

	_, err = f.svc.Create(f.ctx(f.tenant), f.admin(), key("key-closed-t1", "fp"), "Late")
	assert.Equal(t, "TENANT_CLOSED", codeNameOf(t, err))
	_, err = f.svc.Update(f.ctx(f.tenant), f.admin(), live.ID, 1, "Later")
	assert.Equal(t, "TENANT_CLOSED", codeNameOf(t, err))
	_, err = f.svc.Retire(f.ctx(f.tenant), f.admin(), live.ID, 1)
	assert.Equal(t, "TENANT_CLOSED", codeNameOf(t, err))
	_, err = f.svc.Restore(f.ctx(f.tenant), f.admin(), retired.ID, 2)
	assert.Equal(t, "TENANT_CLOSED", codeNameOf(t, err))

	assert.Equal(t, before, tradeTallyOf(t, f.tenant))
	page, err := f.svc.List(f.ctx(f.tenant), f.admin(), trade.ListQuery{Limit: 5})
	require.NoError(t, err, "a closed tenant is still read")
	assert.Len(t, page.Items, 1)
}

func TestTwoEditorsOfOneTradeAreOrderedByTheRowLockAndTheSecondIsToldToReadAgain(t *testing.T) {
	pool := longLockPool(t)
	f := newTradesFixture(t)
	created := f.create(t, "Civil")
	id := created.ID

	// A third transaction holds the row, so both edits have read version 1 and wait at the lock.
	locked, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	let := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(let)
	var wg sync.WaitGroup
	var holdErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		holdErr = postgres.NewTransactor(pool, &securityEvents{}).RunInTenantTx(context.Background(), f.tenant, func(ctx context.Context) error {
			if _, err := pgtrade.NewStore(pool).Lock(ctx, f.tenant, id); err != nil {
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked

	results := make([]error, 2)
	for i, name := range []string{"Alpha", "Beta"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, results[i] = f.svc.Update(f.ctx(f.tenant), f.admin(), id, 1, name)
		}()
	}
	poll(t, "both edits blocked on the row lock", func() bool {
		var n int
		require.NoError(t, admin(t).QueryRow(context.Background(), `
			SELECT count(*) FROM pg_stat_activity
			WHERE datname = 'company_records' AND cardinality(pg_blocking_pids(pid)) > 0 AND query LIKE '%FROM trade%FOR UPDATE%'`).Scan(&n))
		return n >= 2
	})
	let()
	wg.Wait()

	require.NoError(t, holdErr)
	var won, lost int
	for _, err := range results {
		if err == nil {
			won++
			continue
		}
		assert.Equal(t, "OPTIMISTIC_LOCK_CONFLICT", codeNameOf(t, err))
		e, _ := errcode.As(err)
		assert.EqualValues(t, 2, e.Extensions["current_record_version"])
		lost++
	}
	assert.Equal(t, 1, won)
	assert.Equal(t, 1, lost)
	_, version, _ := tradeRowOf(t, id)
	assert.EqualValues(t, 2, version)
}

func TestTheTradeListPagesByNameAndHidesRetiredTradesUnlessAsked(t *testing.T) {
	f := newTradesFixture(t)
	for _, n := range []string{"beta", "Alpha", "gamma"} {
		f.create(t, n)
	}
	gone := f.create(t, "Delta")
	_, err := f.svc.Retire(f.ctx(f.tenant), f.admin(), gone.ID, 1)
	require.NoError(t, err)

	page, err := f.svc.List(f.ctx(f.tenant), f.admin(), trade.ListQuery{Limit: 2})
	require.NoError(t, err)
	require.NotNil(t, page.Next)
	rest, err := f.svc.List(f.ctx(f.tenant), f.admin(), trade.ListQuery{Limit: 2, After: page.Next})
	require.NoError(t, err)
	all, err := f.svc.List(f.ctx(f.tenant), f.admin(), trade.ListQuery{Limit: 10, IncludeRetired: true})
	require.NoError(t, err)

	var names, allNames []string
	for _, tr := range append(page.Items, rest.Items...) {
		names = append(names, tr.Name)
	}
	for _, tr := range all.Items {
		allNames = append(allNames, tr.Name)
	}
	assert.Equal(t, []string{"Alpha", "beta", "gamma"}, names)
	assert.Nil(t, rest.Next)
	assert.Equal(t, []string{"Alpha", "beta", "Delta", "gamma"}, allNames)
}
