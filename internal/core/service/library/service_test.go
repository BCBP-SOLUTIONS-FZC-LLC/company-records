package library

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/eventbus"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/access"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/idempotency"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/library"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port/mocks"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

var (
	tenant    = uuid.MustParse("00000000-0000-7000-8000-0000000000a1")
	actor     = uuid.MustParse("00000000-0000-7000-8000-0000000000a2")
	other     = uuid.MustParse("00000000-0000-7000-8000-0000000000a3")
	itemID    = uuid.MustParse("00000000-0000-7000-8000-0000000000b1")
	versionID = uuid.MustParse("00000000-0000-7000-8000-0000000000b2")
	prevID    = uuid.MustParse("00000000-0000-7000-8000-0000000000b3")
	deptA     = uuid.MustParse("00000000-0000-7000-8000-0000000000d1")
	deptB     = uuid.MustParse("00000000-0000-7000-8000-0000000000d2")
	deptC     = uuid.MustParse("00000000-0000-7000-8000-0000000000d3")
	clientX   = uuid.MustParse("00000000-0000-7000-8000-0000000000c1")
	docA      = uuid.MustParse("00000000-0000-7000-8000-0000000000f1")
	docB      = uuid.MustParse("00000000-0000-7000-8000-0000000000f2")
	sourceVer = uuid.MustParse("00000000-0000-7000-8000-0000000000e1")
	sourceTen = uuid.MustParse("00000000-0000-7000-8000-0000000000e2")

	now   = time.Date(2030, 5, 6, 7, 8, 9, 123456789, time.UTC)
	stamp = now.Truncate(time.Microsecond)
	older = time.Date(2029, 1, 2, 3, 4, 5, 0, time.UTC)

	approverA   = person(deptA, identity.LevelApprover)
	reviewerA   = person(deptA, identity.LevelReviewer)
	approverB   = person(deptB, identity.LevelApprover)
	tenantAdmin = identity.Identity{TenantID: tenant, UserID: actor, Roles: []string{identity.RoleTenantAdmin}}
	key         = write.Key{Value: "key-0001", Fingerprint: "fp-1"}
	errBoom     = errors.New("boom")
)

func person(dept uuid.UUID, level identity.Level) identity.Identity {
	return identity.Identity{TenantID: tenant, UserID: actor, Departments: map[uuid.UUID]identity.Level{dept: level}}
}

type fixedClock struct{}

func (fixedClock) Now() time.Time { return now }

// fakeCrypto seals under the table and row id it is given and opens only under the same (LLD §6.2 item 2).
type fakeCrypto struct {
	f          *fix
	encryptErr error
	decryptErr error
	encrypted  []string
	decrypts   int
	opened     int
}

func (c *fakeCrypto) Encrypt(_ context.Context, _ uuid.UUID, table string, id uuid.UUID, plaintext []byte) (string, error) {
	c.f.outside("encrypt")
	if c.encryptErr != nil {
		return "", c.encryptErr
	}
	c.encrypted = append(c.encrypted, string(plaintext))
	return fmt.Sprintf("ct|%s|%s|%s", table, id, plaintext), nil
}

func (c *fakeCrypto) Decrypt(_ context.Context, _ uuid.UUID, items []port.Protected) ([][]byte, error) {
	c.f.outside("decrypt")
	c.decrypts++
	if c.decryptErr != nil {
		return nil, c.decryptErr
	}
	out := make([][]byte, len(items))
	for i, it := range items {
		prefix := fmt.Sprintf("ct|%s|%s|", it.Table, it.RowID)
		if !strings.HasPrefix(it.Ciphertext, prefix) {
			return nil, errors.New("the context does not match the ciphertext")
		}
		out[i] = []byte(strings.TrimPrefix(it.Ciphertext, prefix))
		c.opened++
	}
	return out, nil
}

func (c *fakeCrypto) Hash(context.Context, uuid.UUID, int, string) (string, error) {
	c.f.t.Error("the library hashes nothing")
	return "", nil
}

func (c *fakeCrypto) LatestKeyVersion(context.Context, uuid.UUID) (int, error) {
	c.f.t.Error("the library asks for no key version")
	return 0, nil
}

// fakeDepartments knows every department unless told otherwise, and counts its calls.
type fakeDepartments struct {
	f       *fix
	unknown bool
	err     error
	asked   []uuid.UUID
}

func (d *fakeDepartments) Resolve(context.Context, uuid.UUID) (access.SystemDepartments, error) {
	d.f.t.Error("the library resolves no system department")
	return access.SystemDepartments{}, nil
}

func (d *fakeDepartments) Has(_ context.Context, tenantID, departmentID uuid.UUID) (bool, error) {
	assert.Zero(d.f.t, d.f.inTx, "the Catalog is read inside a transaction")
	assert.Equal(d.f.t, tenant, tenantID)
	d.asked = append(d.asked, departmentID)
	return !d.unknown, d.err
}

type fix struct {
	t       *testing.T
	depts   *fakeDepartments
	order   []string
	inTx    int
	ids     []uuid.UUID
	tx      *mocks.MockTransactor
	keys    *mocks.MockIdempotencyStore
	store   *mocks.MockLibraryStore
	clients *mocks.MockClientStore
	epoch   *mocks.MockRestoreEpoch
	outbox  *mocks.MockOutbox
	audit   *mocks.MockAuditTrail
	docs    *mocks.MockDocumentChecker
	crypto  *fakeCrypto
	svc     *Service
	events  []port.Event
	entries []port.AuditEntry
}

func newFix(t *testing.T) *fix {
	t.Helper()
	ctrl := gomock.NewController(t)
	f := &fix{
		t: t, tx: mocks.NewMockTransactor(ctrl), keys: mocks.NewMockIdempotencyStore(ctrl), store: mocks.NewMockLibraryStore(ctrl),
		clients: mocks.NewMockClientStore(ctrl), epoch: mocks.NewMockRestoreEpoch(ctrl), outbox: mocks.NewMockOutbox(ctrl),
		audit: mocks.NewMockAuditTrail(ctrl), docs: mocks.NewMockDocumentChecker(ctrl), ids: []uuid.UUID{itemID, versionID},
	}
	f.crypto = &fakeCrypto{f: f}
	f.depts = &fakeDepartments{f: f}
	f.svc = New(Deps{
		Run: write.NewRunner(f.tx, f.keys, fixedClock{}), Store: f.store, Clients: f.clients, Epoch: f.epoch, Outbox: f.outbox,
		Audit: f.audit, Crypto: f.crypto, Documents: f.docs, Departments: f.depts, Clock: fixedClock{},
	})
	f.svc.newID = func() uuid.UUID {
		id := f.ids[0]
		f.ids = f.ids[1:]
		return id
	}
	// Every transaction runs its function in place and is told apart in the order by its begin and end.
	f.tx.EXPECT().RunInTx(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
		f.mark("begin")
		f.inTx++
		defer func() { f.inTx--; f.mark("end") }()
		return fn(ctx)
	}).AnyTimes()
	return f
}

func (f *fix) mark(step string) { f.order = append(f.order, step) }

// outside marks a call that must never run inside a transaction (LLD §6.2 item 5).
func (f *fix) outside(step string) {
	f.t.Helper()
	assert.Zero(f.t, f.inTx, "%s runs inside a transaction", step)
	f.mark(step)
}

func (f *fix) inside(step string) {
	f.t.Helper()
	assert.Positive(f.t, f.inTx, "%s runs outside a transaction", step)
	f.mark(step)
}

// leased makes the key store take the lease and, in the effect transaction, find its row still open and complete it.
func (f *fix) leased(result idempotency.Result) {
	f.keys.EXPECT().Lease(gomock.Any(), tenant, key.Value, key.Fingerprint, gomock.Any()).Return(nil, nil)
	f.keys.EXPECT().Lock(gomock.Any(), tenant, key.Value).Return(&idempotency.Record{Fingerprint: key.Fingerprint}, nil)
	f.keys.EXPECT().Complete(gomock.Any(), tenant, key.Value, result).Return(nil)
}

// leaseOnly is a request that fails before its effect: the lease is taken and then released.
func (f *fix) leaseOnly() {
	f.keys.EXPECT().Lease(gomock.Any(), tenant, key.Value, key.Fingerprint, gomock.Any()).Return(nil, nil)
	f.keys.EXPECT().Release(gomock.Any(), tenant, key.Value).Return(nil)
}

// leasedThenReleased is a request that fails inside its effect.
func (f *fix) leasedThenReleased() {
	f.keys.EXPECT().Lease(gomock.Any(), tenant, key.Value, key.Fingerprint, gomock.Any()).Return(nil, nil)
	f.keys.EXPECT().Lock(gomock.Any(), tenant, key.Value).Return(&idempotency.Record{Fingerprint: key.Fingerprint}, nil)
	f.keys.EXPECT().Release(gomock.Any(), tenant, key.Value).Return(nil)
}

// replayed makes the key store answer a repeat with the stored result.
func (f *fix) replayed(result idempotency.Result) {
	f.keys.EXPECT().Lease(gomock.Any(), tenant, key.Value, key.Fingerprint, gomock.Any()).
		Return(&idempotency.Record{Fingerprint: key.Fingerprint, Result: &result}, nil)
}

