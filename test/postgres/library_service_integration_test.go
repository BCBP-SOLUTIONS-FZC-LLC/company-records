//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/audittrail"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	pgclient "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/client"
	pgidem "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/idempotency"
	pglibrary "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/library"
	pgstate "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/state"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/library"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	libsvc "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/library"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

// libraryDocuments stands for the Tender Service's document check of the library purpose.
type libraryDocuments struct {
	mu    sync.Mutex
	calls [][]uuid.UUID
	err   error
}

func (d *libraryDocuments) Check(_ context.Context, _ uuid.UUID, purpose string, ids []uuid.UUID) error {
	if purpose != port.PurposeLibraryItem {
		return errors.New("a purpose the library does not use")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, ids)
	return d.err
}

func (d *libraryDocuments) asked() [][]uuid.UUID {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([][]uuid.UUID(nil), d.calls...)
}

type libraryFixture struct {
	t       *testing.T
	pool    *pgcommon.Pool
	svc     *libsvc.Service
	docs    *libraryDocuments
	faults  *faults
	metrics *securityEvents
	tenant  uuid.UUID
	dept    uuid.UUID
}

var libraryServiceNow = time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)

func newLibraryFixture(t *testing.T) *libraryFixture {
	t.Helper()
	p := longLockPool(t)
	enq, err := audittrail.NewEnqueuer(auditConfig(t), nopLog{})
	require.NoError(t, err)
	f := &libraryFixture{t: t, pool: p, docs: &libraryDocuments{}, faults: &faults{}, metrics: &securityEvents{}, tenant: newID(), dept: newID()}
	clock := fixedClock{at: libraryServiceNow}
	runner := write.NewRunner(postgres.NewTransactor(p, f.metrics), pgidem.NewStore(p, clock), clock)
	f.svc = libsvc.New(libsvc.Deps{
		Run: runner, Store: pglibrary.NewStore(p), Clients: pgclient.NewStore(p), Epoch: faultyEpoch{pgstate.NewStore(p), f.faults},
		Outbox: faultyOutbox{postgres.NewOutbox(), f.faults}, Audit: faultyAudit{audittrail.New(enq, 0), f.faults}, Crypto: &testCrypto{},
		Documents: f.docs, Departments: &testDepartments{}, Clock: clock,
	})
	return f
}

func (f *libraryFixture) ctx(tenant uuid.UUID) context.Context {
	return postgres.WithTenant(context.Background(), tenant)
}

func (f *libraryFixture) approver() identity.Identity {
	return identity.Identity{TenantID: f.tenant, UserID: newID(), Departments: map[uuid.UUID]identity.Level{f.dept: identity.LevelApprover}}
}

func (f *libraryFixture) reviewer() identity.Identity {
	return identity.Identity{TenantID: f.tenant, UserID: newID(), Departments: map[uuid.UUID]identity.Level{f.dept: identity.LevelReviewer}}
}

func (f *libraryFixture) client(t *testing.T) client.Client {
	t.Helper()
	c := client.Client{ID: newID(), TenantID: f.tenant, Name: "Acme " + newID().String(), Kind: client.KindOwner, RecordVersion: 1, CreatedAt: libraryStamp, UpdatedAt: libraryStamp}
	require.NoError(t, postgres.NewTransactor(f.pool, f.metrics).RunInTenantTx(context.Background(), f.tenant, func(ctx context.Context) error {
		return pgclient.NewStore(f.pool).Insert(ctx, c)
	}))
	return c
}

func (f *libraryFixture) draft(mods ...func(*libsvc.Draft)) libsvc.Draft {
	d := libsvc.Draft{
		Kind: library.KindPolicy, DepartmentID: f.dept,
		Content: library.Content{Title: "Safety policy", Summary: text("the summary"), ValidUntil: text("2030-06-01")},
	}
	for _, m := range mods {
		m(&d)
	}
	return d
}

func (f *libraryFixture) create(t *testing.T, mods ...func(*libsvc.Draft)) libsvc.Result {
	t.Helper()
	res, err := f.svc.Create(f.ctx(f.tenant), f.approver(), *key("key-"+uuid.NewString(), "fp-"+uuid.NewString()), f.draft(mods...))
	require.NoError(t, err)
	return res
}

type libraryTally struct{ items, versions, events, audits, keys int }

