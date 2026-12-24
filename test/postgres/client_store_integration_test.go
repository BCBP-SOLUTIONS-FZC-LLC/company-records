//go:build integration

package postgres_test

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	pgclient "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

type clientFixture struct {
	tr     *postgres.Transactor
	store  *pgclient.Store
	tenant uuid.UUID
}

func newClientFixture(t *testing.T) clientFixture {
	t.Helper()
	pool := appPool(t)
	return clientFixture{tr: postgres.NewTransactor(pool, port.NopMetrics{}), store: pgclient.NewStore(pool), tenant: newID()}
}

func (f clientFixture) in(t *testing.T, tenant uuid.UUID, fn func(ctx context.Context) error) error {
	t.Helper()
	return f.tr.RunInTenantTx(context.Background(), tenant, fn)
}

func (f clientFixture) add(t *testing.T, c client.Client) client.Client {
	t.Helper()
	if c.ID == uuid.Nil {
		c.ID = newID()
	}
	if c.TenantID == uuid.Nil {
		c.TenantID = f.tenant
	}
	if c.Kind == "" {
		c.Kind = client.KindOwner
	}
	c.RecordVersion = 1
	c.CreatedAt = time.Date(2030, 1, 2, 3, 4, 5, 123456000, time.UTC)
	c.UpdatedAt = c.CreatedAt
	require.NoError(t, f.in(t, c.TenantID, func(ctx context.Context) error { return f.store.Insert(ctx, c) }))
	return c
}

func (f clientFixture) get(t *testing.T, tenant, id uuid.UUID) (client.Client, error) {
	t.Helper()
	return f.store.Get(tenant2ctx(tenant), tenant, id)
}

// tenant2ctx is a context whose pool reads run as the tenant, as a request's do.
func tenant2ctx(tenant uuid.UUID) context.Context {
	return postgres.WithTenant(context.Background(), tenant)
}

func ptr(s string) *string { return &s }

func clientNamed(name string) client.Client { return client.Client{Name: name} }

func TestAClientRoundTripsEveryField(t *testing.T) {
	f := newClientFixture(t)
	archived := time.Date(2030, 2, 3, 4, 5, 6, 789000000, time.UTC)
	want := f.add(t, client.Client{
		Name: "Acme Ltd", Kind: client.KindConsultant, Sector: ptr("energy"), Region: ptr("north"), PortalURL: ptr("https://acme.example/portal"),
		PackagingRules: json.RawMessage(`{"max_file_bytes":2097152}`), ArchivedAt: &archived, Ciphertext: "vault:v1:abc",
	})

	got, err := f.get(t, f.tenant, want.ID)

	require.NoError(t, err)
	assert.JSONEq(t, string(want.PackagingRules), string(got.PackagingRules))
	got.PackagingRules, want.PackagingRules = nil, nil
	assert.Equal(t, want, got)
}