// recorded lets the event and the audit entry be written, and keeps them.
func (f *fix) recorded() {
	f.epoch.EXPECT().Current(gomock.Any()).Return(int64(7), nil)
	f.outbox.EXPECT().Enqueue(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, evs ...port.Event) error {
		f.inside("event")
		f.events = append(f.events, evs...)
		return nil
	})
	f.audit.EXPECT().Record(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, e port.AuditEntry) error {
		f.inside("audit")
		f.entries = append(f.entries, e)
		return nil
	})
}

// read lets an item be read outside the transaction.
func (f *fix) read(e library.Entry) {
	f.store.EXPECT().Get(gomock.Any(), tenant, e.Item.ID).DoAndReturn(func(context.Context, uuid.UUID, uuid.UUID) (library.Entry, error) {
		f.outside("read-item")
		return e, nil
	})
}

// locked lets the item be locked in the effect transaction.
func (f *fix) locked(i library.Item) {
	f.store.EXPECT().Lock(gomock.Any(), tenant, i.ID).DoAndReturn(func(context.Context, uuid.UUID, uuid.UUID) (library.Item, error) {
		f.inside("lock-item")
		return i, nil
	})
}

func (f *fix) versionInserted(got *library.Version) {
	f.store.EXPECT().InsertVersion(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, v library.Version) error {
		f.inside("insert-version")
		*got = v
		return nil
	})
}

func (f *fix) itemInserted(item *library.Item, first *library.Version) {
	f.store.EXPECT().Insert(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, i library.Item, v library.Version) (bool, error) {
		f.inside("insert-item")
		*item, *first = i, v
		return true, nil
	})
}

func (f *fix) documentsPass(ids ...uuid.UUID) {
	f.docs.EXPECT().Check(gomock.Any(), tenant, port.PurposeLibraryItem, ids).DoAndReturn(func(context.Context, uuid.UUID, string, []uuid.UUID) error {
		f.outside("check-documents")
		return nil
	})
}

func (f *fix) next(ids ...uuid.UUID) { f.ids = ids }

func text(s string) *string { return &s }

func sealed(vid uuid.UUID, p library.Protected) string {
	raw, _ := json.Marshal(p)
	return fmt.Sprintf("ct|%s|%s|%s", library.Table, vid, raw)
}

var oldHeld = library.Protected{Summary: text("old summary")}

func entry(mods ...func(*library.Entry)) library.Entry {
	e := library.Entry{
		Item: library.Item{
			ID: itemID, TenantID: tenant, Kind: library.KindPolicy, OwningDepartmentID: deptA, CurrentVersionNo: 3,
			ExpiresOn: "2030-12-31", CreatedAt: older, UpdatedAt: older,
		},
		Version: library.Version{
			ID: prevID, TenantID: tenant, ItemID: itemID, No: 3, Title: "Old title", ValidUntil: text("2030-12-31"),
			DocumentIDs: []uuid.UUID{docA}, RecordedBy: other, Ciphertext: sealed(prevID, oldHeld), CreatedAt: older,
		},
	}
	for _, m := range mods {
		m(&e)
	}
	return e
}

func retiredEntry(e *library.Entry) {
	e.Item.Retired = true
	e.Version.Retired = true
}

func codeOf(t *testing.T, err error) string {
	t.Helper()
	e, ok := errcode.As(err)
	require.True(t, ok, "%v is not a catalogue error", err)
	return e.Code.Name()
}

func extension(t *testing.T, err error, name string) any {
	t.Helper()
	e, ok := errcode.As(err)
	require.True(t, ok)
	return e.Extensions[name]
}

// valid checks every event against the schema the service registers for it.
func (f *fix) valid() {
	f.t.Helper()
	defs, err := eventbus.Definitions([]string{library.EventVersioned})
	require.NoError(f.t, err)
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(defs[library.EventVersioned]))
	require.NoError(f.t, err)
	require.NoError(f.t, c.AddResource("event.json", doc))
	schema, err := c.Compile("event.json")
	require.NoError(f.t, err)
	require.NotEmpty(f.t, f.events)
	for _, ev := range f.events {
		raw, err := json.Marshal(ev.Payload)
		require.NoError(f.t, err)
		instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		require.NoError(f.t, err)
		assert.NoError(f.t, schema.Validate(instance), string(raw))
	}
}

func (f *fix) noWrites() {
	f.t.Helper()
	assert.Empty(f.t, f.events)
	assert.Empty(f.t, f.entries)
}

// Reads

func TestListTrimsToItsLimitAndNamesTheNextPageWithoutDecrypting(t *testing.T) {
	f := newFix(t)
	a := entry()
	b := entry(func(e *library.Entry) {
		e.Item.ID = uuid.MustParse("00000000-0000-7000-8000-0000000000b4")
		e.Item.ExpiresOn = "2030-01-01"
	})
	c := entry(func(e *library.Entry) { e.Item.ID = uuid.MustParse("00000000-0000-7000-8000-0000000000b5") })
	q := library.ListQuery{Kind: library.KindPolicy, Limit: 2}
	f.store.EXPECT().List(gomock.Any(), tenant, q).Return([]library.Entry{a, b, c}, nil)

	page, err := f.svc.List(context.Background(), approverA, q)

	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	assert.Equal(t, a, page.Items[0].Entry)
	assert.False(t, page.Items[0].Expired)
	assert.True(t, page.Items[1].Expired, "an item that expired before today is marked")
	assert.Equal(t, library.Protected{}, page.Items[0].Protected)
	require.NotNil(t, page.Next)
	assert.Equal(t, b.Item.ID, *page.Next)
	assert.Zero(t, f.crypto.decrypts, "a list decrypts nothing")
}

func TestListOfALastPageHasNoNext(t *testing.T) {
	cases := map[string][]library.Entry{
		"a short page":                     {entry()},
		"a page that exactly fills itself": {entry(), entry()},
	}
	for name, rows := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFix(t)
			q := library.ListQuery{Limit: 2}
			f.store.EXPECT().List(gomock.Any(), tenant, q).Return(rows, nil)

			page, err := f.svc.List(context.Background(), reviewerA, q)

			require.NoError(t, err)
			assert.Len(t, page.Items, len(rows))
			assert.Nil(t, page.Next)
		})
	}
}

func TestGetOfARetiredItemReturnsItAsRetired(t *testing.T) {
	f := newFix(t)
	e := entry(retiredEntry)
	f.read(e)

	res, err := f.svc.Get(context.Background(), reviewerA, itemID)

	require.NoError(t, err)
	assert.True(t, res.Entry.Item.Retired)
	assert.True(t, res.Entry.Version.Retired)
	assert.Equal(t, prevID, res.Entry.Version.ID)
	assert.Equal(t, oldHeld, res.Protected)
}

func TestReadsPassAStoreError(t *testing.T) {
	cases := map[string]func(f *fix) error{
		"list": func(f *fix) error {
			f.store.EXPECT().List(gomock.Any(), tenant, gomock.Any()).Return(nil, errBoom)
			_, err := f.svc.List(context.Background(), approverA, library.ListQuery{Limit: 1})
			return err
		},
		"get": func(f *fix) error {
			f.store.EXPECT().Get(gomock.Any(), tenant, itemID).Return(library.Entry{}, errBoom)
			_, err := f.svc.Get(context.Background(), approverA, itemID)
			return err
		},
		"versions": func(f *fix) error {
			f.store.EXPECT().Get(gomock.Any(), tenant, itemID).Return(library.Entry{}, errBoom)
			_, err := f.svc.Versions(context.Background(), approverA, itemID, library.VersionQuery{Limit: 1})
			return err
		},
		"versions list": func(f *fix) error {
			f.store.EXPECT().Get(gomock.Any(), tenant, itemID).Return(entry(), nil)
			f.store.EXPECT().Versions(gomock.Any(), tenant, itemID, gomock.Any()).Return(nil, errBoom)
			_, err := f.svc.Versions(context.Background(), approverA, itemID, library.VersionQuery{Limit: 1})
			return err
		},
		"expiring": func(f *fix) error {
			f.store.EXPECT().Expiring(gomock.Any(), tenant, gomock.Any()).Return(nil, errBoom)
			_, err := f.svc.Expiring(context.Background(), approverA, library.ExpiryQuery{Limit: 1})
			return err
		},
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			assert.ErrorIs(t, run(newFix(t)), errBoom)
		})
	}
}

func TestGetOpensTheCurrentVersionAndMarksAnExpiredItem(t *testing.T) {
	cases := []struct {
		name    string
		expires string
		expired bool
	}{
		{"an item that has not expired", "2030-05-06", false},
		{"an item that expired yesterday", "2030-05-05", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFix(t)
			e := entry(func(e *library.Entry) { e.Item.ExpiresOn = c.expires })
			f.store.EXPECT().Get(gomock.Any(), tenant, itemID).Return(e, nil)

			got, err := f.svc.Get(context.Background(), reviewerA, itemID)

			require.NoError(t, err)
			assert.Equal(t, e, got.Entry)
			assert.Equal(t, oldHeld, got.Protected)
			assert.Equal(t, c.expired, got.Expired)
		})
	}
}

func TestGetOfAVersionWithNoProtectedObjectDecryptsNothing(t *testing.T) {
	f := newFix(t)
	e := entry(func(e *library.Entry) { e.Version.Ciphertext = "" })
	f.store.EXPECT().Get(gomock.Any(), tenant, itemID).Return(e, nil)

	got, err := f.svc.Get(context.Background(), reviewerA, itemID)

	require.NoError(t, err)
	assert.Equal(t, library.Protected{}, got.Protected)
	assert.Zero(t, f.crypto.decrypts)
}