func libraryTallyOf(t *testing.T, tenant uuid.UUID) libraryTally {
	t.Helper()
	var n libraryTally
	for sql, into := range map[string]*int{
		`SELECT count(*) FROM library_item WHERE tenant_id = $1`:          &n.items,
		`SELECT count(*) FROM library_item_version WHERE tenant_id = $1`:  &n.versions,
		`SELECT count(*) FROM outbox_events WHERE tenant_id = $1`:         &n.events,
		`SELECT count(*) FROM pending_audit_entries WHERE tenant_id = $1`: &n.audits,
		`SELECT count(*) FROM idempotency_key WHERE tenant_id = $1`:       &n.keys,
	} {
		require.NoError(t, admin(t).QueryRow(context.Background(), sql, tenant).Scan(into))
	}
	return n
}

func storedProtected(t *testing.T, versionID uuid.UUID) *string {
	t.Helper()
	var p *string
	require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT protected FROM library_item_version WHERE id = $1`, versionID).Scan(&p))
	return p
}

func TestALibraryItemLivesItsWholeLifeThroughTheService(t *testing.T) {
	f := newLibraryFixture(t)
	docA, docB := newID(), newID()
	ctx, approver := f.ctx(f.tenant), f.approver()

	created, err := f.svc.Create(ctx, approver, *key("key-life-0001", "fp-life"), f.draft(func(d *libsvc.Draft) {
		d.Content.DocumentIDs = []uuid.UUID{docA}
	}))
	require.NoError(t, err)
	itemID, first := created.Entry.Item.ID, created.Entry.Version

	assert.Equal(t, 1, first.No)
	assert.Equal(t, "2030-06-01", created.Entry.Item.ExpiresOn)
	assert.False(t, created.Expired)
	stored := storedProtected(t, first.ID)
	require.NotNil(t, stored)
	assert.True(t, strings.HasPrefix(*stored, "enc|"+f.tenant.String()+"|library_item_version|"+first.ID.String()+"|"), "bound to its tenant, table and version")
	assert.NotContains(t, *stored, "the summary")
	assert.Equal(t, [][]uuid.UUID{{docA}}, f.docs.asked())

	second, err := f.svc.NewVersion(ctx, approver, *key("key-life-0002", "fp-2"), itemID, 1, library.Content{
		Title: "Safety policy 2", Summary: text("the summary"), ReviewBy: text("2032-01-01"), DocumentIDs: []uuid.UUID{docA, docB},
	})
	require.NoError(t, err)
	assert.Equal(t, 2, second.Entry.Version.No)
	assert.Equal(t, [][]uuid.UUID{{docA}, {docB}}, f.docs.asked(), "a document the item already held is not checked again")

	retired, err := f.svc.Retire(ctx, approver, *key("key-life-0003", "fp-3"), itemID, 2)
	require.NoError(t, err)
	assert.True(t, retired.Entry.Item.Retired)
	assert.Equal(t, 3, retired.Entry.Version.No)
	assert.Equal(t, library.Protected{Summary: text("the summary")}, retired.Protected)
	sealedAgain := storedProtected(t, retired.Entry.Version.ID)
	require.NotNil(t, sealedAgain)
	assert.True(t, strings.Contains(*sealedAgain, retired.Entry.Version.ID.String()), "sealed again under its own version id")

	_, err = f.svc.NewVersion(ctx, approver, *key("key-life-0004", "fp-4"), itemID, 3, library.Content{Title: "T", ReviewBy: text("2032-01-01")})
	assert.Equal(t, "LIBRARY_ITEM_RETIRED", codeNameOf(t, err))
	_, err = f.svc.Retire(ctx, approver, *key("key-life-0005", "fp-5"), itemID, 2)
	assert.Equal(t, "OPTIMISTIC_LOCK_CONFLICT", codeNameOf(t, err), "number 2 is no longer current")

	returned, err := f.svc.Restore(ctx, approver, *key("key-life-0006", "fp-6"), itemID, 3)
	require.NoError(t, err)
	assert.False(t, returned.Entry.Item.Retired)
	assert.Equal(t, 4, returned.Entry.Version.No)

	got, err := f.svc.Get(ctx, f.reviewer(), itemID)
	require.NoError(t, err)
	assert.Equal(t, 4, got.Entry.Item.CurrentVersionNo)
	assert.Equal(t, "2032-01-01", got.Entry.Item.ExpiresOn)
	assert.Equal(t, library.Protected{Summary: text("the summary")}, got.Protected, "every member reads the summary")

	versions, err := f.svc.Versions(ctx, f.reviewer(), itemID, library.VersionQuery{Limit: 10})
	require.NoError(t, err)
	require.Len(t, versions.Items, 4)
	for i, v := range versions.Items {
		assert.Equal(t, 4-i, v.Version.No, "newest first")
		assert.Equal(t, library.Protected{Summary: text("the summary")}, v.Protected)
	}
	assert.Equal(t, []bool{false, true, false, false}, []bool{versions.Items[0].Version.Retired, versions.Items[1].Version.Retired, versions.Items[2].Version.Retired, versions.Items[3].Version.Retired})

	tally := libraryTallyOf(t, f.tenant)
	assert.Equal(t, libraryTally{items: 1, versions: 4, events: 4, audits: 4, keys: 4}, tally, "the refused writes left nothing: their keys were released")
	actions := auditActions(t, f.tenant)
	slices.Sort(actions)
	assert.Equal(t, []string{
		"company_records.library.retired", "company_records.library.returned", "company_records.library.versioned", "company_records.library.versioned",
	}, actions)
}

func TestAnItemIsVisibleToItsOwnTenantOnly(t *testing.T) {
	f := newLibraryFixture(t)
	created := f.create(t)
	stranger := identity.Identity{TenantID: newID(), UserID: newID()}

	_, err := f.svc.Get(f.ctx(stranger.TenantID), stranger, created.Entry.Item.ID)
	assert.Equal(t, "LIBRARY_ITEM_NOT_FOUND", codeNameOf(t, err))
	_, err = f.svc.Versions(f.ctx(stranger.TenantID), stranger, created.Entry.Item.ID, library.VersionQuery{Limit: 5})
	assert.Equal(t, "LIBRARY_ITEM_NOT_FOUND", codeNameOf(t, err))
	page, err := f.svc.List(f.ctx(stranger.TenantID), stranger, library.ListQuery{Limit: 5})
	require.NoError(t, err)
	assert.Empty(t, page.Items)
}

func TestTheExpiryWorkListShowsAnApproverTheItemsOfTheirDepartmentsOnly(t *testing.T) {
	f := newLibraryFixture(t)
	mine := f.create(t)
	otherDept := newID()
	theirs, err := f.svc.Create(f.ctx(f.tenant), identity.Identity{TenantID: f.tenant, UserID: newID(), Roles: []string{identity.RoleTenantAdmin}},
		*key("key-other-dept", "fp-other"), f.draft(func(d *libsvc.Draft) { d.DepartmentID = otherDept; d.Content.ValidUntil = text("2030-05-01") }))
	require.NoError(t, err)
	far := f.create(t, func(d *libsvc.Draft) { d.Content.ValidUntil = text("2031-05-01") })

	approverList, err := f.svc.Expiring(f.ctx(f.tenant), f.approver(), library.ExpiryQuery{Limit: 10})
	require.NoError(t, err)
	adminList, err := f.svc.Expiring(f.ctx(f.tenant), identity.Identity{TenantID: f.tenant, UserID: newID(), Roles: []string{identity.RoleTenantAdmin}}, library.ExpiryQuery{Limit: 10})
	require.NoError(t, err)
	_, errReviewer := f.svc.Expiring(f.ctx(f.tenant), f.reviewer(), library.ExpiryQuery{Limit: 10})

	require.Len(t, approverList.Items, 1)
	assert.Equal(t, mine.Entry.Item.ID, approverList.Items[0].Entry.Item.ID)
	assert.False(t, approverList.Items[0].Expired)
	require.Len(t, adminList.Items, 2, "a Tenant Admin reads every department")
	assert.Equal(t, theirs.Entry.Item.ID, adminList.Items[0].Entry.Item.ID, "soonest first")
	assert.True(t, adminList.Items[0].Expired)
	assert.NotContains(t, []uuid.UUID{adminList.Items[0].Entry.Item.ID, adminList.Items[1].Entry.Item.ID}, far.Entry.Item.ID, "an item far beyond its window is not listed")
	assert.Equal(t, "ROLE_INSUFFICIENT", codeNameOf(t, errReviewer))
}

func TestACreateRepeatedWithItsKeyAnswersTheSameVersionAndWritesOnce(t *testing.T) {
	f := newLibraryFixture(t)
	approver, k := f.approver(), *key("key-repeat-1", "fp-repeat")
	docA := newID()
	d := f.draft(func(d *libsvc.Draft) { d.Content.DocumentIDs = []uuid.UUID{docA} })

	first, err := f.svc.Create(f.ctx(f.tenant), approver, k, d)
	require.NoError(t, err)
	again, err := f.svc.Create(f.ctx(f.tenant), approver, k, d)
	require.NoError(t, err)

	assert.False(t, first.Replayed)
	assert.True(t, again.Replayed)
	assert.Equal(t, first.Entry.Version.ID, again.Entry.Version.ID)
	assert.Equal(t, first.Entry.Item.ID, again.Entry.Item.ID)
	assert.Equal(t, library.Protected{Summary: text("the summary")}, again.Protected)
	assert.Equal(t, libraryTally{items: 1, versions: 1, events: 1, audits: 1, keys: 1}, libraryTallyOf(t, f.tenant))
	assert.Len(t, f.docs.asked(), 1, "the repeat never reached the document check")

	_, err = f.svc.Create(f.ctx(f.tenant), approver, write.Key{Value: k.Value, Fingerprint: "another"}, d)
	assert.Equal(t, "IDEMPOTENCY_KEY_REUSED", codeNameOf(t, err))
}

func TestADocumentStillBeingScannedWritesNothingAndFreesTheKey(t *testing.T) {
	f := newLibraryFixture(t)
	ctx, approver, k := f.ctx(f.tenant), f.approver(), *key("key-scan-0001", "fp-scan")
	d := f.draft(func(d *libsvc.Draft) { d.Content.DocumentIDs = []uuid.UUID{newID()} })
	f.docs.err = errcode.New(errcode.DocumentScanPending, "")

	_, err := f.svc.Create(ctx, approver, k, d)

	assert.Equal(t, "DOCUMENT_SCAN_PENDING", codeNameOf(t, err))
	assert.Equal(t, libraryTally{}, libraryTallyOf(t, f.tenant))
	f.docs.err = nil
	_, err = f.svc.Create(ctx, approver, k, d)
	require.NoError(t, err, "the same key runs once the scan has finished")
}

func TestAWriteThatFailsInsideItsTransactionLeavesNothingAndItsKeyIsFree(t *testing.T) {
	cases := map[string]func(f *faults, err error){
		"the outbox": func(f *faults, err error) { f.outbox = err },
		"the audit":  func(f *faults, err error) { f.audit = err },
		"the epoch":  func(f *faults, err error) { f.epoch = err },
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			f := newLibraryFixture(t)
			approver, k := f.approver(), *key("key-fail-0001", "fp-fail")
			boom := errors.New("boom")
			set(f.faults, boom)

			_, err := f.svc.Create(f.ctx(f.tenant), approver, k, f.draft())

			assert.ErrorIs(t, err, boom)
			assert.Equal(t, libraryTally{}, libraryTallyOf(t, f.tenant), "the item, its version, the event, the audit entry and the key are all gone")

			set(f.faults, nil)
			res, err := f.svc.Create(f.ctx(f.tenant), approver, k, f.draft())
			require.NoError(t, err)
			assert.False(t, res.Replayed)
			assert.Equal(t, libraryTally{items: 1, versions: 1, events: 1, audits: 1, keys: 1}, libraryTallyOf(t, f.tenant))
		})
	}
}

func TestANewVersionOrRetirementThatFailsInsideItsTransactionKeepsTheItemAndItsKeyIsFree(t *testing.T) {
	writes := map[string]func(f *libraryFixture, approver identity.Identity, k write.Key, id uuid.UUID) (libsvc.Result, error){
		"a new version": func(f *libraryFixture, approver identity.Identity, k write.Key, id uuid.UUID) (libsvc.Result, error) {
			return f.svc.NewVersion(f.ctx(f.tenant), approver, k, id, 1, f.draft().Content)
		},
		"a retirement": func(f *libraryFixture, approver identity.Identity, k write.Key, id uuid.UUID) (libsvc.Result, error) {
			return f.svc.Retire(f.ctx(f.tenant), approver, k, id, 1)
		},
	}
	steps := map[string]func(f *faults, err error){
		"the outbox": func(f *faults, err error) { f.outbox = err },
		"the audit":  func(f *faults, err error) { f.audit = err },
		"the epoch":  func(f *faults, err error) { f.epoch = err },
	}
	for operation, do := range writes {
		for step, set := range steps {
			t.Run(operation+" "+step, func(t *testing.T) {
				f := newLibraryFixture(t)
				approver, k := f.approver(), *key("key-fail-0002", "fp-fail")
				made := f.create(t)
				before := libraryTallyOf(t, f.tenant)
				boom := errors.New("boom")
				set(f.faults, boom)

				_, err := do(f, approver, k, made.Entry.Item.ID)

				assert.ErrorIs(t, err, boom)
				assert.Equal(t, before, libraryTallyOf(t, f.tenant), "no version, event, audit entry or key is left")
				set(f.faults, nil)
				now, err := f.svc.Get(f.ctx(f.tenant), approver, made.Entry.Item.ID)
				require.NoError(t, err)
				assert.Equal(t, 1, now.Entry.Item.CurrentVersionNo)
				assert.False(t, now.Entry.Item.Retired)

				res, err := do(f, approver, k, made.Entry.Item.ID)
				require.NoError(t, err)
				assert.False(t, res.Replayed)
				assert.Equal(t, 2, res.Entry.Item.CurrentVersionNo)
			})
		}
	}
}

func TestTwoVersionsWrittenFromOneNumberRaceAndOnlyTheFirstToLockWins(t *testing.T) {
	f := newLibraryFixture(t)
	created := f.create(t)
	itemID := created.Entry.Item.ID
	f.faults.pause = newPausedFirst(t)
	var wg sync.WaitGroup
	var firstErr, secondErr error
	var first libsvc.Result
	content := func(title string) library.Content {
		return library.Content{Title: title, ReviewBy: text("2032-01-01")}
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		first, firstErr = f.svc.NewVersion(f.ctx(f.tenant), f.approver(), *key("key-race-0001", "fp-race-1"), itemID, 1, content("First"))
	}()
	<-f.faults.pause.reached // the first writer holds the item lock and has inserted version 2
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, secondErr = f.svc.NewVersion(f.ctx(f.tenant), f.approver(), *key("key-race-0002", "fp-race-2"), itemID, 1, content("Second"))
	}()
	waitForBlockedBackend(t, "FOR UPDATE")
	f.faults.pause.let()
	wg.Wait()

	require.NoError(t, firstErr)
	assert.Equal(t, 2, first.Entry.Version.No)
	assert.Equal(t, "OPTIMISTIC_LOCK_CONFLICT", codeNameOf(t, secondErr))
	refusal, ok := errcode.As(secondErr)
	require.True(t, ok)
	assert.EqualValues(t, 2, refusal.Extensions["current_version_no"], "the refusal names the number now current")
	got, err := f.svc.Get(f.ctx(f.tenant), f.approver(), itemID)
	require.NoError(t, err)
	assert.Equal(t, "First", got.Entry.Version.Title)
	assert.Equal(t, 2, got.Entry.Item.CurrentVersionNo)
	assert.Equal(t, libraryTally{items: 1, versions: 2, events: 2, audits: 2, keys: 2}, libraryTallyOf(t, f.tenant), "the create's key and the winner's remain; the loser's is released")
}

func TestAnArchiveOfTheClientWaitsForAStandingQualificationThatNamesItAndTheNextOneIsRefused(t *testing.T) {
	f := newLibraryFixture(t)
	held := f.client(t)
	clientID := held.ID
	standing := func(d *libsvc.Draft) { d.Kind, d.ClientID = library.KindStandingQualification, &clientID }
	f.faults.pause = newPausedFirst(t)
	var wg sync.WaitGroup
	var createErr, archiveErr error
	var created libsvc.Result

	wg.Add(1)
	go func() {
		defer wg.Done()
		created, createErr = f.svc.Create(f.ctx(f.tenant), f.approver(), *key("key-hold-0001", "fp-hold"), f.draft(standing))
	}()
	<-f.faults.pause.reached // the item's transaction holds the shared lock on the client
	wg.Add(1)
	go func() {
		defer wg.Done()
		archiveErr = postgres.NewTransactor(f.pool, f.metrics).RunInTenantTx(context.Background(), f.tenant, func(ctx context.Context) error {
			next := held
			next.ArchivedAt, next.RecordVersion, next.UpdatedAt = &libraryStamp, held.RecordVersion+1, libraryStamp
			return pgclient.NewStore(f.pool).Update(ctx, next)
		})
	}()
	waitForBlockedBackend(t, "UPDATE client")
	f.faults.pause.let()
	wg.Wait()

	require.NoError(t, createErr)
	require.NoError(t, archiveErr)
	assert.Equal(t, &clientID, created.Entry.Item.ClientID)
	_, err := f.svc.Create(f.ctx(f.tenant), f.approver(), *key("key-hold-0002", "fp-hold-2"), f.draft(standing))
	assert.Equal(t, "CLIENT_ARCHIVED", codeNameOf(t, err), "a new standing qualification cannot name an archived client")
	_, err = f.svc.Create(f.ctx(f.tenant), f.approver(), *key("key-hold-0003", "fp-hold-3"), f.draft(func(d *libsvc.Draft) {
		d.Kind, d.ClientID = library.KindStandingQualification, new(uuid.UUID)
		*d.ClientID = newID()
	}))
	assert.Equal(t, "CLIENT_REFERENCE_INVALID", codeNameOf(t, err))
	got, err := f.svc.Get(f.ctx(f.tenant), f.approver(), created.Entry.Item.ID)
	require.NoError(t, err)
	assert.Equal(t, &clientID, got.Entry.Item.ClientID, "the item keeps its archived client")
}

func promotion(source uuid.UUID, title string) libsvc.Promotion {
	return libsvc.Promotion{
		Title: title, Text: "We deliver on time.", DepartmentID: newID(), ReviewBy: text("2031-01-01"),
		SourceContentVersionID: source, SourceTenderID: newID(), RequestedBy: newID(),
	}
}

func TestAPromotionCreatesTheItemOnceAndAnotherCallForTheSameSourceFindsIt(t *testing.T) {
	f := newLibraryFixture(t)
	source := newID()
	first, err := f.svc.Promote(f.ctx(f.tenant), f.tenant, *key("key-promo-0001", "fp-promo-1"), promotion(source, "First title"))
	require.NoError(t, err)
	found, err := f.svc.Promote(f.ctx(f.tenant), f.tenant, *key("key-promo-0002", "fp-promo-2"), promotion(source, "Second title"))
	require.NoError(t, err)
	repeat, err := f.svc.Promote(f.ctx(f.tenant), f.tenant, *key("key-promo-0001", "fp-promo-1"), promotion(source, "First title"))
	require.NoError(t, err)
	repeatFound, err := f.svc.Promote(f.ctx(f.tenant), f.tenant, *key("key-promo-0002", "fp-promo-2"), promotion(source, "Second title"))
	require.NoError(t, err)

	assert.True(t, first.Created)
	assert.False(t, first.Replayed)
	assert.Equal(t, 1, first.VersionNo)
	assert.False(t, found.Created)
	assert.Equal(t, first.ItemID, found.ItemID)
	assert.Equal(t, first.VersionID, found.VersionID)
	assert.Equal(t, libsvc.Promoted{ItemID: first.ItemID, VersionID: first.VersionID, VersionNo: 1, Created: true, Replayed: true}, repeat)
	assert.Equal(t, libsvc.Promoted{ItemID: first.ItemID, VersionID: first.VersionID, VersionNo: 1, Created: false, Replayed: true}, repeatFound)
	assert.Equal(t, libraryTally{items: 1, versions: 1, events: 1, audits: 1, keys: 2}, libraryTallyOf(t, f.tenant))
	assert.Equal(t, []string{"company_records.library.promoted"}, auditActions(t, f.tenant))

	got, err := f.svc.Get(f.ctx(f.tenant), identity.Identity{TenantID: f.tenant, UserID: newID()}, first.ItemID)
	require.NoError(t, err)
	assert.Equal(t, "First title", got.Entry.Version.Title, "the first title stands")
	assert.Equal(t, library.KindApprovedAnswer, got.Entry.Item.Kind)
	assert.Equal(t, library.Protected{AnswerText: text("We deliver on time.")}, got.Protected)
	assert.NotNil(t, got.Entry.Item.SourceContentVersionID)
}

func TestTwoPromotionsOfOneSourceRaceAndExactlyOneCreatesTheItem(t *testing.T) {
	f := newLibraryFixture(t)
	source := newID()
	f.faults.pause = newPausedFirst(t)
	var wg sync.WaitGroup
	var firstErr, secondErr error
	var first, second libsvc.Promoted

	wg.Add(1)
	go func() {
		defer wg.Done()
		first, firstErr = f.svc.Promote(f.ctx(f.tenant), f.tenant, *key("key-race-promo-1", "fp-race-1"), promotion(source, "First"))
	}()
	<-f.faults.pause.reached // the first call has inserted the item and holds its source
	wg.Add(1)
	go func() {
		defer wg.Done()
		second, secondErr = f.svc.Promote(f.ctx(f.tenant), f.tenant, *key("key-race-promo-2", "fp-race-2"), promotion(source, "Second"))
	}()
	waitForBlockedBackend(t, "INSERT INTO library_item (")
	f.faults.pause.let()
	wg.Wait()

	require.NoError(t, firstErr)
	require.NoError(t, secondErr)
	assert.True(t, first.Created)
	assert.False(t, second.Created, "the call that lost the race finds the item")
	assert.Equal(t, first.ItemID, second.ItemID)
	assert.Equal(t, first.VersionID, second.VersionID)
	assert.Equal(t, libraryTally{items: 1, versions: 1, events: 1, audits: 1, keys: 2}, libraryTallyOf(t, f.tenant))
}

func TestAPromotionWhoseAuditWriteFailsLeavesNothingAndItsRetryWithTheSameKeyCreatesTheItem(t *testing.T) {
	f := newLibraryFixture(t)
	source, k := newID(), *key("key-promo-audit", "fp-promo-audit")
	boom := errors.New("boom")
	f.faults.audit = boom

	_, err := f.svc.Promote(f.ctx(f.tenant), f.tenant, k, promotion(source, "Title"))

	assert.ErrorIs(t, err, boom)
	assert.Equal(t, libraryTally{}, libraryTallyOf(t, f.tenant), "the item, its version, the event and the key are rolled back")

	f.faults.audit = nil
	res, err := f.svc.Promote(f.ctx(f.tenant), f.tenant, k, promotion(source, "Title"))
	require.NoError(t, err)
	assert.True(t, res.Created)
	assert.False(t, res.Replayed)
	assert.Equal(t, libraryTally{items: 1, versions: 1, events: 1, audits: 1, keys: 1}, libraryTallyOf(t, f.tenant))
}

func TestARestoreWhoseEventOrAuditWriteFailsWritesNoVersion(t *testing.T) {
	cases := map[string]func(f *faults, err error){
		"the outbox": func(f *faults, err error) { f.outbox = err },
		"the audit":  func(f *faults, err error) { f.audit = err },
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			f := newLibraryFixture(t)
			created := f.create(t)
			itemID := created.Entry.Item.ID
			_, err := f.svc.Retire(f.ctx(f.tenant), f.approver(), *key("key-retire-0001", "fp-retire"), itemID, 1)
			require.NoError(t, err)
			before := libraryTallyOf(t, f.tenant)
			boom := errors.New("boom")
			set(f.faults, boom)

			_, err = f.svc.Restore(f.ctx(f.tenant), f.approver(), *key("key-restore-0001", "fp-restore"), itemID, 2)

			assert.ErrorIs(t, err, boom)
			assert.Equal(t, before, libraryTallyOf(t, f.tenant), "no version row, event, audit entry or key is left")
			got, err := f.svc.Get(f.ctx(f.tenant), f.approver(), itemID)
			require.NoError(t, err)
			assert.Equal(t, 2, got.Entry.Item.CurrentVersionNo)
			assert.True(t, got.Entry.Item.Retired)
		})
	}
}

func TestAPromotionWithoutAValidityDateWritesNothing(t *testing.T) {
	f := newLibraryFixture(t)
	p := promotion(newID(), "T")
	p.ReviewBy = nil

	_, err := f.svc.Promote(f.ctx(f.tenant), f.tenant, *key("key-promo-bad1", "fp-bad"), p)

	assert.Equal(t, "LIBRARY_VALIDITY_REQUIRED", codeNameOf(t, err))
	assert.Equal(t, libraryTally{}, libraryTallyOf(t, f.tenant))
}
