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
	pglibrary "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/library"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/library"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

var libraryStamp = time.Date(2020, 1, 2, 3, 4, 5, 123456000, time.UTC)

type libraryStoreFixture struct {
	tr      *postgres.Transactor
	store   *pglibrary.Store
	clients *pgclient.Store
	tenant  uuid.UUID
}

func newLibraryStoreFixture(t *testing.T) libraryStoreFixture {
	t.Helper()
	pool := longLockPool(t)
	return libraryStoreFixture{
		tr: postgres.NewTransactor(pool, port.NopMetrics{}), store: pglibrary.NewStore(pool), clients: pgclient.NewStore(pool), tenant: newID(),
	}
}

func (f libraryStoreFixture) in(tenant uuid.UUID, fn func(ctx context.Context) error) error {
	return f.tr.RunInTenantTx(context.Background(), tenant, fn)
}

func (f libraryStoreFixture) client(t *testing.T, tenant uuid.UUID) uuid.UUID {
	t.Helper()
	c := client.Client{ID: newID(), TenantID: tenant, Name: "Client " + newID().String(), Kind: client.KindOwner, RecordVersion: 1, CreatedAt: libraryStamp, UpdatedAt: libraryStamp}
	require.NoError(t, f.in(tenant, func(ctx context.Context) error { return f.clients.Insert(ctx, c) }))
	return c.ID
}

// spec is the content of an item a test adds with its first version.
type spec struct {
	kind   string
	dept   uuid.UUID
	client *uuid.UUID
	title  string
	valid  *string
	review *string
}

func (f libraryStoreFixture) add(t *testing.T, tenant uuid.UUID, s spec) library.Entry {
	t.Helper()
	if s.kind == "" {
		s.kind = library.KindPolicy
	}
	if s.dept == uuid.Nil {
		s.dept = newID()
	}
	if s.title == "" {
		s.title = "Title"
	}
	if s.valid == nil && s.review == nil {
		s.valid = text("2031-01-01")
	}
	item := library.Item{ID: newID(), TenantID: tenant, Kind: s.kind, OwningDepartmentID: s.dept, ClientID: s.client, CreatedAt: libraryStamp}
	first := library.Version{
		ID: newID(), TenantID: tenant, ItemID: item.ID, No: 1, Title: s.title, ValidUntil: s.valid, ReviewBy: s.review,
		DocumentIDs: []uuid.UUID{}, RecordedBy: newID(), CreatedAt: libraryStamp,
	}
	var inserted bool
	require.NoError(t, f.in(tenant, func(ctx context.Context) (err error) { inserted, err = f.store.Insert(ctx, item, first); return err }))
	require.True(t, inserted)
	return f.read(t, tenant, item.ID)
}

func (f libraryStoreFixture) read(t *testing.T, tenant, id uuid.UUID) library.Entry {
	t.Helper()
	e, err := f.store.Get(tenant2ctx(tenant), tenant, id)
	require.NoError(t, err)
	return e
}

// next writes the version after the current one of an item.
func (f libraryStoreFixture) next(t *testing.T, e library.Entry, mod func(*library.Version)) library.Entry {
	t.Helper()
	v := e.Version.Following(newID(), newID(), libraryStamp, e.Item.Retired)
	if mod != nil {
		mod(&v)
	}
	require.NoError(t, f.in(e.Item.TenantID, func(ctx context.Context) error { return f.store.InsertVersion(ctx, v) }))
	return f.read(t, e.Item.TenantID, e.Item.ID)
}

func idsOf(entries []library.Entry) []uuid.UUID {
	out := make([]uuid.UUID, len(entries))
	for i, e := range entries {
		out[i] = e.Item.ID
	}
	return out
}

func byID(entries ...library.Entry) []uuid.UUID {
	ids := idsOf(entries)
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	return ids
}