func TestGetPassesADecryptionFailure(t *testing.T) {
	f := newFix(t)
	f.crypto.decryptErr = errBoom
	f.store.EXPECT().Get(gomock.Any(), tenant, itemID).Return(entry(), nil)

	_, err := f.svc.Get(context.Background(), reviewerA, itemID)

	assert.ErrorIs(t, err, errBoom)
}

func TestVersionsOpensEveryVersionInOneCallAndNamesTheNextPage(t *testing.T) {
	f := newFix(t)
	v3 := entry().Version
	v2 := library.Version{ID: uuid.MustParse("00000000-0000-7000-8000-0000000000b6"), TenantID: tenant, ItemID: itemID, No: 2, Title: "T2"}
	v2.Ciphertext = sealed(v2.ID, library.Protected{AnswerText: text("two")})
	v1 := library.Version{ID: uuid.MustParse("00000000-0000-7000-8000-0000000000b7"), TenantID: tenant, ItemID: itemID, No: 1, Title: "T1"}
	f.store.EXPECT().Get(gomock.Any(), tenant, itemID).Return(entry(), nil)
	f.store.EXPECT().Versions(gomock.Any(), tenant, itemID, library.VersionQuery{Limit: 2}).Return([]library.Version{v3, v2, v1}, nil)

	page, err := f.svc.Versions(context.Background(), reviewerA, itemID, library.VersionQuery{Limit: 2})

	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	assert.Equal(t, oldHeld, page.Items[0].Protected)
	assert.Equal(t, library.Protected{AnswerText: text("two")}, page.Items[1].Protected)
	require.NotNil(t, page.Next)
	assert.Equal(t, 2, *page.Next)
	assert.Equal(t, 1, f.crypto.decrypts, "one call opens the page")
	assert.Equal(t, 2, f.crypto.opened)
}

func TestVersionsOfAShortPageWithNothingEncryptedMakesNoDecryptCall(t *testing.T) {
	f := newFix(t)
	v := library.Version{ID: prevID, TenantID: tenant, ItemID: itemID, No: 1, Title: "T1"}
	f.store.EXPECT().Get(gomock.Any(), tenant, itemID).Return(entry(), nil)
	f.store.EXPECT().Versions(gomock.Any(), tenant, itemID, gomock.Any()).Return([]library.Version{v}, nil)

	page, err := f.svc.Versions(context.Background(), reviewerA, itemID, library.VersionQuery{Limit: 5})

	require.NoError(t, err)
	assert.Len(t, page.Items, 1)
	assert.Nil(t, page.Next)
	assert.Zero(t, f.crypto.decrypts)
}

func TestVersionsPassADecryptionFailure(t *testing.T) {
	f := newFix(t)
	f.crypto.decryptErr = errBoom
	f.store.EXPECT().Get(gomock.Any(), tenant, itemID).Return(entry(), nil)
	f.store.EXPECT().Versions(gomock.Any(), tenant, itemID, gomock.Any()).Return([]library.Version{entry().Version}, nil)

	_, err := f.svc.Versions(context.Background(), reviewerA, itemID, library.VersionQuery{Limit: 5})

	assert.ErrorIs(t, err, errBoom)
}

func TestExpiringReadsTheDepartmentsTheCallerApprovesIn(t *testing.T) {
	both := identity.Identity{TenantID: tenant, UserID: actor, Departments: map[uuid.UUID]identity.Level{
		deptB: identity.LevelApprover, deptA: identity.LevelApprover, deptC: identity.LevelReviewer,
	}}
	cases := []struct {
		name string
		id   identity.Identity
		want []uuid.UUID
	}{
		{"an approver of two departments", both, []uuid.UUID{deptA, deptB}},
		{"a Tenant Admin reads every department", tenantAdmin, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFix(t)
			after := &library.ExpiryPosition{ExpiresOn: "2030-06-01", ItemID: itemID}
			want := library.ExpiryQuery{Departments: c.want, Today: "2030-05-06", After: after, Limit: 1}
			a := entry()
			b := entry(func(e *library.Entry) { e.Item.ID = prevID; e.Item.ExpiresOn = "2030-07-01" })
			f.store.EXPECT().Expiring(gomock.Any(), tenant, want).Return([]library.Entry{a, b}, nil)

			page, err := f.svc.Expiring(context.Background(), c.id, library.ExpiryQuery{After: after, Limit: 1})

			require.NoError(t, err)
			require.Len(t, page.Items, 1)
			assert.Equal(t, a, page.Items[0].Entry)
			assert.False(t, page.Items[0].Expired)
			assert.Equal(t, &library.ExpiryPosition{ExpiresOn: "2030-12-31", ItemID: itemID}, page.Next)
		})
	}
}

func TestExpiringMarksAnItemThatHasPassed(t *testing.T) {
	f := newFix(t)
	gone := entry(func(e *library.Entry) { e.Item.ExpiresOn = "2030-05-01" })
	f.store.EXPECT().Expiring(gomock.Any(), tenant, gomock.Any()).Return([]library.Entry{gone}, nil)

	page, err := f.svc.Expiring(context.Background(), approverA, library.ExpiryQuery{Limit: 5})

	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.True(t, page.Items[0].Expired)
	assert.Nil(t, page.Next)
}

func TestExpiringRefusesACallerWhoApprovesNowhere(t *testing.T) {
	f := newFix(t)

	_, err := f.svc.Expiring(context.Background(), reviewerA, library.ExpiryQuery{Limit: 5})

	assert.Equal(t, "ROLE_INSUFFICIENT", codeOf(t, err))
}

// Create

func draft(mods ...func(*Draft)) Draft {
	d := Draft{
		Kind: library.KindPolicy, DepartmentID: deptA,
		Content: library.Content{Title: "Safety policy", Summary: text("s"), ValidUntil: text("2031-01-01"), DocumentIDs: []uuid.UUID{docA, docB, docA}},
	}
	for _, m := range mods {
		m(&d)
	}
	return d
}

func TestCreateWritesTheItemItsFirstVersionItsEventAndItsAuditEntryInOneTransaction(t *testing.T) {
	for _, id := range []identity.Identity{approverA, tenantAdmin} {
		f := newFix(t)
		var item library.Item
		var first library.Version
		f.leased(idempotency.Result{Status: 201, ID: versionID})
		f.documentsPass(docA, docB)
		f.itemInserted(&item, &first)
		f.recorded()

		res, err := f.svc.Create(context.Background(), id, key, draft())

		require.NoError(t, err)
		assert.Equal(t, []string{"begin", "end", "check-documents", "encrypt", "begin", "insert-item", "event", "audit", "end"}, f.order)
		assert.Equal(t, itemID, item.ID)
		assert.Equal(t, library.KindPolicy, item.Kind)
		assert.Equal(t, deptA, item.OwningDepartmentID)
		assert.Equal(t, stamp, item.CreatedAt)
		assert.Equal(t, library.Version{
			ID: versionID, TenantID: tenant, ItemID: itemID, No: 1, Title: "Safety policy", ValidUntil: text("2031-01-01"),
			DocumentIDs: []uuid.UUID{docA, docB}, RecordedBy: actor, Ciphertext: sealed(versionID, library.Protected{Summary: text("s")}),
			CreatedAt: stamp,
		}, first)
		assert.False(t, res.Replayed)
		assert.Equal(t, 1, res.Entry.Item.CurrentVersionNo)
		assert.Equal(t, "2031-01-01", res.Entry.Item.ExpiresOn)
		assert.False(t, res.Entry.Item.Retired)
		assert.Equal(t, first, res.Entry.Version)
		assert.Equal(t, library.Protected{Summary: text("s")}, res.Protected)
		assert.False(t, res.Expired)

		require.Len(t, f.events, 1)
		assert.Equal(t, port.Event{
			Type: library.EventVersioned, TenantID: tenant, Subject: itemID.String(), Payload: library.Payload(res.Entry.Item, first, 7),
		}, f.events[0])
		f.valid()
		require.Len(t, f.entries, 1)
		e := f.entries[0]
		assert.Equal(t, library.ActionVersioned, e.Action)
		assert.Equal(t, library.ItemTable, e.TargetKind)
		assert.Equal(t, itemID.String(), e.TargetID)
		assert.Equal(t, []string{itemID.String(), "7", "1"}, e.KeyParts)
		assert.Equal(t, id.UserID, e.ActorID)
		assert.Equal(t, stamp, e.OccurredAt)
		assert.EqualValues(t, 1, e.Metadata["version_no"])
		assert.Equal(t, []string{library.FieldTitle, library.FieldValidUntil, library.FieldDocuments, library.FieldSummary}, e.Metadata["fields"])
	}
}

