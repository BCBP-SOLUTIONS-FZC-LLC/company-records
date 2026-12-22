//go:build integration

package postgres_test

import (
	"bytes"
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	pgclient "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/client"
	pgtrade "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/trade"
	pgvendor "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/vendors"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/trade"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/vendor"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

type vendorStoreFixture struct {
	tr     *postgres.Transactor
	store  *pgvendor.Store
	trades *pgtrade.Store
	tenant uuid.UUID
}

func newVendorStoreFixture(t *testing.T) vendorStoreFixture {
	t.Helper()
	pool := longLockPool(t)
	return vendorStoreFixture{
		tr: postgres.NewTransactor(pool, port.NopMetrics{}), store: pgvendor.NewStore(pool), trades: pgtrade.NewStore(pool), tenant: newID(),
	}
}

func (f vendorStoreFixture) in(t *testing.T, tenant uuid.UUID, fn func(ctx context.Context) error) error {
	t.Helper()
	return f.tr.RunInTenantTx(context.Background(), tenant, fn)
}

var vendorStamp = time.Date(2030, 1, 2, 3, 4, 5, 123456000, time.UTC)

func (f vendorStoreFixture) trade(t *testing.T, tenant uuid.UUID, name string, retired bool) trade.Trade {
	t.Helper()
	tr := trade.Trade{ID: newID(), TenantID: tenant, Name: name, RecordVersion: 1, CreatedAt: vendorStamp, UpdatedAt: vendorStamp}
	if retired {
		tr.RetiredAt = &vendorStamp
	}
	require.NoError(t, f.in(t, tenant, func(ctx context.Context) error { return f.trades.Insert(ctx, tr) }))
	return tr
}

func (f vendorStoreFixture) client(t *testing.T, tenant uuid.UUID, name string, archived bool) uuid.UUID {
	t.Helper()
	c := client.Client{ID: newID(), TenantID: tenant, Name: name, Kind: client.KindOwner, RecordVersion: 1, CreatedAt: vendorStamp, UpdatedAt: vendorStamp}
	if archived {
		c.ArchivedAt = &vendorStamp
	}
	pool := longLockPool(t)
	require.NoError(t, f.in(t, tenant, func(ctx context.Context) error { return pgclient.NewStore(pool).Insert(ctx, c) }))
	return c.ID
}

func (f vendorStoreFixture) add(t *testing.T, v vendor.Vendor) vendor.Vendor {
	t.Helper()
	if v.ID == uuid.Nil {
		v.ID = newID()
	}
	if v.TenantID == uuid.Nil {
		v.TenantID = f.tenant
	}
	v.RecordVersion, v.CreatedAt, v.UpdatedAt = 1, vendorStamp, vendorStamp
	require.NoError(t, f.in(t, v.TenantID, func(ctx context.Context) error { return f.store.Insert(ctx, v) }))
	return v
}

func refs(ts ...trade.Trade) []vendor.TradeRef {
	out := make([]vendor.TradeRef, len(ts))
	for i, t := range ts {
		out[i] = vendor.TradeRef{ID: t.ID, Name: t.Name, Retired: t.Retired()}
	}
	vendor.SortTrades(out)
	return out
}

func text(s string) *string { return &s }

func TestAVendorRoundTripsEveryFieldWithItsTradesByName(t *testing.T) {
	f := newVendorStoreFixture(t)
	civil, plant := f.trade(t, f.tenant, "Civil", false), f.trade(t, f.tenant, "Plant", true)
	archived := time.Date(2030, 2, 3, 4, 5, 6, 789000000, time.UTC)
	want := f.add(t, vendor.Vendor{
		Name: "Acme", ERPReference: text("ERP-1"), Trades: refs(civil, plant), PrequalifiedUntil: text("2031-02-03"),
		ClientApprovals: map[string]string{newID().String(): vendor.Approved, newID().String(): vendor.PendingPrequalification},
		DocumentIDs:     []uuid.UUID{newID(), newID()}, ArchivedAt: &archived, Ciphertext: "enc|opaque",
	})

	got, err := f.store.Get(tenant2ctx(f.tenant), f.tenant, want.ID)

	require.NoError(t, err)
	assert.Equal(t, want, got)

	locked := vendor.Vendor{}
	require.NoError(t, f.in(t, f.tenant, func(ctx context.Context) (err error) { locked, err = f.store.Lock(ctx, f.tenant, want.ID); return err }))
	assert.Equal(t, want, locked)
}

func TestAVendorWithNothingOptionalReadsBackEmptyNotNull(t *testing.T) {
	f := newVendorStoreFixture(t)
	want := f.add(t, vendor.Vendor{Name: "Bare"})

	got, err := f.store.Get(tenant2ctx(f.tenant), f.tenant, want.ID)

	require.NoError(t, err)
	assert.Nil(t, got.ERPReference)
	assert.Nil(t, got.PrequalifiedUntil)
	assert.Nil(t, got.ArchivedAt)
	assert.Empty(t, got.Trades)
	assert.Equal(t, map[string]string{}, got.ClientApprovals)
	assert.NotNil(t, got.DocumentIDs)
	assert.Empty(t, got.DocumentIDs)
	assert.Equal(t, "", got.Ciphertext)
}

func TestAMissingVendorAndAnotherTenantsVendorAnswerNotFound(t *testing.T) {
	f := newVendorStoreFixture(t)
	mine := f.add(t, vendor.Vendor{Name: "Mine"})

	_, errMissing := f.store.Get(tenant2ctx(f.tenant), f.tenant, newID())
	_, errOther := f.store.Get(tenant2ctx(newID()), newID(), mine.ID)
	errLock := f.in(t, f.tenant, func(ctx context.Context) error { _, err := f.store.Lock(ctx, f.tenant, newID()); return err })
	errCross := f.in(t, f.tenant, func(ctx context.Context) error { _, err := f.store.Lock(ctx, newID(), mine.ID); return err })

	for _, err := range []error{errMissing, errOther, errLock, errCross} {
		assert.Equal(t, errcode.VendorNotFound, codeOf(t, err))
	}
}

func TestAVendorNameIsUniqueIgnoringCaseArchivedIncludedAndFreeInAnotherTenant(t *testing.T) {
	f := newVendorStoreFixture(t)
	f.add(t, vendor.Vendor{Name: "Acme", ArchivedAt: &vendorStamp})
	second := f.add(t, vendor.Vendor{Name: "Beta"})

	err := f.in(t, f.tenant, func(ctx context.Context) error {
		return f.store.Insert(ctx, vendor.Vendor{ID: newID(), TenantID: f.tenant, Name: "ACME", RecordVersion: 1, CreatedAt: vendorStamp, UpdatedAt: vendorStamp})
	})
	assert.Equal(t, errcode.VendorNameTaken, codeOf(t, err), "an archived vendor keeps its name")

	second.Name, second.RecordVersion = "acme", 2
	err = f.in(t, f.tenant, func(ctx context.Context) error { return f.store.Update(ctx, second) })
	assert.Equal(t, errcode.VendorNameTaken, codeOf(t, err))

	f.add(t, vendor.Vendor{TenantID: newID(), Name: "Acme"})
}

func TestAFailedInsertLeavesNoVendorAndNoTradeLink(t *testing.T) {
	f := newVendorStoreFixture(t)
	civil := f.trade(t, f.tenant, "Civil", false)
	f.add(t, vendor.Vendor{Name: "Acme"})

	err := f.in(t, f.tenant, func(ctx context.Context) error {
		return f.store.Insert(ctx, vendor.Vendor{ID: newID(), TenantID: f.tenant, Name: "acme", Trades: refs(civil), RecordVersion: 1, CreatedAt: vendorStamp, UpdatedAt: vendorStamp})
	})

	assert.Equal(t, errcode.VendorNameTaken, codeOf(t, err))
	var n int
	require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT count(*) FROM vendor_trade WHERE tenant_id = $1`, f.tenant).Scan(&n))
	assert.Zero(t, n)
}

func TestAnUpdateReplacesTheTradeLinksAndAppliesOnlyToTheVersionBefore(t *testing.T) {
	f := newVendorStoreFixture(t)
	a, b, c := f.trade(t, f.tenant, "A", false), f.trade(t, f.tenant, "B", false), f.trade(t, f.tenant, "C", false)
	v := f.add(t, vendor.Vendor{Name: "Acme", Trades: refs(a, b), ClientApprovals: map[string]string{}, DocumentIDs: []uuid.UUID{}})
	next := v
	next.Name, next.Trades, next.RecordVersion, next.UpdatedAt = "Acme Ltd", refs(b, c), 2, vendorStamp.Add(time.Hour)
	stale := next
	stale.Name = "Acme again"

	require.NoError(t, f.in(t, f.tenant, func(ctx context.Context) error { return f.store.Update(ctx, next) }))
	err := f.in(t, f.tenant, func(ctx context.Context) error { return f.store.Update(ctx, stale) })

	assert.Equal(t, errcode.OptimisticLockConflict, codeOf(t, err), "a second write that read version 1 finds the row at version 2")
	got, err := f.store.Get(tenant2ctx(f.tenant), f.tenant, v.ID)
	require.NoError(t, err)
	assert.Equal(t, next, got, "the trades are now B and C and the version is 2")

	cleared := next
	cleared.Trades, cleared.RecordVersion = nil, 3
	require.NoError(t, f.in(t, f.tenant, func(ctx context.Context) error { return f.store.Update(ctx, cleared) }))
	got, err = f.store.Get(tenant2ctx(f.tenant), f.tenant, v.ID)
	require.NoError(t, err)
	assert.Empty(t, got.Trades, "an empty list clears every link")
}

func TestEveryWriteNeedsATransaction(t *testing.T) {
	f := newVendorStoreFixture(t)
	v := f.add(t, vendor.Vendor{Name: "Acme"})
	ctx := context.Background()

	assert.ErrorIs(t, f.store.Insert(ctx, v), postgres.ErrNoTx)
	assert.ErrorIs(t, f.store.Update(ctx, v), postgres.ErrNoTx)
	_, err := f.store.Lock(ctx, f.tenant, v.ID)
	assert.ErrorIs(t, err, postgres.ErrNoTx)
}

func TestAnApprovalDateThatIsNoDateIsAnErrorNotAWrite(t *testing.T) {
	f := newVendorStoreFixture(t)

	err := f.in(t, f.tenant, func(ctx context.Context) error {
		return f.store.Insert(ctx, vendor.Vendor{ID: newID(), TenantID: f.tenant, Name: "Acme", PrequalifiedUntil: text("soon"), RecordVersion: 1, CreatedAt: vendorStamp, UpdatedAt: vendorStamp})
	})
	assert.ErrorContains(t, err, "prequalified_until")

	v := f.add(t, vendor.Vendor{Name: "Beta"})
	v.PrequalifiedUntil, v.RecordVersion = text("2031-13-01"), 2
	err = f.in(t, f.tenant, func(ctx context.Context) error { return f.store.Update(ctx, v) })
	assert.ErrorContains(t, err, "prequalified_until")
}

func TestMissingClientsAreTheIdsOfNoClientOfTheTenantArchivedOnesIncluded(t *testing.T) {
	f := newVendorStoreFixture(t)
	live, archived := f.client(t, f.tenant, "Live", false), f.client(t, f.tenant, "Archived", true)
	foreign := f.client(t, newID(), "Foreign", false)
	unknown := newID()

	missing, err := f.store.MissingClients(tenant2ctx(f.tenant), f.tenant, []uuid.UUID{live, foreign, archived, unknown})

	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{foreign, unknown}, missing, "another tenant's client answers as an unknown one")
}

func TestAReadThatCannotReachTheDatabaseOrFindsAStoredRowUnreadableFails(t *testing.T) {
	f := newVendorStoreFixture(t)
	v := f.add(t, vendor.Vendor{Name: "Unreadable"})
	gone, cancel := context.WithCancel(tenant2ctx(f.tenant))
	cancel()

	_, errList := f.store.List(gone, f.tenant, vendor.ListQuery{Limit: 10})
	_, errClients := f.store.MissingClients(gone, f.tenant, []uuid.UUID{newID()})
	_, errGet := f.store.Get(gone, f.tenant, v.ID)

	assert.Error(t, errList)
	assert.Error(t, errClients)
	assert.Error(t, errGet)

	_, err := admin(t).Exec(context.Background(), `UPDATE vendor SET client_approvals = '[]'::jsonb WHERE id = $1`, v.ID)
	require.NoError(t, err)
	_, errRead := f.store.Get(tenant2ctx(f.tenant), f.tenant, v.ID)
	_, errPage := f.store.List(tenant2ctx(f.tenant), f.tenant, vendor.ListQuery{Limit: 10})
	assert.ErrorContains(t, errRead, "read client approvals")
	assert.ErrorContains(t, errPage, "read client approvals")
}

func TestTheListFiltersPagesAndNamesTradesWithoutAQueryPerVendor(t *testing.T) {
	f := newVendorStoreFixture(t)
	civil, plant := f.trade(t, f.tenant, "Civil", false), f.trade(t, f.tenant, "Plant", true)
	clientX, clientY := newID(), newID()
	f.add(t, vendor.Vendor{Name: "beta", Trades: refs(civil), ClientApprovals: map[string]string{clientX.String(): vendor.Approved}})
	f.add(t, vendor.Vendor{Name: "Alpha", Trades: refs(civil, plant), ClientApprovals: map[string]string{clientX.String(): vendor.NotApproved, clientY.String(): vendor.Approved}})
	f.add(t, vendor.Vendor{Name: "gamma_100%", ClientApprovals: map[string]string{clientY.String(): vendor.PendingPrequalification}})
	f.add(t, vendor.Vendor{Name: "Delta", ArchivedAt: &vendorStamp})
	f.add(t, vendor.Vendor{TenantID: newID(), Name: "Aardvark", Trades: nil})
	ctx := tenant2ctx(f.tenant)
	names := func(es []vendor.Entry) (out []string) {
		for _, e := range es {
			out = append(out, e.Name)
		}
		return out
	}
	list := func(q vendor.ListQuery) []vendor.Entry {
		if q.Limit == 0 {
			q.Limit = 10
		}
		es, err := f.store.List(ctx, f.tenant, q)
		require.NoError(t, err)
		return es
	}

	assert.Equal(t, []string{"Alpha", "beta", "gamma_100%"}, names(list(vendor.ListQuery{})), "archived vendors are left out")
	assert.Equal(t, []string{"Alpha", "beta", "Delta", "gamma_100%"}, names(list(vendor.ListQuery{IncludeArchived: true})))
	assert.Equal(t, []string{"Alpha", "beta"}, names(list(vendor.ListQuery{TradeID: &civil.ID})))
	assert.Equal(t, []string{"Alpha"}, names(list(vendor.ListQuery{TradeID: &plant.ID})), "a retired trade finds its vendors")
	assert.Equal(t, []string{"Alpha", "beta"}, names(list(vendor.ListQuery{ClientID: &clientX})), "any status")
	assert.Equal(t, []string{"beta"}, names(list(vendor.ListQuery{ClientID: &clientX, Approval: vendor.Approved})))
	assert.Equal(t, []string{"Alpha", "gamma_100%"}, names(list(vendor.ListQuery{ClientID: &clientY})))
	assert.Equal(t, []string{"gamma_100%"}, names(list(vendor.ListQuery{ClientID: &clientY, Approval: vendor.PendingPrequalification})))
	assert.Equal(t, []string{"gamma_100%"}, names(list(vendor.ListQuery{Prefix: "GAMMA_1"})), "a prefix is matched literally")
	assert.Empty(t, list(vendor.ListQuery{Prefix: "%"}))
	assert.Empty(t, list(vendor.ListQuery{Prefix: "_"}))

	first := list(vendor.ListQuery{Limit: 2})
	require.Len(t, first, 3, "one more than the page")
	after := first[1].Position()
	assert.Equal(t, []string{"gamma_100%"}, names(list(vendor.ListQuery{Limit: 2, After: &after})))
	assert.Equal(t, "alpha", first[0].NameKey)

	alpha := list(vendor.ListQuery{Prefix: "alpha"})[0]
	assert.Equal(t, refs(civil, plant), alpha.Trades, "the trades come by name with their retired flag")
	assert.True(t, slices.IsSortedFunc(alpha.Trades, func(a, b vendor.TradeRef) int { return bytes.Compare([]byte(a.Name), []byte(b.Name)) }))
}

func TestTheVendorListOrdersNamesBytewiseAndPagesOnWhenTheFilterChanges(t *testing.T) {
	f := newVendorStoreFixture(t)
	civil := f.trade(t, f.tenant, "Civil", false)
	f.add(t, vendor.Vendor{Name: "zulu"})
	f.add(t, vendor.Vendor{Name: "Émile", Trades: refs(civil)})
	f.add(t, vendor.Vendor{Name: "Apple", Trades: refs(civil)})
	f.add(t, vendor.Vendor{Name: "éclair"})
	ctx := tenant2ctx(f.tenant)
	list := func(q vendor.ListQuery) (names []string, es []vendor.Entry) {
		es, err := f.store.List(ctx, f.tenant, q)
		require.NoError(t, err)
		for _, e := range es {
			names = append(names, e.Name)
		}
		return names, es
	}

	all, entries := list(vendor.ListQuery{Limit: 10})
	require.Equal(t, []string{"Apple", "zulu", "éclair", "Émile"}, all, "lower-cased names compared byte by byte, not by the database collation")
	after := entries[1].Position()
	next, _ := list(vendor.ListQuery{Limit: 2, After: &after})
	assert.Equal(t, []string{"éclair", "Émile"}, next)
	filtered, _ := list(vendor.ListQuery{Limit: 2, After: &after, TradeID: &civil.ID})
	assert.Equal(t, []string{"Émile"}, filtered, "a filter added between pages applies from the same position")
}

func TestTheRecordsReadOfVendorsIsInIdOrderArchivedIncludedWithoutTradesAndPagesByKeyset(t *testing.T) {
	f := newVendorStoreFixture(t)
	civil := f.trade(t, f.tenant, "Civil", false)
	var ids []uuid.UUID
	for _, v := range []vendor.Vendor{
		{Name: "One", Trades: refs(civil), ClientApprovals: map[string]string{"c": "approved"}},
		{Name: "Two", ArchivedAt: &vendorStamp, PrequalifiedUntil: text("2031-02-03")}, {Name: "Three"}, {Name: "Four"},
	} {
		ids = append(ids, f.add(t, v).ID)
	}
	f.add(t, vendor.Vendor{TenantID: newID(), Name: "Elsewhere"})
	want := sortedIDs(ids...)
	read := func(tenant uuid.UUID, after *uuid.UUID, limit int) (out []vendor.Vendor) {
		out, err := f.store.ListAfter(tenant2ctx(tenant), tenant, after, limit)
		require.NoError(t, err)
		return out
	}
	idsOfVendors := func(vs []vendor.Vendor) (out []uuid.UUID) {
		for _, v := range vs {
			out = append(out, v.ID)
		}
		return out
	}

	assert.Equal(t, want[:3], idsOfVendors(read(f.tenant, nil, 3)))
	assert.Equal(t, want[2:], idsOfVendors(read(f.tenant, &want[1], 10)))
	assert.Empty(t, read(f.tenant, &want[3], 10))
	assert.Empty(t, read(newID(), nil, 10), "another tenant reads none")
	for _, v := range read(f.tenant, nil, 10) {
		assert.Empty(t, v.Trades, "a vendor of the records read has no trades")
		switch v.Name {
		case "One":
			assert.Equal(t, map[string]string{"c": "approved"}, v.ClientApprovals)
		case "Two":
			require.NotNil(t, v.ArchivedAt, "an archived vendor is read")
			assert.Equal(t, "2031-02-03", *v.PrequalifiedUntil)
		}
	}
}

func TestTheRecordsReadOfVendorsFailsWhenTheDatabaseCannotBeReached(t *testing.T) {
	f := newVendorStoreFixture(t)
	gone, cancel := context.WithCancel(tenant2ctx(f.tenant))
	cancel()

	_, err := f.store.ListAfter(gone, f.tenant, nil, 10)

	require.Error(t, err)
	_, coded := errcode.As(err)
	assert.False(t, coded)
}