func TestAClientWithNoOptionalFieldReadsBackEmpty(t *testing.T) {
	f := newClientFixture(t)
	want := f.add(t, client.Client{Name: "Plain"})

	got, err := f.get(t, f.tenant, want.ID)

	require.NoError(t, err)
	assert.Nil(t, got.Sector)
	assert.Nil(t, got.PortalURL)
	assert.Nil(t, got.PackagingRules)
	assert.Nil(t, got.ArchivedAt)
	assert.Empty(t, got.Ciphertext)
	var nulls int
	require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT count(*) FROM client WHERE id = $1 AND packaging_rules IS NULL AND protected IS NULL`, want.ID).Scan(&nulls))
	assert.Equal(t, 1, nulls, "an empty field is NULL in the table")
}

func TestAMissingClientAndAnotherTenantsClientAnswerNotFound(t *testing.T) {
	f := newClientFixture(t)
	mine := f.add(t, client.Client{Name: "Mine"})

	_, errMissing := f.get(t, f.tenant, newID())
	_, errOther := f.get(t, newID(), mine.ID)
	errLock := f.in(t, f.tenant, func(ctx context.Context) error { _, err := f.store.Lock(ctx, f.tenant, newID()); return err })
	errCross := f.in(t, f.tenant, func(ctx context.Context) error { _, err := f.store.Lock(ctx, newID(), mine.ID); return err })
	errShared := f.in(t, f.tenant, func(ctx context.Context) error { _, err := f.store.LockShared(ctx, f.tenant, newID()); return err })
	errSharedCross := f.in(t, f.tenant, func(ctx context.Context) error { _, err := f.store.LockShared(ctx, newID(), mine.ID); return err })

	for _, err := range []error{errMissing, errOther, errLock, errCross, errShared, errSharedCross} {
		assert.Equal(t, errcode.ClientNotFound, codeOf(t, err))
	}
}

func TestASharedLockReadsTheClientAndMakesAnArchiveWaitForTheTransaction(t *testing.T) {
	f := newClientFixture(t)
	c := f.add(t, client.Client{Name: "Held"})
	archived := make(chan error, 1)

	err := f.in(t, f.tenant, func(ctx context.Context) error {
		got, err := f.store.LockShared(ctx, f.tenant, c.ID)
		require.NoError(t, err)
		assert.Equal(t, c, got)
		// A second transaction on its own connection: the pool's lock timeout would end a wait.
		require.NoError(t, f.in(t, f.tenant, func(ctx context.Context) error {
			other, err := f.store.LockShared(ctx, f.tenant, c.ID)
			assert.Equal(t, c, other)
			return err
		}), "a shared lock does not exclude another reader")
		go func() {
			next := c
			next.ArchivedAt, next.RecordVersion = &vendorStamp, c.RecordVersion+1
			archived <- f.in(t, f.tenant, func(ctx context.Context) error { return f.store.Update(ctx, next) })
		}()
		waitForBlockedBackend(t, "UPDATE client")
		select {
		case err := <-archived:
			t.Errorf("the archive ran under a shared lock: %v", err)
		default:
		}
		return nil
	})

	require.NoError(t, err)
	require.NoError(t, <-archived)
	got, err := f.get(t, f.tenant, c.ID)
	require.NoError(t, err)
	assert.NotNil(t, got.ArchivedAt)
}

func TestANameIsUniqueIgnoringCaseInATenantAndFreeInAnother(t *testing.T) {
	f := newClientFixture(t)
	archived := time.Date(2030, 2, 3, 4, 5, 6, 0, time.UTC)
	f.add(t, client.Client{Name: "Acme Ltd", ArchivedAt: &archived})
	other := newID()

	again := client.Client{ID: newID(), TenantID: f.tenant, Name: "ACME ltd", Kind: client.KindOwner, RecordVersion: 1}
	err := f.in(t, f.tenant, func(ctx context.Context) error { return f.store.Insert(ctx, again) })

	assert.Equal(t, errcode.ClientNameTaken, codeOf(t, err), "an archived client keeps its name")
	f.add(t, client.Client{Name: "Acme Ltd", TenantID: other})
}

func TestAnUpdateWritesEveryFieldAndAppliesOnlyAtThePreviousVersion(t *testing.T) {
	f := newClientFixture(t)
	c := f.add(t, client.Client{Name: "Acme", Sector: ptr("energy")})
	later := c.CreatedAt.Add(time.Hour)
	next := c
	next.Name, next.Sector, next.Region, next.RecordVersion, next.UpdatedAt = "Acme Ltd", nil, ptr("north"), 2, later
	next.PackagingRules, next.Ciphertext = json.RawMessage(`{"max_package_bytes":1048576}`), "vault:v1:new"

	require.NoError(t, f.in(t, f.tenant, func(ctx context.Context) error { return f.store.Update(ctx, next) }))
	got, err := f.get(t, f.tenant, c.ID)
	require.NoError(t, err)
	assert.Equal(t, "Acme Ltd", got.Name)
	assert.Nil(t, got.Sector)
	assert.Equal(t, "north", *got.Region)
	assert.EqualValues(t, 2, got.RecordVersion)
	assert.True(t, got.UpdatedAt.Equal(later))
	assert.True(t, got.CreatedAt.Equal(c.CreatedAt), "the creation time stays")
	assert.Equal(t, "vault:v1:new", got.Ciphertext)

	stale := next
	stale.RecordVersion = 2
	err = f.in(t, f.tenant, func(ctx context.Context) error { return f.store.Update(ctx, stale) })
	assert.Equal(t, errcode.OptimisticLockConflict, codeOf(t, err), "the row is at version 2, not 1")
}

func TestARenameToATakenNameAnswersNameTakenAndACaseOnlyRenameIsAllowed(t *testing.T) {
	f := newClientFixture(t)
	f.add(t, client.Client{Name: "Taken"})
	c := f.add(t, client.Client{Name: "acme"})

	rename := func(name string) error {
		next := c
		next.Name, next.RecordVersion = name, c.RecordVersion+1
		return f.in(t, f.tenant, func(ctx context.Context) error { return f.store.Update(ctx, next) })
	}

	assert.Equal(t, errcode.ClientNameTaken, codeOf(t, rename("TAKEN")))
	assert.NoError(t, rename("ACME"))
}

func TestAWriteOutsideATransactionIsRefused(t *testing.T) {
	f := newClientFixture(t)
	c := client.Client{ID: newID(), TenantID: f.tenant, Name: "x", Kind: client.KindOwner, RecordVersion: 2}
	ctx := tenant2ctx(f.tenant)

	assert.ErrorIs(t, f.store.Insert(ctx, c), postgres.ErrNoTx)
	assert.ErrorIs(t, f.store.Update(ctx, c), postgres.ErrNoTx)
	_, err := f.store.Lock(ctx, f.tenant, c.ID)
	assert.ErrorIs(t, err, postgres.ErrNoTx)
	_, err = f.store.LockShared(ctx, f.tenant, c.ID)
	assert.ErrorIs(t, err, postgres.ErrNoTx)
}

func TestEveryClientStoreCallReportsADatabaseFailure(t *testing.T) {
	f := newClientFixture(t)
	c := client.Client{ID: newID(), TenantID: f.tenant, Name: "x", Kind: client.KindOwner, RecordVersion: 2}

	err := f.in(t, f.tenant, func(ctx context.Context) error {
		poison(t, ctx)
		errInsert := f.store.Insert(ctx, c)
		_, errGet := f.store.Get(ctx, f.tenant, c.ID)
		_, errLock := f.store.Lock(ctx, f.tenant, c.ID)
		_, errShared := f.store.LockShared(ctx, f.tenant, c.ID)
		errUpdate := f.store.Update(ctx, c)
		_, errList := f.store.List(ctx, f.tenant, client.ListQuery{Limit: 1})
		for name, e := range map[string]error{"insert": errInsert, "get": errGet, "lock": errLock, "shared lock": errShared, "update": errUpdate, "list": errList} {
			assert.Error(t, e, name)
			_, coded := errcode.As(e)
			assert.False(t, coded, name+" is no catalogue error")
		}
		return assert.AnError
	})

	require.ErrorIs(t, err, assert.AnError)
}

func names(entries []client.Entry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Name
	}
	return out
}

func list(t *testing.T, f clientFixture, tenant uuid.UUID, q client.ListQuery) []client.Entry {
	t.Helper()
	got, err := f.store.List(tenant2ctx(tenant), tenant, q)
	require.NoError(t, err)
	return got
}

func TestTheListIsInBytewiseLowerCaseNameOrderAndPagesByKeyset(t *testing.T) {
	f := newClientFixture(t)
	for _, n := range []string{"beta", "Alpha", "alpha two", "Zulu", "ALPHA ONE", "Émile"} {
		f.add(t, client.Client{Name: n})
	}

	first := list(t, f, f.tenant, client.ListQuery{Limit: 2})
	assert.Equal(t, []string{"Alpha", "ALPHA ONE", "alpha two"}, names(first), "one more than the limit, so the caller sees a next page")
	assert.Equal(t, "alpha", first[0].NameKey)

	var all []string
	var after *client.Position
	for range 3 {
		page := list(t, f, f.tenant, client.ListQuery{Limit: 2, After: after})
		if len(page) > 2 {
			page = page[:2]
		}
		all = append(all, names(page)...)
		pos := page[len(page)-1].Position()
		after = &pos
	}
	assert.Equal(t, []string{"Alpha", "ALPHA ONE", "alpha two", "beta", "Zulu", "Émile"}, all, "a non-ASCII name sorts after ASCII, whatever the database collation")
}

func TestTheListFiltersByPrefixKindAndArchiveWithinTheTenant(t *testing.T) {
	f := newClientFixture(t)
	archived := time.Date(2030, 2, 3, 4, 5, 6, 0, time.UTC)
	f.add(t, client.Client{Name: "100% Power", Kind: client.KindOwner})
	f.add(t, client.Client{Name: "100x Power"})
	f.add(t, client.Client{Name: "a_b", Kind: client.KindConsultant})
	f.add(t, client.Client{Name: "axb"})
	f.add(t, client.Client{Name: "Old Co", ArchivedAt: &archived})
	f.add(t, client.Client{Name: "Elsewhere", TenantID: newID()})

	assert.Equal(t, []string{"100% Power"}, names(list(t, f, f.tenant, client.ListQuery{Prefix: "100%", Limit: 10})), "a LIKE character in the prefix is literal")
	assert.Equal(t, []string{"a_b"}, names(list(t, f, f.tenant, client.ListQuery{Prefix: "A_", Limit: 10})), "the prefix ignores case")
	assert.Equal(t, []string{"a_b"}, names(list(t, f, f.tenant, client.ListQuery{Kind: client.KindConsultant, Limit: 10})))
	assert.NotContains(t, names(list(t, f, f.tenant, client.ListQuery{Limit: 10})), "Old Co", "archived clients are left out by default")
	assert.Contains(t, names(list(t, f, f.tenant, client.ListQuery{IncludeArchived: true, Limit: 10})), "Old Co")
	assert.NotContains(t, names(list(t, f, f.tenant, client.ListQuery{IncludeArchived: true, Limit: 10})), "Elsewhere")
	assert.Empty(t, list(t, f, newID(), client.ListQuery{Limit: 10}), "another tenant lists none")
	assert.Empty(t, list(t, f, f.tenant, client.ListQuery{Prefix: `\`, Limit: 10}), "a backslash is literal too")
}

// sortedIDs are ids in byte order, the order of the records read.
func sortedIDs(ids ...uuid.UUID) []uuid.UUID {
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	return ids
}

func TestTheRecordsReadOfClientsIsInIdOrderArchivedIncludedAndPagesByKeyset(t *testing.T) {
	f := newClientFixture(t)
	archived := time.Date(2030, 2, 3, 4, 5, 6, 0, time.UTC)
	var ids []uuid.UUID
	for _, c := range []client.Client{{Name: "One"}, {Name: "Two", ArchivedAt: &archived}, {Name: "Three"}, {Name: "Four"}} {
		ids = append(ids, f.add(t, c).ID)
	}
	f.add(t, client.Client{Name: "Elsewhere", TenantID: newID()})
	want := sortedIDs(ids...)
	read := func(after *uuid.UUID, limit int) []client.Client {
		got, err := f.store.ListAfter(tenant2ctx(f.tenant), f.tenant, after, limit)
		require.NoError(t, err)
		return got
	}
	idsOfClients := func(cs []client.Client) (out []uuid.UUID) {
		for _, c := range cs {
			out = append(out, c.ID)
		}
		return out
	}

	assert.Equal(t, want[:3], idsOfClients(read(nil, 3)), "the first rows of the tenant, and none of another")
	assert.Equal(t, want[2:], idsOfClients(read(&want[1], 10)), "the rows after an id")
	assert.Empty(t, read(&want[3], 10))
	assert.Empty(t, f.must(t, newID()), "another tenant reads none")
	var withArchive client.Client
	for _, c := range read(nil, 10) {
		if c.Name == "Two" {
			withArchive = c
		}
	}
	require.NotNil(t, withArchive.ArchivedAt, "an archived client is read, with its archive time")
}

func (f clientFixture) must(t *testing.T, tenant uuid.UUID) []client.Client {
	t.Helper()
	got, err := f.store.ListAfter(tenant2ctx(tenant), tenant, nil, 10)
	require.NoError(t, err)
	return got
}

func TestTheRecordsReadOfClientsFailsWhenTheDatabaseCannotBeReached(t *testing.T) {
	f := newClientFixture(t)
	gone, cancel := context.WithCancel(tenant2ctx(f.tenant))
	cancel()

	_, err := f.store.ListAfter(gone, f.tenant, nil, 10)

	require.Error(t, err)
	_, coded := errcode.As(err)
	assert.False(t, coded)
}