func TestCreateOfAnItemWithNothingToEncryptOrCheckCallsNeitherService(t *testing.T) {
	f := newFix(t)
	var item library.Item
	var first library.Version
	f.leased(idempotency.Result{Status: 201, ID: versionID})
	f.itemInserted(&item, &first)
	f.recorded()
	d := draft(func(d *Draft) { d.Content = library.Content{Title: "T", ReviewBy: text("2031-01-01")} })

	res, err := f.svc.Create(context.Background(), approverA, key, d)

	require.NoError(t, err)
	assert.Empty(t, first.Ciphertext)
	assert.Equal(t, []string{"begin", "end", "begin", "insert-item", "event", "audit", "end"}, f.order)
	assert.Equal(t, library.Protected{}, res.Protected)
	assert.Equal(t, "2031-01-01", res.Entry.Item.ExpiresOn)
}

func TestCreateOfAnApprovedAnswerSealsItsText(t *testing.T) {
	f := newFix(t)
	var item library.Item
	var first library.Version
	f.leased(idempotency.Result{Status: 201, ID: versionID})
	f.itemInserted(&item, &first)
	f.recorded()
	d := draft(func(d *Draft) {
		d.Kind = library.KindApprovedAnswer
		d.Content = library.Content{Title: "Answer", AnswerText: text("We comply."), ReviewBy: text("2031-01-01")}
	})

	_, err := f.svc.Create(context.Background(), approverA, key, d)

	require.NoError(t, err)
	assert.Equal(t, sealed(versionID, library.Protected{AnswerText: text("We comply.")}), first.Ciphertext)
	assert.Equal(t, library.ActionVersioned, f.entries[0].Action)
	assert.Equal(t, []string{library.FieldTitle, library.FieldReviewBy, library.FieldAnswerText}, f.entries[0].Metadata["fields"])
}

func TestCreateRefusesBeforeAnyCall(t *testing.T) {
	cases := []struct {
		name string
		id   identity.Identity
		d    Draft
		code string
	}{
		{"a caller who approves in another department", approverB, draft(), "ROLE_INSUFFICIENT"},
		{"a reviewer of the department", reviewerA, draft(), "ROLE_INSUFFICIENT"},
		{"a client on another kind", approverA, draft(func(d *Draft) { d.ClientID = &clientX }), "LIBRARY_FIELD_INVALID"},
		{"a standing qualification with no client", approverA, draft(func(d *Draft) { d.Kind = library.KindStandingQualification }), "LIBRARY_FIELD_INVALID"},
		{"answer text on another kind", approverA, draft(func(d *Draft) { d.Content.AnswerText = text("x") }), "LIBRARY_FIELD_INVALID"},
		{"no date", approverA, draft(func(d *Draft) { d.Content.ValidUntil = nil }), "LIBRARY_VALIDITY_REQUIRED"},
		{"both dates", approverA, draft(func(d *Draft) { d.Content.ReviewBy = text("2030-01-01") }), "LIBRARY_VALIDITY_REQUIRED"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFix(t)

			_, err := f.svc.Create(context.Background(), c.id, key, c.d)

			assert.Equal(t, c.code, codeOf(t, err))
			assert.Empty(t, f.order)
		})
	}
}

func TestCreateRefusesAnOwningDepartmentTheCatalogDoesNotKnowAndReleasesItsKey(t *testing.T) {
	f := newFix(t)
	f.depts.unknown = true
	f.leaseOnly()

	_, err := f.svc.Create(context.Background(), approverA, key, draft())

	assert.Equal(t, "DEPARTMENT_REFERENCE_INVALID", codeOf(t, err))
	assert.Equal(t, []uuid.UUID{draft().DepartmentID}, f.depts.asked)
	f.noWrites()
}

func TestCreatePassesACatalogOutageAndReleasesItsKey(t *testing.T) {
	f := newFix(t)
	f.depts.err = errcode.New(errcode.DepartmentsUnavailable, "")
	f.leaseOnly()

	_, err := f.svc.Create(context.Background(), approverA, key, draft())

	assert.Equal(t, "DEPARTMENTS_UNAVAILABLE", codeOf(t, err))
	f.noWrites()
}

func TestCreateAsksTheCatalogOnlyAfterTheCallerAndTheContentPass(t *testing.T) {
	f := newFix(t)

	_, err := f.svc.Create(context.Background(), reviewerA, key, draft())

	assert.Equal(t, "ROLE_INSUFFICIENT", codeOf(t, err))
	assert.Empty(t, f.depts.asked)
}

func standing(d *Draft) {
	d.Kind = library.KindStandingQualification
	d.ClientID = &clientX
}

func activeClient() client.Client { return client.Client{ID: clientX, TenantID: tenant, Name: "Acme"} }

func archivedClient() client.Client {
	c := activeClient()
	c.ArchivedAt = &older
	return c
}

func TestCreateOfAStandingQualificationReadsTheClientBeforeAndLocksItInTheTransaction(t *testing.T) {
	f := newFix(t)
	var item library.Item
	var first library.Version
	f.leased(idempotency.Result{Status: 201, ID: versionID})
	f.clients.EXPECT().Get(gomock.Any(), tenant, clientX).DoAndReturn(func(context.Context, uuid.UUID, uuid.UUID) (client.Client, error) {
		f.outside("read-client")
		return activeClient(), nil
	})
	f.clients.EXPECT().LockShared(gomock.Any(), tenant, clientX).DoAndReturn(func(context.Context, uuid.UUID, uuid.UUID) (client.Client, error) {
		f.inside("lock-client")
		return activeClient(), nil
	})
	f.documentsPass(docA, docB)
	f.itemInserted(&item, &first)
	f.recorded()

	res, err := f.svc.Create(context.Background(), approverA, key, draft(standing))

	require.NoError(t, err)
	assert.Equal(t, []string{
		"begin", "end", "read-client", "check-documents", "encrypt", "begin", "lock-client", "insert-item", "event", "audit", "end",
	}, f.order)
	assert.Equal(t, &clientX, item.ClientID)
	assert.Equal(t, &clientX, res.Entry.Item.ClientID)
	payload, ok := f.events[0].Payload.(library.VersionedPayload)
	require.True(t, ok)
	assert.Equal(t, &clientX, payload.ClientID)
}

func TestCreateOfAStandingQualificationRefusesAClientThatIsUnknownOrArchived(t *testing.T) {
	cases := []struct {
		name string
		read func(f *fix)
		code string
	}{
		{"an unknown client", func(f *fix) {
			f.clients.EXPECT().Get(gomock.Any(), tenant, clientX).Return(client.Client{}, errcode.New(errcode.ClientNotFound, ""))
		}, "CLIENT_REFERENCE_INVALID"},
		{"an archived client", func(f *fix) {
			f.clients.EXPECT().Get(gomock.Any(), tenant, clientX).Return(archivedClient(), nil)
		}, "CLIENT_ARCHIVED"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFix(t)
			f.leaseOnly()
			c.read(f)

			_, err := f.svc.Create(context.Background(), approverA, key, draft(standing))

			assert.Equal(t, c.code, codeOf(t, err))
			f.noWrites()
		})
	}
}

func TestCreateOfAStandingQualificationPassesAClientReadFailure(t *testing.T) {
	f := newFix(t)
	f.leaseOnly()
	f.clients.EXPECT().Get(gomock.Any(), tenant, clientX).Return(client.Client{}, errBoom)

	_, err := f.svc.Create(context.Background(), approverA, key, draft(standing))

	assert.ErrorIs(t, err, errBoom)
}

func TestCreateRefusesAClientArchivedBeforeTheLock(t *testing.T) {
	cases := []struct {
		name string
		lock func(f *fix)
		code string
	}{
		{"a client archived since it was read", func(f *fix) {
			f.clients.EXPECT().LockShared(gomock.Any(), tenant, clientX).Return(archivedClient(), nil)
		}, "CLIENT_ARCHIVED"},
		{"a client deleted since it was read", func(f *fix) {
			f.clients.EXPECT().LockShared(gomock.Any(), tenant, clientX).Return(client.Client{}, errcode.New(errcode.ClientNotFound, ""))
		}, "CLIENT_REFERENCE_INVALID"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFix(t)
			f.leasedThenReleased()
			f.clients.EXPECT().Get(gomock.Any(), tenant, clientX).Return(activeClient(), nil)
			f.documentsPass(docA, docB)
			c.lock(f)

			_, err := f.svc.Create(context.Background(), approverA, key, draft(standing))

			assert.Equal(t, c.code, codeOf(t, err))
			f.noWrites()
		})
	}
}

func TestCreatePassesALockFailureOfTheClient(t *testing.T) {
	f := newFix(t)
	f.leasedThenReleased()
	f.clients.EXPECT().Get(gomock.Any(), tenant, clientX).Return(activeClient(), nil)
	f.documentsPass(docA, docB)
	f.clients.EXPECT().LockShared(gomock.Any(), tenant, clientX).Return(client.Client{}, errBoom)

	_, err := f.svc.Create(context.Background(), approverA, key, draft(standing))

	assert.ErrorIs(t, err, errBoom)
}