func TestALibraryItemRoundTripsEveryFieldWithItsCurrentVersion(t *testing.T) {
	f := newLibraryStoreFixture(t)
	clientID := f.client(t, f.tenant)
	item := library.Item{ID: newID(), TenantID: f.tenant, Kind: library.KindStandingQualification, OwningDepartmentID: newID(), ClientID: &clientID, CreatedAt: libraryStamp}
	first := library.Version{
		ID: newID(), TenantID: f.tenant, ItemID: item.ID, No: 1, Title: "Prequalified", ReviewBy: text("2031-02-03"),
		DocumentIDs: []uuid.UUID{newID(), newID()}, RecordedBy: newID(), Ciphertext: "enc|opaque", CreatedAt: libraryStamp,
	}

	var inserted bool
	require.NoError(t, f.in(f.tenant, func(ctx context.Context) (err error) { inserted, err = f.store.Insert(ctx, item, first); return err }))
	got := f.read(t, f.tenant, item.ID)

	assert.True(t, inserted)
	assert.Equal(t, first, got.Version)
	want := item
	want.CurrentVersionNo, want.ExpiresOn, want.UpdatedAt = 1, "2031-02-03", got.Item.UpdatedAt
	assert.Equal(t, want, got.Item)
	assert.False(t, got.Item.UpdatedAt.IsZero())

	locked := library.Item{}
	require.NoError(t, f.in(f.tenant, func(ctx context.Context) (err error) { locked, err = f.store.Lock(ctx, f.tenant, item.ID); return err }))
	assert.Equal(t, got.Item, locked)

	byVersion, err := f.store.Version(tenant2ctx(f.tenant), f.tenant, first.ID)
	require.NoError(t, err)
	assert.Equal(t, got, byVersion)
}

