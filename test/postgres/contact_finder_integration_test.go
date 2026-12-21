//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pgcontact "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/contact"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/vendor"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

type finderFixture struct {
	clients clientFixture
	vendors vendorStoreFixture
	finder  *pgcontact.Finder
	tenant  uuid.UUID
}

func newFinderFixture(t *testing.T) finderFixture {
	t.Helper()
	clients := newClientFixture(t)
	return finderFixture{clients: clients, vendors: newVendorStoreFixture(t), finder: pgcontact.NewFinder(appPool(t)), tenant: clients.tenant}
}

func (f finderFixture) hold(t *testing.T, kind string, record uuid.UUID, hashes ...string) {
	t.Helper()
	store := pgcontact.NewStore()
	require.NoError(t, f.clients.in(t, f.tenant, func(ctx context.Context) error {
		return store.Replace(ctx, f.tenant, kind, record, hashes)
	}))
}

func TestFindGivesTheClientsAndVendorsHoldingAHashInKindThenIdOrder(t *testing.T) {
	f := newFinderFixture(t)
	a, b := f.clients.add(t, clientNamed("A")), f.clients.add(t, clientNamed("B"))
	v := f.vendors.add(t, vendor.Vendor{Name: "V", TenantID: f.tenant})
	other := f.clients.add(t, clientNamed("Other"))
	f.hold(t, port.KindClient, a.ID, "v1:ann", "v1:shared")
	f.hold(t, port.KindClient, b.ID, "v2:ann")
	f.hold(t, port.KindVendor, v.ID, "v2:shared", "v1:ann")
	f.hold(t, port.KindClient, other.ID, "v1:bob")
	ctx := tenant2ctx(f.tenant)

	got, err := f.finder.Find(ctx, f.tenant, []string{"v1:ann", "v2:ann", "v2:shared"})
	require.NoError(t, err)
	want := []port.RecordRef{{Kind: port.KindClient, ID: a.ID}, {Kind: port.KindClient, ID: b.ID}, {Kind: port.KindVendor, ID: v.ID}}
	if b.ID.String() < a.ID.String() {
		want[0], want[1] = want[1], want[0]
	}
	assert.Equal(t, want, got, "a record holding two of the hashes is listed once")

	none, err := f.finder.Find(ctx, f.tenant, nil)
	require.NoError(t, err)
	assert.Empty(t, none, "no hash finds no record")

	missing, err := f.finder.Find(ctx, f.tenant, []string{"v1:nobody"})
	require.NoError(t, err)
	assert.Empty(t, missing)
}

func TestFindReadsOnlyTheTenantsOwnHashes(t *testing.T) {
	f := newFinderFixture(t)
	mine := f.clients.add(t, clientNamed("Mine"))
	f.hold(t, port.KindClient, mine.ID, "v1:ann")
	elsewhere := newID()
	theirs := f.clients.add(t, client.Client{Name: "Theirs", TenantID: elsewhere})
	require.NoError(t, f.clients.in(t, elsewhere, func(ctx context.Context) error {
		return pgcontact.NewStore().Replace(ctx, elsewhere, port.KindClient, theirs.ID, []string{"v1:ann"})
	}))

	got, err := f.finder.Find(tenant2ctx(f.tenant), f.tenant, []string{"v1:ann"})
	require.NoError(t, err)
	assert.Equal(t, []port.RecordRef{{Kind: port.KindClient, ID: mine.ID}}, got)
}

func TestKeyVersionsAreTheNumbersOfTheHashesHeldInNumericOrder(t *testing.T) {
	f := newFinderFixture(t)
	a := f.clients.add(t, clientNamed("A"))
	v := f.vendors.add(t, vendor.Vendor{Name: "V", TenantID: f.tenant})
	f.hold(t, port.KindClient, a.ID, "v2:a", "v10:b", "v2:c")
	f.hold(t, port.KindVendor, v.ID, "v1:d")
	ctx := tenant2ctx(f.tenant)

	got, err := f.finder.KeyVersions(ctx, f.tenant)
	require.NoError(t, err)
	assert.Equal(t, []int{1, 2, 10}, got, "10 follows 2")

	empty, err := f.finder.KeyVersions(tenant2ctx(newID()), newID())
	require.NoError(t, err)
	assert.Empty(t, empty, "a tenant with no hashes has no key version")
}

func TestAFinderReadThatCannotReachTheDatabaseFails(t *testing.T) {
	f := newFinderFixture(t)
	ctx, cancel := context.WithCancel(tenant2ctx(f.tenant))
	cancel()

	_, err := f.finder.Find(ctx, f.tenant, []string{"v1:a"})
	assert.Error(t, err)
	_, err = f.finder.KeyVersions(ctx, f.tenant)
	assert.Error(t, err)
}