func TestCreateFailsBeforeItsTransactionWhenAServiceItCallsFails(t *testing.T) {
	cases := []struct {
		name  string
		setup func(f *fix)
		code  string
	}{
		{"documents the Tender Service refuses", func(f *fix) {
			f.docs.EXPECT().Check(gomock.Any(), tenant, port.PurposeLibraryItem, []uuid.UUID{docA, docB}).
				Return(errcode.New(errcode.DocumentReferenceInvalid, ""))
		}, "DOCUMENT_REFERENCE_INVALID"},
		{"documents still being scanned", func(f *fix) {
			f.docs.EXPECT().Check(gomock.Any(), tenant, port.PurposeLibraryItem, []uuid.UUID{docA, docB}).
				Return(errcode.New(errcode.DocumentScanPending, ""))
		}, "DOCUMENT_SCAN_PENDING"},
		{"a Tender Service that does not answer", func(f *fix) {
			f.docs.EXPECT().Check(gomock.Any(), tenant, port.PurposeLibraryItem, gomock.Any()).
				Return(errcode.New(errcode.DocumentCheckUnavailable, ""))
		}, "DOCUMENT_CHECK_UNAVAILABLE"},
		{"a key service that does not answer", func(f *fix) {
			f.documentsPass(docA, docB)
			f.crypto.encryptErr = errcode.New(errcode.EncryptionUnavailable, "")
		}, "ENCRYPTION_UNAVAILABLE"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFix(t)
			f.leaseOnly()
			c.setup(f)

			_, err := f.svc.Create(context.Background(), approverA, key, draft())

			assert.Equal(t, c.code, codeOf(t, err))
			f.noWrites()
		})
	}
}

func TestCreateReleasesItsKeyWhenTheWriteFails(t *testing.T) {
	f := newFix(t)
	f.leasedThenReleased()
	f.documentsPass(docA, docB)
	f.store.EXPECT().Insert(gomock.Any(), gomock.Any(), gomock.Any()).Return(false, errBoom)

	_, err := f.svc.Create(context.Background(), approverA, key, draft())

	assert.ErrorIs(t, err, errBoom)
	f.noWrites()
}

func TestCreateOfARepeatAnswersTheVersionAsItNowStands(t *testing.T) {
	f := newFix(t)
	e := entry(func(e *library.Entry) {
		e.Item.CurrentVersionNo = 4
		e.Version.ID = versionID
		e.Version.No = 1
		e.Version.Ciphertext = sealed(versionID, library.Protected{Summary: text("s")})
	})
	f.replayed(idempotency.Result{Status: 201, ID: versionID})
	f.store.EXPECT().Version(gomock.Any(), tenant, versionID).Return(e, nil)

	res, err := f.svc.Create(context.Background(), approverA, key, draft())

	require.NoError(t, err)
	assert.True(t, res.Replayed)
	assert.Equal(t, e, res.Entry)
	assert.Equal(t, library.Protected{Summary: text("s")}, res.Protected)
	f.noWrites()
}

func TestCreateOfARepeatAnswersWithTheCatalogDownAndAsksItNothing(t *testing.T) {
	f := newFix(t)
	f.depts.err = errcode.New(errcode.DepartmentsUnavailable, "")
	f.replayed(idempotency.Result{Status: 201, ID: versionID})
	f.store.EXPECT().Version(gomock.Any(), tenant, versionID).Return(entry(func(e *library.Entry) {
		e.Version.ID = versionID
		e.Version.Ciphertext = sealed(versionID, library.Protected{Summary: text("s")})
	}), nil)

	res, err := f.svc.Create(context.Background(), approverA, key, draft())

	require.NoError(t, err)
	assert.True(t, res.Replayed)
	assert.Empty(t, f.depts.asked)
}

func TestWritesOfARepeatPassAReadFailure(t *testing.T) {
	f := newFix(t)
	f.replayed(idempotency.Result{Status: 201, ID: versionID})
	f.store.EXPECT().Version(gomock.Any(), tenant, versionID).Return(library.Entry{}, errBoom)

	_, err := f.svc.Create(context.Background(), approverA, key, draft())

	assert.ErrorIs(t, err, errBoom)
}

func TestWritesOfARepeatPassADecryptionFailure(t *testing.T) {
	f := newFix(t)
	f.crypto.decryptErr = errBoom
	f.replayed(idempotency.Result{Status: 201, ID: versionID})
	f.store.EXPECT().Version(gomock.Any(), tenant, versionID).Return(entry(func(e *library.Entry) {
		e.Version.ID = versionID
		e.Version.Ciphertext = sealed(versionID, oldHeld)
	}), nil)

	_, err := f.svc.Create(context.Background(), approverA, key, draft())

	assert.ErrorIs(t, err, errBoom)
}

// NewVersion

func content(mods ...func(*library.Content)) library.Content {
	c := library.Content{Title: "New title", Summary: text("old summary"), ValidUntil: text("2031-06-30"), DocumentIDs: []uuid.UUID{docA, docB}}
	for _, m := range mods {
		m(&c)
	}
	return c
}

func TestNewVersionChecksOnlyTheDocumentsItNamesNewlyAndWritesTheNextVersion(t *testing.T) {
	cases := []struct {
		name    string
		summary *string
		fields  []string
	}{
		{"a summary that is kept", text("old summary"), []string{library.FieldTitle, library.FieldValidUntil, library.FieldDocuments}},
		{"a summary that changes", text("new summary"), []string{library.FieldTitle, library.FieldValidUntil, library.FieldDocuments, library.FieldSummary}},
		{"a summary that is dropped", nil, []string{library.FieldTitle, library.FieldValidUntil, library.FieldDocuments, library.FieldSummary}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFix(t)
			f.next(versionID)
			e := entry()
			var got library.Version
			f.leased(idempotency.Result{Status: 201, ID: versionID})
			f.read(e)
			f.documentsPass(docB)
			f.locked(e.Item)
			f.versionInserted(&got)
			f.recorded()

			res, err := f.svc.NewVersion(context.Background(), approverA, key, itemID, 3, content(func(c2 *library.Content) { c2.Summary = c.summary }))

			require.NoError(t, err)
			want := library.Protected{Summary: c.summary}
			steps := []string{"begin", "end", "read-item", "check-documents", "decrypt"}
			if !want.Empty() {
				steps = append(steps, "encrypt")
			}
			assert.Equal(t, append(steps, "begin", "lock-item", "insert-version", "event", "audit", "end"), f.order)
			assert.Equal(t, library.Version{
				ID: versionID, TenantID: tenant, ItemID: itemID, No: 4, Title: "New title", ValidUntil: text("2031-06-30"),
				DocumentIDs: []uuid.UUID{docA, docB}, RecordedBy: actor, CreatedAt: stamp, Ciphertext: sealedOrNone(versionID, want),
			}, got)
			assert.Equal(t, 4, res.Entry.Item.CurrentVersionNo)
			assert.Equal(t, "2031-06-30", res.Entry.Item.ExpiresOn)
			assert.False(t, res.Entry.Item.Retired)
			assert.Equal(t, want, res.Protected)
			assert.Equal(t, library.ActionVersioned, f.entries[0].Action)
			assert.Equal(t, []string{itemID.String(), "7", "4"}, f.entries[0].KeyParts)
			assert.Equal(t, c.fields, f.entries[0].Metadata["fields"])
			assert.Equal(t, port.Event{
				Type: library.EventVersioned, TenantID: tenant, Subject: itemID.String(), Payload: library.Payload(res.Entry.Item, got, 7),
			}, f.events[0])
			f.valid()
		})
	}
}

func sealedOrNone(vid uuid.UUID, p library.Protected) string {
	if p.Empty() {
		return ""
	}
	return sealed(vid, p)
}

func TestNewVersionOfAnItemWithNoProtectedObjectDecryptsNothing(t *testing.T) {
	f := newFix(t)
	f.next(versionID)
	e := entry(func(e *library.Entry) { e.Version.Ciphertext = "" })
	var got library.Version
	f.leased(idempotency.Result{Status: 201, ID: versionID})
	f.read(e)
	f.locked(e.Item)
	f.versionInserted(&got)
	f.recorded()

	_, err := f.svc.NewVersion(context.Background(), approverA, key, itemID, 3, content(func(c *library.Content) {
		c.Summary = nil
		c.DocumentIDs = []uuid.UUID{docA}
	}))

	require.NoError(t, err)
	assert.Zero(t, f.crypto.decrypts)
	assert.Empty(t, f.crypto.encrypted)
	assert.Empty(t, got.Ciphertext)
}

func TestNewVersionRefusesBeforeItsTransaction(t *testing.T) {
	cases := []struct {
		name  string
		id    identity.Identity
		e     library.Entry
		c     library.Content
		extra func(f *fix)
		code  string
	}{
		{"a caller who approves in another department", approverB, entry(), content(), nil, "ROLE_INSUFFICIENT"},
		{"a stale version number", approverA, entry(func(e *library.Entry) { e.Item.CurrentVersionNo = 5 }), content(), nil, "OPTIMISTIC_LOCK_CONFLICT"},
		{"a retired item", approverA, entry(retiredEntry), content(), nil, "LIBRARY_ITEM_RETIRED"},
		{"no date", approverA, entry(), content(func(c *library.Content) { c.ValidUntil = nil }), nil, "LIBRARY_VALIDITY_REQUIRED"},
		{"answer text on a policy", approverA, entry(), content(func(c *library.Content) { c.AnswerText = text("x") }), nil, "LIBRARY_FIELD_INVALID"},
		{"documents the Tender Service refuses", approverA, entry(), content(), func(f *fix) {
			f.docs.EXPECT().Check(gomock.Any(), tenant, port.PurposeLibraryItem, []uuid.UUID{docB}).Return(errcode.New(errcode.DocumentReferenceInvalid, ""))
		}, "DOCUMENT_REFERENCE_INVALID"},
		{"a document still being scanned", approverA, entry(), content(), func(f *fix) {
			f.docs.EXPECT().Check(gomock.Any(), tenant, port.PurposeLibraryItem, []uuid.UUID{docB}).Return(errcode.New(errcode.DocumentScanPending, ""))
		}, "DOCUMENT_SCAN_PENDING"},
		{"a key service that cannot open the old version", approverA, entry(), content(), func(f *fix) {
			f.documentsPass(docB)
			f.crypto.decryptErr = errcode.New(errcode.EncryptionUnavailable, "")
		}, "ENCRYPTION_UNAVAILABLE"},
		{"a key service that cannot seal the new version", approverA, entry(), content(), func(f *fix) {
			f.documentsPass(docB)
			f.crypto.encryptErr = errcode.New(errcode.EncryptionUnavailable, "")
		}, "ENCRYPTION_UNAVAILABLE"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFix(t)
			f.next(versionID)
			f.leaseOnly()
			f.store.EXPECT().Get(gomock.Any(), tenant, itemID).Return(c.e, nil)
			if c.extra != nil {
				c.extra(f)
			}

			_, err := f.svc.NewVersion(context.Background(), c.id, key, itemID, 3, c.c)

			assert.Equal(t, c.code, codeOf(t, err))
			f.noWrites()
		})
	}
}