func TestAVersionWithNothingOptionalReadsBackEmptyNotNull(t *testing.T) {
	f := newLibraryStoreFixture(t)

	got := f.add(t, f.tenant, spec{title: "Bare", valid: text("2031-01-01")})

	assert.Nil(t, got.Version.ReviewBy)
	assert.NotNil(t, got.Version.DocumentIDs)
	assert.Empty(t, got.Version.DocumentIDs)
	assert.Equal(t, "", got.Version.Ciphertext)
	assert.Nil(t, got.Item.ClientID)
	assert.Nil(t, got.Item.SourceContentVersionID)
	assert.Nil(t, got.Item.SourceTenderID)
	var nulls int
	require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT count(*) FROM library_item_version WHERE id = $1 AND protected IS NULL AND review_by IS NULL`, got.Version.ID).Scan(&nulls))
	assert.Equal(t, 1, nulls, "an empty field is NULL in the table")
}

func TestAMissingItemAndAnotherTenantsItemAnswerNotFound(t *testing.T) {
	f := newLibraryStoreFixture(t)
	mine := f.add(t, f.tenant, spec{})

	_, errMissing := f.store.Get(tenant2ctx(f.tenant), f.tenant, newID())
	_, errOther := f.store.Get(tenant2ctx(newID()), newID(), mine.Item.ID)
	_, errVersion := f.store.Version(tenant2ctx(f.tenant), f.tenant, newID())
	_, errVersionOther := f.store.Version(tenant2ctx(newID()), newID(), mine.Version.ID)
	_, errSource := f.store.BySource(tenant2ctx(f.tenant), f.tenant, newID())
	errLock := f.in(f.tenant, func(ctx context.Context) error { _, err := f.store.Lock(ctx, f.tenant, newID()); return err })
	errCross := f.in(f.tenant, func(ctx context.Context) error { _, err := f.store.Lock(ctx, newID(), mine.Item.ID); return err })

	for name, err := range map[string]error{
		"get": errMissing, "get of another tenant": errOther, "version": errVersion, "version of another tenant": errVersionOther,
		"by source": errSource, "lock": errLock, "lock of another tenant": errCross,
	} {
		assert.Equal(t, errcode.LibraryItemNotFound, codeOf(t, err), name)
	}
}

func TestAnItemOfASourceContentVersionIsMadeOnceAndAFurtherInsertFindsIt(t *testing.T) {
	f := newLibraryStoreFixture(t)
	source, fromTender := newID(), newID()
	promote := func(title string) (library.Item, library.Version) {
		item := library.Item{
			ID: newID(), TenantID: f.tenant, Kind: library.KindApprovedAnswer, OwningDepartmentID: newID(),
			SourceContentVersionID: &source, SourceTenderID: &fromTender, CreatedAt: libraryStamp,
		}
		return item, library.Version{
			ID: newID(), TenantID: f.tenant, ItemID: item.ID, No: 1, Title: title, ReviewBy: text("2031-01-01"),
			DocumentIDs: []uuid.UUID{}, RecordedBy: newID(), CreatedAt: libraryStamp,
		}
	}
	firstItem, firstVersion := promote("First title")
	secondItem, secondVersion := promote("Second title")
	var inserted bool

	require.NoError(t, f.in(f.tenant, func(ctx context.Context) (err error) {
		inserted, err = f.store.Insert(ctx, firstItem, firstVersion)
		return err
	}))
	assert.True(t, inserted)
	require.NoError(t, f.in(f.tenant, func(ctx context.Context) (err error) {
		inserted, err = f.store.Insert(ctx, secondItem, secondVersion)
		return err
	}))
	assert.False(t, inserted, "the second call finds the item")

	found, err := f.store.BySource(tenant2ctx(f.tenant), f.tenant, source)
	require.NoError(t, err)
	assert.Equal(t, firstItem.ID, found.Item.ID)
	assert.Equal(t, firstVersion.ID, found.Version.ID)
	assert.Equal(t, "First title", found.Version.Title, "the first title stands")
	assert.Equal(t, &fromTender, found.Item.SourceTenderID)
	var items, versions int
	require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT count(*) FROM library_item WHERE tenant_id = $1`, f.tenant).Scan(&items))
	require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT count(*) FROM library_item_version WHERE tenant_id = $1`, f.tenant).Scan(&versions))
	assert.Equal(t, 1, items)
	assert.Equal(t, 1, versions, "the refused item left no version")

	other := newID()
	f.add(t, other, spec{kind: library.KindApprovedAnswer})
	require.NoError(t, f.in(other, func(ctx context.Context) (err error) {
		item, version := promote("Another tenant")
		item.TenantID, version.TenantID = other, other
		inserted, err = f.store.Insert(ctx, item, version)
		return err
	}))
	assert.True(t, inserted, "a source is unique within a tenant only")
}

func TestAnInsertThatBreaksAnItemRuleIsAnErrorNotAWrite(t *testing.T) {
	f := newLibraryStoreFixture(t)
	someone := newID()
	base := func() (library.Item, library.Version) {
		item := library.Item{ID: newID(), TenantID: f.tenant, Kind: library.KindPolicy, OwningDepartmentID: newID(), CreatedAt: libraryStamp}
		return item, library.Version{
			ID: newID(), TenantID: f.tenant, ItemID: item.ID, No: 1, Title: "T", ValidUntil: text("2031-01-01"),
			DocumentIDs: []uuid.UUID{}, RecordedBy: someone, CreatedAt: libraryStamp,
		}
	}
	cases := map[string]func(*library.Item, *library.Version){
		"a client on a policy": func(i *library.Item, _ *library.Version) { i.ClientID = &someone },
		"a source on a policy": func(i *library.Item, _ *library.Version) {
			i.SourceContentVersionID, i.SourceTenderID = &someone, &someone
		},
		"a retired first version":    func(_ *library.Item, v *library.Version) { v.Retired = true },
		"both dates":                 func(_ *library.Item, v *library.Version) { v.ReviewBy = text("2030-01-01") },
		"no date":                    func(_ *library.Item, v *library.Version) { v.ValidUntil = nil },
		"an empty title":             func(_ *library.Item, v *library.Version) { v.Title = "" },
		"a date that is no date":     func(_ *library.Item, v *library.Version) { v.ValidUntil = text("soon") },
		"a review date that is none": func(_ *library.Item, v *library.Version) { v.ValidUntil, v.ReviewBy = nil, text("2031-13-01") },
		"a number other than 1":      func(_ *library.Item, v *library.Version) { v.No = 2 },
		"21 documents":               func(_ *library.Item, v *library.Version) { v.DocumentIDs = slices.Repeat([]uuid.UUID{someone}, 21) },
		"a client that is not a row": func(i *library.Item, _ *library.Version) {
			i.Kind, i.ClientID = library.KindStandingQualification, &someone
		},
		"a title of 301 characters":   func(_ *library.Item, v *library.Version) { v.Title = string(bytes.Repeat([]byte("a"), 301)) },
		"a kind that is not a kind":   func(i *library.Item, _ *library.Version) { i.Kind = "template" },
		"a version of another item":   func(_ *library.Item, v *library.Version) { v.ItemID = newID() },
		"a version of another tenant": func(_ *library.Item, v *library.Version) { v.TenantID = newID() },
	}
	for name, mod := range cases {
		t.Run(name, func(t *testing.T) {
			item, v := base()
			mod(&item, &v)

			err := f.in(f.tenant, func(ctx context.Context) error { _, err := f.store.Insert(ctx, item, v); return err })

			assert.Error(t, err)
			var n int
			require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT count(*) FROM library_item WHERE id = $1`, item.ID).Scan(&n))
			assert.Zero(t, n, "the item and its version commit together or not at all")
		})
	}
}

func TestANewVersionMovesTheItemsCurrentFieldsAndTheRetiredFlagFollowsIt(t *testing.T) {
	f := newLibraryStoreFixture(t)
	first := f.add(t, f.tenant, spec{title: "One", valid: text("2031-01-01")})

	second := f.next(t, first, func(v *library.Version) { v.Title, v.ValidUntil, v.ReviewBy = "Two", nil, text("2032-02-02") })
	retired := f.next(t, second, func(v *library.Version) { v.Retired = true })
	back := f.next(t, retired, func(v *library.Version) { v.Retired = false })

	assert.Equal(t, 2, second.Item.CurrentVersionNo)
	assert.Equal(t, "2032-02-02", second.Item.ExpiresOn)
	assert.Equal(t, "Two", second.Version.Title)
	assert.False(t, second.Item.Retired)
	assert.True(t, retired.Item.Retired)
	assert.Equal(t, 3, retired.Item.CurrentVersionNo)
	assert.False(t, back.Item.Retired)
	assert.Equal(t, 4, back.Item.CurrentVersionNo)

	byVersion, err := f.store.Version(tenant2ctx(f.tenant), f.tenant, first.Version.ID)
	require.NoError(t, err)
	assert.Equal(t, "One", byVersion.Version.Title, "an old version reads as it was")
	assert.Equal(t, 4, byVersion.Item.CurrentVersionNo, "with the item as it now stands")
}

func TestAVersionNumberAlreadyTakenAnswersAConflictAndOneThatSkipsOrRetiresAgainIsRefused(t *testing.T) {
	f := newLibraryStoreFixture(t)
	first := f.add(t, f.tenant, spec{})
	second := f.next(t, first, nil)
	retired := f.next(t, second, func(v *library.Version) { v.Retired = true })
	insert := func(v library.Version) error {
		return f.in(f.tenant, func(ctx context.Context) error { return f.store.InsertVersion(ctx, v) })
	}

	stale := second.Version.Following(newID(), newID(), libraryStamp, false)
	stale.No = 2
	gap := retired.Version.Following(newID(), newID(), libraryStamp, false)
	gap.No = 6
	again := retired.Version.Following(newID(), newID(), libraryStamp, true)

	assert.Equal(t, errcode.OptimisticLockConflict, codeOf(t, insert(stale)), "number 2 exists")
	errGap := insert(gap)
	require.Error(t, errGap)
	_, coded := errcode.As(errGap)
	assert.False(t, coded, "a gap in the numbers is a fault, not a conflict")
	assert.Error(t, insert(again), "a retired item accepts only a version that returns it")
	assert.Equal(t, retired, f.read(t, f.tenant, first.Item.ID))
}