func TestNewVersionOfAStaleNumberNamesTheCurrentOne(t *testing.T) {
	f := newFix(t)
	f.leaseOnly()
	f.store.EXPECT().Get(gomock.Any(), tenant, itemID).Return(entry(func(e *library.Entry) { e.Item.CurrentVersionNo = 5 }), nil)

	_, err := f.svc.NewVersion(context.Background(), approverA, key, itemID, 3, content())

	assert.Equal(t, 5, extension(t, err, "current_version_no"))
}

func TestNewVersionOfAMissingItemAnswersNotFound(t *testing.T) {
	f := newFix(t)
	f.leaseOnly()
	f.store.EXPECT().Get(gomock.Any(), tenant, itemID).Return(library.Entry{}, errcode.New(errcode.LibraryItemNotFound, ""))

	_, err := f.svc.NewVersion(context.Background(), approverA, key, itemID, 3, content())

	assert.Equal(t, "LIBRARY_ITEM_NOT_FOUND", codeOf(t, err))
}

func TestNewVersionRechecksTheItemUnderItsLock(t *testing.T) {
	cases := []struct {
		name   string
		locked func(i library.Item) library.Item
		code   string
	}{
		{"an item another request moved on", func(i library.Item) library.Item { i.CurrentVersionNo = 4; return i }, "OPTIMISTIC_LOCK_CONFLICT"},
		{"an item another request retired", func(i library.Item) library.Item { i.CurrentVersionNo = 3; i.Retired = true; return i }, "LIBRARY_ITEM_RETIRED"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFix(t)
			f.next(versionID)
			e := entry()
			f.leasedThenReleased()
			f.read(e)
			f.documentsPass(docB)
			f.locked(c.locked(e.Item))

			_, err := f.svc.NewVersion(context.Background(), approverA, key, itemID, 3, content())

			assert.Equal(t, c.code, codeOf(t, err))
			f.noWrites()
		})
	}
}

func TestNewVersionNamingOnlyDocumentsAlreadyHeldAsksNoDocumentCheck(t *testing.T) {
	f := newFix(t)
	f.next(versionID)
	e := entry()
	var got library.Version
	f.leased(idempotency.Result{Status: 201, ID: versionID})
	f.read(e)
	f.locked(e.Item)
	f.versionInserted(&got)
	f.recorded()

	_, err := f.svc.NewVersion(context.Background(), approverA, key, itemID, 3, content(func(c *library.Content) { c.DocumentIDs = []uuid.UUID{docA, docA} }))

	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{docA}, got.DocumentIDs)
	assert.NotContains(t, f.order, "check-documents")
}

func TestNewVersionPassesAnInsertFailure(t *testing.T) {
	f := newFix(t)
	f.next(versionID)
	e := entry()
	f.leasedThenReleased()
	f.read(e)
	f.documentsPass(docB)
	f.locked(e.Item)
	f.store.EXPECT().InsertVersion(gomock.Any(), gomock.Any()).Return(errBoom)

	_, err := f.svc.NewVersion(context.Background(), approverA, key, itemID, 3, content())

	assert.ErrorIs(t, err, errBoom)
}

func TestNewVersionOfARepeatAnswersTheVersionAsItNowStands(t *testing.T) {
	f := newFix(t)
	e := entry(func(e *library.Entry) { e.Version.ID = versionID; e.Version.Ciphertext = "" })
	f.replayed(idempotency.Result{Status: 201, ID: versionID})
	f.store.EXPECT().Version(gomock.Any(), tenant, versionID).Return(e, nil)

	res, err := f.svc.NewVersion(context.Background(), approverA, key, itemID, 3, content())

	require.NoError(t, err)
	assert.True(t, res.Replayed)
	assert.Equal(t, e, res.Entry)
}

// Retire and Restore

func TestRetireCopiesTheCurrentVersionForwardWithTheFlagSet(t *testing.T) {
	f := newFix(t)
	f.next(versionID)
	e := entry()
	var got library.Version
	f.leased(idempotency.Result{Status: 201, ID: versionID})
	f.read(e)
	f.locked(e.Item)
	f.versionInserted(&got)
	f.recorded()

	res, err := f.svc.Retire(context.Background(), approverA, key, itemID, 3)

	require.NoError(t, err)
	assert.Equal(t, []string{"begin", "end", "read-item", "decrypt", "encrypt", "begin", "lock-item", "insert-version", "event", "audit", "end"}, f.order)
	assert.Equal(t, library.Version{
		ID: versionID, TenantID: tenant, ItemID: itemID, No: 4, Title: "Old title", ValidUntil: text("2030-12-31"),
		DocumentIDs: []uuid.UUID{docA}, Retired: true, RecordedBy: actor, CreatedAt: stamp, Ciphertext: sealed(versionID, oldHeld),
	}, got)
	assert.Equal(t, []string{`{"summary":"old summary","answer_text":null}`}, f.crypto.encrypted, "the text is sealed again under the new version")
	assert.True(t, res.Entry.Item.Retired)
	assert.Equal(t, 4, res.Entry.Item.CurrentVersionNo)
	assert.Equal(t, oldHeld, res.Protected)
	assert.Equal(t, library.ActionRetired, f.entries[0].Action)
	assert.Equal(t, []string{library.FieldRetired}, f.entries[0].Metadata["fields"])
	assert.Equal(t, []string{itemID.String(), "7", "4"}, f.entries[0].KeyParts)
	payload, ok := f.events[0].Payload.(library.VersionedPayload)
	require.True(t, ok)
	assert.True(t, payload.Retired)
	f.valid()
}

func TestRestoreReturnsARetiredItem(t *testing.T) {
	f := newFix(t)
	f.next(versionID)
	e := entry(retiredEntry, func(e *library.Entry) { e.Version.ReviewBy = text("2030-06-30") })
	var got library.Version
	f.leased(idempotency.Result{Status: 201, ID: versionID})
	f.read(e)
	f.locked(e.Item)
	f.versionInserted(&got)
	f.recorded()

	res, err := f.svc.Restore(context.Background(), tenantAdmin, key, itemID, 3)

	require.NoError(t, err)
	assert.Equal(t, library.Version{
		ID: versionID, TenantID: tenant, ItemID: itemID, No: 4, Title: "Old title", ValidUntil: text("2030-12-31"),
		ReviewBy: text("2030-06-30"), DocumentIDs: []uuid.UUID{docA}, RecordedBy: actor, CreatedAt: stamp, Ciphertext: sealed(versionID, oldHeld),
	}, got)
	assert.Equal(t, oldHeld, res.Protected)
	assert.False(t, res.Entry.Item.Retired)
	assert.Equal(t, library.ActionReturned, f.entries[0].Action)
	assert.Equal(t, []string{library.FieldRetired}, f.entries[0].Metadata["fields"])
	assert.Equal(t, []string{itemID.String(), "7", "4"}, f.entries[0].KeyParts)
	require.Len(t, f.events, 1)
	assert.Equal(t, port.Event{
		Type: library.EventVersioned, TenantID: tenant, Subject: itemID.String(), Payload: library.Payload(res.Entry.Item, got, 7),
	}, f.events[0])
	payload, ok := f.events[0].Payload.(library.VersionedPayload)
	require.True(t, ok)
	assert.Equal(t, versionID, payload.VersionID)
	assert.Equal(t, int64(7), payload.RestoreEpoch)
	assert.False(t, payload.Retired)
	f.valid()
}

func TestRetireOfAVersionWithNoProtectedObjectCallsNoKeyService(t *testing.T) {
	f := newFix(t)
	f.next(versionID)
	e := entry(func(e *library.Entry) { e.Version.Ciphertext = "" })
	var got library.Version
	f.leased(idempotency.Result{Status: 201, ID: versionID})
	f.read(e)
	f.locked(e.Item)
	f.versionInserted(&got)
	f.recorded()

	_, err := f.svc.Retire(context.Background(), approverA, key, itemID, 3)

	require.NoError(t, err)
	assert.Zero(t, f.crypto.decrypts)
	assert.Empty(t, f.crypto.encrypted)
	assert.Empty(t, got.Ciphertext)
}