func TestVersionsOfOneItemAreImmutableAndRefuseADateThatIsNoDate(t *testing.T) {
	f := newLibraryStoreFixture(t)
	e := f.add(t, f.tenant, spec{})
	bad := e.Version.Following(newID(), newID(), libraryStamp, false)

	bad.ValidUntil, bad.ReviewBy = text("2031-13-01"), nil
	assert.ErrorContains(t, f.in(f.tenant, func(ctx context.Context) error { return f.store.InsertVersion(ctx, bad) }), "date")
	bad.ValidUntil, bad.ReviewBy = nil, text("tomorrow")
	assert.ErrorContains(t, f.in(f.tenant, func(ctx context.Context) error { return f.store.InsertVersion(ctx, bad) }), "date")

	_, err := admin(t).Exec(context.Background(), `UPDATE library_item_version SET title = 'x' WHERE id = $1`, e.Version.ID)
	assert.Error(t, err, "a stored version is never updated")
}

func TestEveryLibraryWriteNeedsATransaction(t *testing.T) {
	f := newLibraryStoreFixture(t)
	e := f.add(t, f.tenant, spec{})
	ctx := tenant2ctx(f.tenant)

	_, errInsert := f.store.Insert(ctx, e.Item, e.Version)
	errVersion := f.store.InsertVersion(ctx, e.Version.Following(newID(), newID(), libraryStamp, false))
	_, errLock := f.store.Lock(ctx, f.tenant, e.Item.ID)

	assert.ErrorIs(t, errInsert, postgres.ErrNoTx)
	assert.ErrorIs(t, errVersion, postgres.ErrNoTx)
	assert.ErrorIs(t, errLock, postgres.ErrNoTx)
}

func (f libraryStoreFixture) list(t *testing.T, tenant uuid.UUID, q library.ListQuery) []library.Entry {
	t.Helper()
	got, err := f.store.List(tenant2ctx(tenant), tenant, q)
	require.NoError(t, err)
	return got
}

func TestTheItemListIsInItemIdOrderAndPagesByKeyset(t *testing.T) {
	f := newLibraryStoreFixture(t)
	var all []library.Entry
	for range 5 {
		all = append(all, f.add(t, f.tenant, spec{}))
	}
	f.add(t, newID(), spec{})
	want := byID(all...)

	page := f.list(t, f.tenant, library.ListQuery{Limit: 2})
	require.Len(t, page, 3, "one row more than the limit tells that a page follows")
	assert.Equal(t, want[:3], idsOf(page))

	after := f.list(t, f.tenant, library.ListQuery{Limit: 10, After: &want[1]})
	assert.Equal(t, want[2:], idsOf(after))
	assert.Equal(t, "Title", after[0].Version.Title, "an entry carries its current version")
}