func TestRetireAndRestoreRefuseBeforeTheirTransaction(t *testing.T) {
	cases := []struct {
		name string
		run  func(f *fix) error
		e    library.Entry
		code string
	}{
		{"a retire of a retired item", func(f *fix) error {
			_, err := f.svc.Retire(context.Background(), approverA, key, itemID, 3)
			return err
		}, entry(retiredEntry), "LIBRARY_ITEM_RETIRED"},
		{"a restore of an item that is not retired", func(f *fix) error {
			_, err := f.svc.Restore(context.Background(), approverA, key, itemID, 3)
			return err
		}, entry(), "LIBRARY_ITEM_NOT_RETIRED"},
		{"a retire at a stale version", func(f *fix) error {
			_, err := f.svc.Retire(context.Background(), approverA, key, itemID, 2)
			return err
		}, entry(), "OPTIMISTIC_LOCK_CONFLICT"},
		{"a restore at a stale version", func(f *fix) error {
			_, err := f.svc.Restore(context.Background(), approverA, key, itemID, 2)
			return err
		}, entry(retiredEntry), "OPTIMISTIC_LOCK_CONFLICT"},
		{"a retire by a caller of another department", func(f *fix) error {
			_, err := f.svc.Retire(context.Background(), approverB, key, itemID, 3)
			return err
		}, entry(), "ROLE_INSUFFICIENT"},
		{"a restore by a reviewer", func(f *fix) error {
			_, err := f.svc.Restore(context.Background(), reviewerA, key, itemID, 3)
			return err
		}, entry(retiredEntry), "ROLE_INSUFFICIENT"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFix(t)
			f.next(versionID)
			f.leaseOnly()
			f.store.EXPECT().Get(gomock.Any(), tenant, itemID).Return(c.e, nil)

			err := c.run(f)

			assert.Equal(t, c.code, codeOf(t, err))
			f.noWrites()
			assert.Zero(t, f.crypto.decrypts)
		})
	}
}

func TestRetireAndRestorePassAKeyServiceFailureAndAMissingItem(t *testing.T) {
	cases := []struct {
		name  string
		setup func(f *fix)
		code  string
	}{
		{"a missing item", func(f *fix) {
			f.store.EXPECT().Get(gomock.Any(), tenant, itemID).Return(library.Entry{}, errcode.New(errcode.LibraryItemNotFound, ""))
		}, "LIBRARY_ITEM_NOT_FOUND"},
		{"a key service that cannot open the version", func(f *fix) {
			f.store.EXPECT().Get(gomock.Any(), tenant, itemID).Return(entry(), nil)
			f.crypto.decryptErr = errcode.New(errcode.EncryptionUnavailable, "")
		}, "ENCRYPTION_UNAVAILABLE"},
		{"a key service that cannot seal the version", func(f *fix) {
			f.store.EXPECT().Get(gomock.Any(), tenant, itemID).Return(entry(), nil)
			f.crypto.encryptErr = errcode.New(errcode.EncryptionUnavailable, "")
		}, "ENCRYPTION_UNAVAILABLE"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFix(t)
			f.next(versionID)
			f.leaseOnly()
			c.setup(f)

			_, err := f.svc.Retire(context.Background(), approverA, key, itemID, 3)

			assert.Equal(t, c.code, codeOf(t, err))
			f.noWrites()
		})
	}
}

func TestRetireAndRestoreRecheckTheItemUnderItsLock(t *testing.T) {
	cases := []struct {
		name   string
		run    func(f *fix) error
		e      library.Entry
		locked library.Item
		code   string
	}{
		{"a retire of an item another request retired", func(f *fix) error {
			_, err := f.svc.Retire(context.Background(), approverA, key, itemID, 3)
			return err
		}, entry(), func() library.Item { i := entry().Item; i.Retired = true; return i }(), "LIBRARY_ITEM_RETIRED"},
		{"a restore of an item another request returned", func(f *fix) error {
			_, err := f.svc.Restore(context.Background(), approverA, key, itemID, 3)
			return err
		}, entry(retiredEntry), entry().Item, "LIBRARY_ITEM_NOT_RETIRED"},
		{"a retire of an item another request moved on", func(f *fix) error {
			_, err := f.svc.Retire(context.Background(), approverA, key, itemID, 3)
			return err
		}, entry(), func() library.Item { i := entry().Item; i.CurrentVersionNo = 4; return i }(), "OPTIMISTIC_LOCK_CONFLICT"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFix(t)
			f.next(versionID)
			f.leasedThenReleased()
			f.read(c.e)
			f.locked(c.locked)

			err := c.run(f)

			assert.Equal(t, c.code, codeOf(t, err))
			f.noWrites()
		})
	}
}

func TestRetirePassesAnInsertFailure(t *testing.T) {
	f := newFix(t)
	f.next(versionID)
	e := entry()
	f.leasedThenReleased()
	f.read(e)
	f.locked(e.Item)
	f.store.EXPECT().InsertVersion(gomock.Any(), gomock.Any()).Return(errBoom)

	_, err := f.svc.Retire(context.Background(), approverA, key, itemID, 3)

	assert.ErrorIs(t, err, errBoom)
}

func TestRetireOfARepeatAnswersTheVersionAsItNowStands(t *testing.T) {
	f := newFix(t)
	e := entry(retiredEntry, func(e *library.Entry) { e.Version.ID = versionID; e.Version.Ciphertext = "" })
	f.replayed(idempotency.Result{Status: 201, ID: versionID})
	f.store.EXPECT().Version(gomock.Any(), tenant, versionID).Return(e, nil)

	res, err := f.svc.Retire(context.Background(), approverA, key, itemID, 3)

	require.NoError(t, err)
	assert.True(t, res.Replayed)
	assert.True(t, res.Entry.Item.Retired)
}

// Promote

func TestATenantAdminWithNoRoleInTheOwningDepartmentWritesANewVersionAndRetires(t *testing.T) {
	t.Run("a new version", func(t *testing.T) {
		f := newFix(t)
		f.next(versionID)
		e := entry()
		var got library.Version
		f.leased(idempotency.Result{Status: 201, ID: versionID})
		f.read(e)
		f.documentsPass(docB)
		f.locked(e.Item)
		f.versionInserted(&got)
		f.recorded()

		res, err := f.svc.NewVersion(context.Background(), tenantAdmin, key, itemID, 3, content())

		require.NoError(t, err)
		assert.Equal(t, 4, res.Entry.Version.No)
		assert.Equal(t, 4, got.No)
	})
	t.Run("a retire", func(t *testing.T) {
		f := newFix(t)
		f.next(versionID)
		e := entry()
		var got library.Version
		f.leased(idempotency.Result{Status: 201, ID: versionID})
		f.read(e)
		f.locked(e.Item)
		f.versionInserted(&got)
		f.recorded()

		res, err := f.svc.Retire(context.Background(), tenantAdmin, key, itemID, 3)

		require.NoError(t, err)
		assert.True(t, res.Entry.Item.Retired)
		assert.True(t, got.Retired)
	})
}

func TestAStaleNumberOnARetiredOrOpenItemIsAConflictThatNamesTheCurrentNumber(t *testing.T) {
	current := func(e *library.Entry) { e.Item.CurrentVersionNo = 5 }
	cases := []struct {
		name string
		run  func(f *fix) error
		e    library.Entry
	}{
		{"a new version of a retired item", func(f *fix) error {
			_, err := f.svc.NewVersion(context.Background(), approverA, key, itemID, 3, content())
			return err
		}, entry(retiredEntry, current)},
		{"a retire of a retired item", func(f *fix) error {
			_, err := f.svc.Retire(context.Background(), approverA, key, itemID, 3)
			return err
		}, entry(retiredEntry, current)},
		{"a restore of an item that is not retired", func(f *fix) error {
			_, err := f.svc.Restore(context.Background(), approverA, key, itemID, 3)
			return err
		}, entry(current)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFix(t)
			f.next(versionID)
			f.leaseOnly()
			f.store.EXPECT().Get(gomock.Any(), tenant, itemID).Return(c.e, nil)

			err := c.run(f)

			assert.Equal(t, "OPTIMISTIC_LOCK_CONFLICT", codeOf(t, err))
			assert.Equal(t, 5, extension(t, err, "current_version_no"))
			f.noWrites()
		})
	}
}

func TestAnItemReadOrLockFailureOfANewVersionRetireOrRestoreIsPassedAsIs(t *testing.T) {
	runs := map[string]func(f *fix) error{
		"a new version": func(f *fix) error {
			_, err := f.svc.NewVersion(context.Background(), approverA, key, itemID, 3, content(func(c *library.Content) { c.DocumentIDs = []uuid.UUID{docA} }))
			return err
		},
		"a retire": func(f *fix) error {
			_, err := f.svc.Retire(context.Background(), approverA, key, itemID, 3)
			return err
		},
		"a restore": func(f *fix) error {
			_, err := f.svc.Restore(context.Background(), approverA, key, itemID, 3)
			return err
		},
	}
	for name, run := range runs {
		e := entry()
		if name == "a restore" {
			e = entry(retiredEntry)
		}
		t.Run(name+" whose item read fails", func(t *testing.T) {
			f := newFix(t)
			f.next(versionID)
			f.leaseOnly()
			f.store.EXPECT().Get(gomock.Any(), tenant, itemID).Return(library.Entry{}, errBoom)

			err := run(f)

			assert.ErrorIs(t, err, errBoom)
			_, coded := errcode.As(err)
			assert.False(t, coded, "a database failure carries no catalogue code, so the route answers INTERNAL_ERROR")
			f.noWrites()
		})
		t.Run(name+" whose lock read fails", func(t *testing.T) {
			f := newFix(t)
			f.next(versionID)
			f.leasedThenReleased()
			f.read(e)
			f.store.EXPECT().Lock(gomock.Any(), tenant, itemID).Return(library.Item{}, errBoom)

			err := run(f)

			assert.ErrorIs(t, err, errBoom)
			f.noWrites()
		})
	}
}

func TestRestoreOfARetiredStandingQualificationWhoseClientWasArchivedSucceedsWithoutReadingTheClient(t *testing.T) {
	f := newFix(t)
	f.next(versionID)
	e := entry(retiredEntry, func(e *library.Entry) {
		e.Item.Kind, e.Item.ClientID = library.KindStandingQualification, &clientX
	})
	var got library.Version
	f.leased(idempotency.Result{Status: 201, ID: versionID})
	f.read(e)
	f.locked(e.Item)
	f.versionInserted(&got)
	f.recorded()

	res, err := f.svc.Restore(context.Background(), approverA, key, itemID, 3)

	require.NoError(t, err)
	assert.False(t, res.Entry.Item.Retired)
	assert.Equal(t, 4, got.No)
	assert.Equal(t, &clientX, res.Entry.Item.ClientID)
}

func promotion(mods ...func(*Promotion)) Promotion {
	p := Promotion{
		Title: "Our approach", Text: "We deliver on time.", DepartmentID: deptA, ReviewBy: text("2031-01-01"),
		SourceContentVersionID: sourceVer, SourceTenderID: sourceTen, RequestedBy: other,
	}
	for _, m := range mods {
		m(&p)
	}
	return p
}

func (f *fix) localKey(result idempotency.Result) {
	f.keys.EXPECT().Find(gomock.Any(), tenant, key.Value).Return(nil, nil)
	f.keys.EXPECT().InsertCompleted(gomock.Any(), tenant, key.Value, key.Fingerprint, result).Return(nil, nil)
}

func TestPromoteCreatesAnApprovedAnswerFromItsSourceAndRecordsTheApprover(t *testing.T) {
	f := newFix(t)
	var item library.Item
	var first library.Version
	f.localKey(idempotency.Result{Status: 201, ID: versionID})
	f.itemInserted(&item, &first)
	f.recorded()

	got, err := f.svc.Promote(context.Background(), tenant, key, promotion())

	require.NoError(t, err)
	assert.Equal(t, Promoted{ItemID: itemID, VersionID: versionID, VersionNo: 1, Created: true}, got)
	assert.Equal(t, []string{"encrypt", "begin", "insert-item", "event", "audit", "end"}, f.order)
	assert.Equal(t, library.KindApprovedAnswer, item.Kind)
	assert.Equal(t, deptA, item.OwningDepartmentID)
	assert.Nil(t, item.ClientID)
	assert.Equal(t, &sourceVer, item.SourceContentVersionID)
	assert.Equal(t, &sourceTen, item.SourceTenderID)
	assert.Equal(t, library.Version{
		ID: versionID, TenantID: tenant, ItemID: itemID, No: 1, Title: "Our approach", ReviewBy: text("2031-01-01"),
		DocumentIDs: []uuid.UUID{}, RecordedBy: other, CreatedAt: stamp,
		Ciphertext: sealed(versionID, library.Protected{AnswerText: text("We deliver on time.")}),
	}, first)
	assert.Equal(t, library.ActionPromoted, f.entries[0].Action)
	assert.Equal(t, other, f.entries[0].ActorID)
	assert.Equal(t, []string{itemID.String(), "7", "1"}, f.entries[0].KeyParts)
	assert.Equal(t, []string{library.FieldTitle, library.FieldReviewBy, library.FieldAnswerText}, f.entries[0].Metadata["fields"])
	f.valid()
}

func TestPromoteOfASourceThatHasAnItemAnswersTheFirstVersionAndWritesNothing(t *testing.T) {
	f := newFix(t)
	existing := entry(func(e *library.Entry) {
		e.Item.Kind = library.KindApprovedAnswer
		e.Version.No = 1
		e.Version.ID = prevID
	})
	f.localKey(idempotency.Result{Status: 200, ID: prevID})
	f.store.EXPECT().Insert(gomock.Any(), gomock.Any(), gomock.Any()).Return(false, nil)
	f.store.EXPECT().BySource(gomock.Any(), tenant, sourceVer).Return(existing, nil)

	got, err := f.svc.Promote(context.Background(), tenant, key, promotion())

	require.NoError(t, err)
	assert.Equal(t, Promoted{ItemID: itemID, VersionID: prevID, VersionNo: 1, Created: false}, got)
	f.noWrites()
}

func TestPromoteOfARepeatAnswersTheStoredStatusAndItem(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		created bool
	}{
		{"a repeat of a creation", 201, true},
		{"a repeat of a find", 200, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFix(t)
			f.keys.EXPECT().Find(gomock.Any(), tenant, key.Value).
				Return(&idempotency.Record{Fingerprint: key.Fingerprint, Result: &idempotency.Result{Status: c.status, ID: prevID}}, nil)
			f.store.EXPECT().Version(gomock.Any(), tenant, prevID).Return(entry(), nil)

			got, err := f.svc.Promote(context.Background(), tenant, key, promotion())

			require.NoError(t, err)
			assert.Equal(t, Promoted{ItemID: itemID, VersionID: prevID, VersionNo: 1, Created: c.created, Replayed: true}, got)
			f.noWrites()
		})
	}
}

func TestPromoteRefusesWhatItCannotStore(t *testing.T) {
	cases := []struct {
		name  string
		p     Promotion
		setup func(f *fix)
		code  string
	}{
		{"no date", promotion(func(p *Promotion) { p.ReviewBy = nil }), nil, "LIBRARY_VALIDITY_REQUIRED"},
		{"both dates", promotion(func(p *Promotion) { p.ValidUntil = text("2030-12-31") }), nil, "LIBRARY_VALIDITY_REQUIRED"},
		{"a key service that does not answer", promotion(), func(f *fix) {
			f.crypto.encryptErr = errcode.New(errcode.EncryptionUnavailable, "")
		}, "ENCRYPTION_UNAVAILABLE"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFix(t)
			if c.setup != nil {
				c.setup(f)
			}

			_, err := f.svc.Promote(context.Background(), tenant, key, c.p)

			assert.Equal(t, c.code, codeOf(t, err))
			f.noWrites()
		})
	}
}

func TestPromotePassesStoreFailures(t *testing.T) {
	down := errcode.New(errcode.ServiceUnavailable, "")
	cases := map[string]func(f *fix){
		"an insert failure": func(f *fix) {
			f.store.EXPECT().Insert(gomock.Any(), gomock.Any(), gomock.Any()).Return(false, down)
		},
		"a failure to read the item a source already has": func(f *fix) {
			f.store.EXPECT().Insert(gomock.Any(), gomock.Any(), gomock.Any()).Return(false, nil)
			f.store.EXPECT().BySource(gomock.Any(), tenant, sourceVer).Return(library.Entry{}, down)
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFix(t)
			f.keys.EXPECT().Find(gomock.Any(), tenant, key.Value).Return(nil, nil)
			setup(f)

			// The failed call expects no InsertCompleted, so it stores no key.
			_, err := f.svc.Promote(context.Background(), tenant, key, promotion())

			require.ErrorIs(t, err, down)
			assert.Equal(t, "SERVICE_UNAVAILABLE", codeOf(t, err))
			f.noWrites()

			f.next(itemID, versionID)
			var item library.Item
			var first library.Version
			f.localKey(idempotency.Result{Status: 201, ID: versionID})
			f.itemInserted(&item, &first)
			f.recorded()
			got, err := f.svc.Promote(context.Background(), tenant, key, promotion())
			require.NoError(t, err)
			assert.False(t, got.Replayed, "the repeat runs from the start")
			assert.True(t, got.Created)
		})
	}
}

func TestPromoteOfARepeatPassesAReadFailure(t *testing.T) {
	f := newFix(t)
	f.keys.EXPECT().Find(gomock.Any(), tenant, key.Value).
		Return(&idempotency.Record{Fingerprint: key.Fingerprint, Result: &idempotency.Result{Status: 201, ID: prevID}}, nil)
	f.store.EXPECT().Version(gomock.Any(), tenant, prevID).Return(library.Entry{}, errBoom)

	_, err := f.svc.Promote(context.Background(), tenant, key, promotion())

	assert.ErrorIs(t, err, errBoom)
}

func TestEveryWriteRefusesAKeyUsedForAnotherRequest(t *testing.T) {
	f := newFix(t)
	f.keys.EXPECT().Lease(gomock.Any(), tenant, key.Value, key.Fingerprint, gomock.Any()).
		Return(&idempotency.Record{Fingerprint: "another"}, nil)

	_, err := f.svc.Create(context.Background(), approverA, key, draft())

	assert.Equal(t, "IDEMPOTENCY_KEY_REUSED", codeOf(t, err))
}