func TestTheItemListFiltersByKindDepartmentClientTitleExpiryAndRetirement(t *testing.T) {
	f := newLibraryStoreFixture(t)
	dept1, dept2 := newID(), newID()
	clientX := f.client(t, f.tenant)
	a := f.add(t, f.tenant, spec{kind: library.KindCV, dept: dept1, title: "Alpha CV", valid: text("2030-06-01")})
	b := f.add(t, f.tenant, spec{kind: library.KindCertificate, dept: dept1, title: "alpha 100%_cert", valid: text("2030-09-01")})
	c := f.add(t, f.tenant, spec{kind: library.KindStandingQualification, dept: dept2, client: &clientX, title: "Beta", review: text("2031-01-01")})
	d := f.add(t, f.tenant, spec{dept: dept2, title: "Gamma"})
	d = f.next(t, d, func(v *library.Version) { v.Retired = true })
	query := func(mod func(*library.ListQuery)) []uuid.UUID {
		q := library.ListQuery{Limit: 50}
		mod(&q)
		return idsOf(f.list(t, f.tenant, q))
	}
	sorted := byID

	assert.Equal(t, sorted(a, b, c), query(func(*library.ListQuery) {}), "a retired item is left out unless asked for")
	assert.Equal(t, sorted(a, b, c, d), query(func(q *library.ListQuery) { q.IncludeRetired = true }))
	assert.Equal(t, sorted(b), query(func(q *library.ListQuery) { q.Kind = library.KindCertificate }))
	assert.Equal(t, sorted(a, b), query(func(q *library.ListQuery) { q.DepartmentID = &dept1 }))
	assert.Equal(t, sorted(c, d), query(func(q *library.ListQuery) { q.DepartmentID, q.IncludeRetired = &dept2, true }))
	assert.Equal(t, sorted(c), query(func(q *library.ListQuery) { q.ClientID = &clientX }))
	assert.Equal(t, sorted(a, b), query(func(q *library.ListQuery) { q.TitlePrefix = "ALPHA" }), "a prefix ignores case")
	assert.Equal(t, sorted(b), query(func(q *library.ListQuery) { q.TitlePrefix = "alpha 100%_" }), "the characters of LIKE are literal")
	assert.Empty(t, query(func(q *library.ListQuery) { q.TitlePrefix = "%" }))
	assert.Empty(t, query(func(q *library.ListQuery) { q.TitlePrefix = "_lpha" }))
	assert.Equal(t, sorted(a), query(func(q *library.ListQuery) { q.ExpiringBefore = text("2030-07-01") }))
	assert.Empty(t, query(func(q *library.ListQuery) { q.ExpiringBefore = text("2030-06-01") }), "before a date excludes the date itself")
	assert.Empty(t, query(func(q *library.ListQuery) { q.Kind, q.DepartmentID = library.KindCV, &dept2 }))
	assert.Empty(t, idsOf(f.list(t, newID(), library.ListQuery{Limit: 50})), "another tenant sees none of them")

	renamed := f.next(t, a, func(v *library.Version) { v.Title = "Zeta" })
	assert.Equal(t, sorted(b), query(func(q *library.ListQuery) { q.TitlePrefix = "alpha" }), "the prefix reads the current title")
	assert.Equal(t, sorted(renamed), query(func(q *library.ListQuery) { q.TitlePrefix = "zeta" }))
}

func TestAListThatCannotBeReadOrQueriedFails(t *testing.T) {
	f := newLibraryStoreFixture(t)
	e := f.add(t, f.tenant, spec{})
	gone, cancel := context.WithCancel(tenant2ctx(f.tenant))
	cancel()

	_, errList := f.store.List(gone, f.tenant, library.ListQuery{Limit: 10})
	_, errGet := f.store.Get(gone, f.tenant, e.Item.ID)
	_, errVersion := f.store.Version(gone, f.tenant, e.Version.ID)
	_, errSource := f.store.BySource(gone, f.tenant, newID())
	_, errVersions := f.store.Versions(gone, f.tenant, e.Item.ID, library.VersionQuery{Limit: 1})
	_, errExpiring := f.store.Expiring(gone, f.tenant, library.ExpiryQuery{Today: "2030-05-06", Limit: 1})
	for name, err := range map[string]error{"list": errList, "get": errGet, "version": errVersion, "by source": errSource, "versions": errVersions, "expiring": errExpiring} {
		assert.Error(t, err, name)
		_, coded := errcode.As(err)
		assert.False(t, coded, name+" is no catalogue error")
	}

	ctx := tenant2ctx(f.tenant)
	_, errDate := f.store.List(ctx, f.tenant, library.ListQuery{Limit: 1, ExpiringBefore: text("soon")})
	_, errToday := f.store.Expiring(ctx, f.tenant, library.ExpiryQuery{Today: "soon", Limit: 1})
	_, errCursor := f.store.Expiring(ctx, f.tenant, library.ExpiryQuery{Today: "2030-05-06", Limit: 1, After: &library.ExpiryPosition{ExpiresOn: "soon", ItemID: newID()}})
	assert.ErrorContains(t, errDate, "expiring_before")
	assert.ErrorContains(t, errToday, "today")
	assert.ErrorContains(t, errCursor, "cursor date")
}

func TestEveryLibraryStoreCallReportsADatabaseFailureInsideATransaction(t *testing.T) {
	f := newLibraryStoreFixture(t)
	e := f.add(t, f.tenant, spec{})

	err := f.in(f.tenant, func(ctx context.Context) error {
		poison(t, ctx)
		_, errInsert := f.store.Insert(ctx, e.Item, e.Version)
		errVersion := f.store.InsertVersion(ctx, e.Version.Following(newID(), newID(), libraryStamp, false))
		_, errLock := f.store.Lock(ctx, f.tenant, e.Item.ID)
		_, errGet := f.store.Get(ctx, f.tenant, e.Item.ID)
		for name, err := range map[string]error{"insert": errInsert, "insert version": errVersion, "lock": errLock, "get": errGet} {
			assert.Error(t, err, name)
			_, coded := errcode.As(err)
			assert.False(t, coded, name+" is no catalogue error")
		}
		return assert.AnError
	})

	require.ErrorIs(t, err, assert.AnError)
}

func TestTheVersionListIsNewestFirstAndPagesByNumber(t *testing.T) {
	f := newLibraryStoreFixture(t)
	e := f.add(t, f.tenant, spec{title: "v1"})
	e = f.next(t, e, func(v *library.Version) { v.Title = "v2" })
	e = f.next(t, e, func(v *library.Version) { v.Title = "v3" })
	other := f.add(t, f.tenant, spec{title: "other"})
	titles := func(vs []library.Version) []string {
		out := make([]string, len(vs))
		for i, v := range vs {
			out[i] = v.Title
		}
		return out
	}
	read := func(q library.VersionQuery) []library.Version {
		got, err := f.store.Versions(tenant2ctx(f.tenant), f.tenant, e.Item.ID, q)
		require.NoError(t, err)
		return got
	}

	assert.Equal(t, []string{"v3", "v2", "v1"}, titles(read(library.VersionQuery{Limit: 10})))
	assert.Equal(t, []string{"v3", "v2", "v1"}, titles(read(library.VersionQuery{Limit: 2})), "one row more than the limit")
	two := 2
	assert.Equal(t, []string{"v1"}, titles(read(library.VersionQuery{Limit: 10, After: &two})))
	assert.NotContains(t, titles(read(library.VersionQuery{Limit: 10})), other.Version.Title)
	for _, v := range read(library.VersionQuery{Limit: 10}) {
		assert.Equal(t, e.Item.ID, v.ItemID)
	}
}

func TestTheExpiryListHoldsItemsFromTheFirstDayOfTheirKindsWindowSoonestFirst(t *testing.T) {
	f := newLibraryStoreFixture(t)
	dept1, dept2 := newID(), newID()
	today := "2030-05-06"
	add := func(kind string, dept uuid.UUID, on string) library.Entry {
		return f.add(t, f.tenant, spec{kind: kind, dept: dept, title: kind + on, valid: text(on)})
	}
	expired := add(library.KindCV, dept1, "2030-01-01")
	policyEdge := add(library.KindPolicy, dept1, "2030-07-05")
	add(library.KindPolicy, dept1, "2030-07-06")
	certEdge := add(library.KindCertificate, dept1, "2030-08-04")
	add(library.KindCertificate, dept1, "2030-08-05")
	financialEdge := add(library.KindFinancialStatement, dept2, "2030-08-04")
	todayItem := add(library.KindProjectSheet, dept2, today)
	reviewed := f.add(t, f.tenant, spec{kind: library.KindApprovedAnswer, dept: dept2, title: "answer", review: text("2030-06-01")})
	f.next(t, add(library.KindCV, dept1, "2030-02-02"), func(v *library.Version) { v.Retired = true })
	f.add(t, newID(), spec{kind: library.KindCV, dept: dept1, valid: text("2030-01-01")})
	read := func(q library.ExpiryQuery) []library.Entry {
		q.Today = today
		got, err := f.store.Expiring(tenant2ctx(f.tenant), f.tenant, q)
		require.NoError(t, err)
		return got
	}
	sameDay := []library.Entry{certEdge, financialEdge}
	slices.SortFunc(sameDay, func(a, b library.Entry) int { return bytes.Compare(a.Item.ID[:], b.Item.ID[:]) })
	order := append([]library.Entry{expired, todayItem, reviewed, policyEdge}, sameDay...)

	all := read(library.ExpiryQuery{Limit: 50})
	assert.Equal(t, idsOf(order), idsOf(all), "the window is 60 days for most kinds and 90 for certificates and financial statements")

	onlyDept2 := read(library.ExpiryQuery{Limit: 50, Departments: []uuid.UUID{dept2}})
	assert.Equal(t, []uuid.UUID{todayItem.Item.ID, reviewed.Item.ID, financialEdge.Item.ID}, idsOf(onlyDept2))
	both := read(library.ExpiryQuery{Limit: 50, Departments: []uuid.UUID{dept2, dept1}})
	assert.Equal(t, idsOf(order), idsOf(both))
	assert.Empty(t, read(library.ExpiryQuery{Limit: 50, Departments: []uuid.UUID{newID()}}), "a department list of its own, not every department")

	page := read(library.ExpiryQuery{Limit: 3})
	require.Len(t, page, 4)
	last := page[2]
	next := read(library.ExpiryQuery{Limit: 3, After: &library.ExpiryPosition{ExpiresOn: last.Item.ExpiresOn, ItemID: last.Item.ID}})
	assert.Equal(t, idsOf(order[3:]), idsOf(next), "the cursor names the date and the id of the last row")

	between := read(library.ExpiryQuery{Limit: 50, After: &library.ExpiryPosition{ExpiresOn: "2030-08-04", ItemID: sameDay[0].Item.ID}})
	assert.Equal(t, []uuid.UUID{sameDay[1].Item.ID}, idsOf(between), "two items of one date follow in id order")
}

func TestTheRecordsReadOfVersionsIsInVersionIdOrderRetiredAndEveryVersionIncludedAndPagesByKeyset(t *testing.T) {
	f := newLibraryStoreFixture(t)
	first := f.add(t, f.tenant, spec{title: "first"})
	second := f.next(t, first, func(v *library.Version) { v.Title = "second" })
	retired := f.next(t, second, func(v *library.Version) { v.Retired = true })
	other := f.add(t, f.tenant, spec{kind: library.KindApprovedAnswer, title: "other"})
	f.add(t, newID(), spec{title: "elsewhere"})
	want := sortedIDs(first.Version.ID, second.Version.ID, retired.Version.ID, other.Version.ID)
	read := func(tenant uuid.UUID, after *uuid.UUID, limit int) []library.Entry {
		got, err := f.store.VersionsAfter(tenant2ctx(tenant), tenant, after, limit)
		require.NoError(t, err)
		return got
	}
	versionIDs := func(es []library.Entry) (out []uuid.UUID) {
		for _, e := range es {
			out = append(out, e.Version.ID)
		}
		return out
	}

	assert.Equal(t, want[:3], versionIDs(read(f.tenant, nil, 3)))
	assert.Equal(t, want[2:], versionIDs(read(f.tenant, &want[1], 10)))
	assert.Empty(t, read(f.tenant, &want[3], 10))
	assert.Empty(t, read(newID(), nil, 10), "another tenant reads none")
	for _, e := range read(f.tenant, nil, 10) {
		assert.Equal(t, e.Version.ItemID, e.Item.ID, "each version comes with its own item")
		switch e.Version.ID {
		case retired.Version.ID:
			assert.True(t, e.Version.Retired)
			assert.True(t, e.Item.Retired, "the item as it stands now")
		case other.Version.ID:
			assert.Equal(t, library.KindApprovedAnswer, e.Item.Kind)
		}
	}
}

func TestTheRecordsReadOfVersionsFailsWhenTheDatabaseCannotBeReached(t *testing.T) {
	f := newLibraryStoreFixture(t)
	gone, cancel := context.WithCancel(tenant2ctx(f.tenant))
	cancel()

	_, err := f.store.VersionsAfter(gone, f.tenant, nil, 10)

	require.Error(t, err)
	_, coded := errcode.As(err)
	assert.False(t, coded)
}
