package vendors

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
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/contact"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/idempotency"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/trade"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/vendor"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port/mocks"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

var (
	tenant   = uuid.MustParse("00000000-0000-7000-8000-0000000000a1")
	actor    = uuid.MustParse("00000000-0000-7000-8000-0000000000a2")
	rowID    = uuid.MustParse("00000000-0000-7000-8000-0000000000b1")
	deptBD   = uuid.MustParse("00000000-0000-7000-8000-0000000000d1")
	deptProc = uuid.MustParse("00000000-0000-7000-8000-0000000000d2")
	sys      = access.SystemDepartments{TenderBD: deptBD, Procurement: deptProc}

	tradeA  = uuid.MustParse("00000000-0000-7000-8000-0000000000e1")
	tradeB  = uuid.MustParse("00000000-0000-7000-8000-0000000000e2")
	tradeC  = uuid.MustParse("00000000-0000-7000-8000-0000000000e3")
	clientX = uuid.MustParse("00000000-0000-7000-8000-0000000000c1")
	clientY = uuid.MustParse("00000000-0000-7000-8000-0000000000c2")
	docA    = uuid.MustParse("00000000-0000-7000-8000-0000000000f1")
	docB    = uuid.MustParse("00000000-0000-7000-8000-0000000000f2")

	now   = time.Date(2030, 5, 6, 7, 8, 9, 123456789, time.UTC)
	stamp = now.Truncate(time.Microsecond)
	older = time.Date(2029, 1, 2, 3, 4, 5, 0, time.UTC)

	procurementUser = member(deptProc)
	bdUser          = member(deptBD)
	tenantAdmin     = identity.Identity{TenantID: tenant, UserID: actor, Roles: []string{identity.RoleTenantAdmin}}
	key             = write.Key{Value: "key-0001", Fingerprint: "fp-1"}
	errBoom         = errors.New("boom")
)

func member(dept uuid.UUID) identity.Identity {
	return identity.Identity{TenantID: tenant, UserID: actor, Departments: map[uuid.UUID]identity.Level{dept: identity.LevelPreparator}}
}

type fixedClock struct{}

func (fixedClock) Now() time.Time { return now }

// fakeCrypto seals under the table and row id it is given and opens only under the same (LLD §6.2 item 2).
type fakeCrypto struct {
	f                *fix
	encryptErr       error
	decryptErr       error
	encrypted        []string
	hashed           []string
	decryptedObjects int
}

func (c *fakeCrypto) Encrypt(_ context.Context, tenantID uuid.UUID, table string, id uuid.UUID, plaintext []byte) (string, error) {
	c.f.outside("encrypt")
	if c.encryptErr != nil {
		return "", c.encryptErr
	}
	c.encrypted = append(c.encrypted, string(plaintext))
	return fmt.Sprintf("ct|%s|%s|%s", table, id, plaintext), nil
}

func (c *fakeCrypto) Decrypt(_ context.Context, _ uuid.UUID, items []port.Protected) ([][]byte, error) {
	c.f.outside("decrypt")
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
		c.decryptedObjects++
	}
	return out, nil
}

func (c *fakeCrypto) Hash(_ context.Context, _ uuid.UUID, keyVersion int, value string) (string, error) {
	c.f.outside("hash")
	c.hashed = append(c.hashed, value)
	return fmt.Sprintf("v%d:h(%s)", keyVersion, value), nil
}

func (c *fakeCrypto) LatestKeyVersion(context.Context, uuid.UUID) (int, error) {
	c.f.outside("key-version")
	return 3, nil
}

type fix struct {
	t        *testing.T
	order    []string
	inTx     int
	tx       *mocks.MockTransactor
	keys     *mocks.MockIdempotencyStore
	store    *mocks.MockVendorStore
	trades   *mocks.MockTradeStore
	contacts *mocks.MockContactLookup
	epoch    *mocks.MockRestoreEpoch
	outbox   *mocks.MockOutbox
	audit    *mocks.MockAuditTrail
	docs     *mocks.MockDocumentChecker
	depts    *mocks.MockDepartments
	crypto   *fakeCrypto
	svc      *Service
	events   []port.Event
	entries  []port.AuditEntry
}

func newFix(t *testing.T) *fix {
	t.Helper()
	ctrl := gomock.NewController(t)
	f := &fix{
		t: t, tx: mocks.NewMockTransactor(ctrl), keys: mocks.NewMockIdempotencyStore(ctrl), store: mocks.NewMockVendorStore(ctrl),
		trades: mocks.NewMockTradeStore(ctrl), contacts: mocks.NewMockContactLookup(ctrl), epoch: mocks.NewMockRestoreEpoch(ctrl),
		outbox: mocks.NewMockOutbox(ctrl), audit: mocks.NewMockAuditTrail(ctrl), docs: mocks.NewMockDocumentChecker(ctrl),
		depts: mocks.NewMockDepartments(ctrl),
	}
	f.crypto = &fakeCrypto{f: f}
	f.svc = New(Deps{
		Run: write.NewRunner(f.tx, f.keys, fixedClock{}), Store: f.store, Trades: f.trades, Contacts: f.contacts, Epoch: f.epoch,
		Outbox: f.outbox, Audit: f.audit, Crypto: f.crypto, Documents: f.docs, Departments: f.depts, Clock: fixedClock{},
	})
	f.svc.newID = func() uuid.UUID { return rowID }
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

func (f *fix) departments() { f.depts.EXPECT().Resolve(gomock.Any(), tenant).Return(sys, nil) }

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

// recorded lets the event and the audit entry be written, and keeps them.
func (f *fix) recorded() {
	f.epoch.EXPECT().Current(gomock.Any()).Return(int64(7), nil)
	f.outbox.EXPECT().Enqueue(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, evs ...port.Event) error {
		f.mark("event")
		f.events = append(f.events, evs...)
		return nil
	})
	f.audit.EXPECT().Record(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, e port.AuditEntry) error {
		f.mark("audit")
		f.entries = append(f.entries, e)
		return nil
	})
}

func (f *fix) stored(v vendor.Vendor) {
	f.store.EXPECT().Get(gomock.Any(), tenant, v.ID).Return(v, nil)
}
func (f *fix) locked(v vendor.Vendor) {
	f.store.EXPECT().Lock(gomock.Any(), tenant, v.ID).Return(v, nil)
}

func (f *fix) updated(got *vendor.Vendor) {
	f.store.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, v vendor.Vendor) error {
		f.mark("update")
		*got = v
		return nil
	})
}

func (f *fix) inserted(got *vendor.Vendor) {
	f.store.EXPECT().Insert(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, v vendor.Vendor) error {
		f.mark("insert")
		*got = v
		return nil
	})
}

// tradesFound lets the trades be read outside the transaction, and the same ones locked shared inside it.
func (f *fix) tradesFound(ids []uuid.UUID, found ...trade.Trade) {
	f.trades.EXPECT().Find(gomock.Any(), tenant, ids).DoAndReturn(func(context.Context, uuid.UUID, []uuid.UUID) ([]trade.Trade, error) {
		f.outside("find-trades")
		return found, nil
	})
	f.trades.EXPECT().LockShared(gomock.Any(), tenant, ids).DoAndReturn(func(context.Context, uuid.UUID, []uuid.UUID) ([]trade.Trade, error) {
		f.mark("lock-trades")
		assert.Positive(f.t, f.inTx, "the trades are locked inside the transaction")
		return found, nil
	})
}

func (f *fix) clientsExist(ids ...uuid.UUID) {
	f.store.EXPECT().MissingClients(gomock.Any(), tenant, ids).DoAndReturn(func(context.Context, uuid.UUID, []uuid.UUID) ([]uuid.UUID, error) {
		f.outside("find-clients")
		return nil, nil
	})
}

func (f *fix) documentsPass(ids ...uuid.UUID) {
	f.docs.EXPECT().Check(gomock.Any(), tenant, port.PurposeVendorPrequalification, ids).DoAndReturn(func(context.Context, uuid.UUID, string, []uuid.UUID) error {
		f.outside("check-documents")
		return nil
	})
}

func body(t *testing.T, s string) vendor.Fields {
	t.Helper()
	var f vendor.Fields
	require.NoError(t, json.Unmarshal([]byte(s), &f))
	return f
}

func text(s string) *string { return &s }

func sealed(p vendor.Protected) string {
	raw, _ := json.Marshal(p)
	return fmt.Sprintf("ct|%s|%s|%s", vendor.Table, rowID, raw)
}

var held = vendor.Protected{Contacts: []contact.Contact{{Name: "Ann", Email: "Ann@Acme.example", Phone: "123"}}, Notes: text("pays late")}

func inUse(id uuid.UUID, name string) trade.Trade {
	return trade.Trade{ID: id, TenantID: tenant, Name: name, RecordVersion: 1, CreatedAt: older, UpdatedAt: older}
}

func gone(id uuid.UUID, name string) trade.Trade {
	t := inUse(id, name)
	t.RetiredAt = &older
	return t
}

func row(mods ...func(*vendor.Vendor)) vendor.Vendor {
	v := vendor.Vendor{
		ID: rowID, TenantID: tenant, Name: "Acme", ERPReference: text("ERP-1"),
		Trades:          []vendor.TradeRef{{ID: tradeA, Name: "Civil"}},
		ClientApprovals: map[string]string{clientX.String(): vendor.Approved}, DocumentIDs: []uuid.UUID{docA},
		Ciphertext: sealed(held), RecordVersion: 4, CreatedAt: older, UpdatedAt: older,
	}
	for _, m := range mods {
		m(&v)
	}
	return v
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
	defs, err := eventbus.Definitions([]string{vendor.EventChanged})
	require.NoError(f.t, err)
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(defs[vendor.EventChanged]))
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

const fullBody = `{"name":"  Acme ","erp_reference":"ERP-1","trade_ids":["%s","%s"],"client_approvals":{"%s":"approved"},` +
	`"prequalified_until":"2031-02-03","prequalification_document_ids":["%s"],` +
	`"contacts":[{"name":"Ann","email":"Ann@Acme.example","phone":"123"}],"notes":"pays late"}`

func fullFields(t *testing.T) vendor.Fields {
	f := body(t, fmt.Sprintf(fullBody, tradeB, tradeA, strings.ToUpper(clientX.String()), docA))
	name := "Acme"
	f.Name.Value = &name
	return f
}

func TestCreateChecksOutsideTheTransactionThenWritesTheVendorItsLinksHashesEventAndAuditEntryInOne(t *testing.T) {
	f := newFix(t)
	f.departments()
	ids := []uuid.UUID{tradeB, tradeA}
	f.tradesFound(ids, inUse(tradeA, "Civil"), inUse(tradeB, "Electrical"))
	f.clientsExist(clientX)
	f.documentsPass(docA)
	f.leased(idempotency.Result{Status: 201, ID: rowID})
	f.recorded()
	var got vendor.Vendor
	f.inserted(&got)
	f.contacts.EXPECT().Replace(gomock.Any(), tenant, port.KindVendor, rowID, []string{"v3:h(ann@acme.example)"}).DoAndReturn(
		func(context.Context, uuid.UUID, string, uuid.UUID, []string) error { f.mark("contacts"); return nil })

	res, err := f.svc.Create(context.Background(), procurementUser, key, fullFields(t))

	require.NoError(t, err)
	assert.Equal(t, []string{
		"begin", "end", // the lease
		"find-trades", "find-clients", "check-documents", "encrypt", "key-version", "hash", // none inside a transaction
		"begin", "lock-trades", "insert", "contacts", "event", "audit", "end",
	}, f.order)
	assert.Equal(t, vendor.Vendor{
		ID: rowID, TenantID: tenant, Name: "Acme", ERPReference: text("ERP-1"),
		Trades:          []vendor.TradeRef{{ID: tradeA, Name: "Civil"}, {ID: tradeB, Name: "Electrical"}},
		ClientApprovals: map[string]string{clientX.String(): vendor.Approved}, PrequalifiedUntil: text("2031-02-03"),
		DocumentIDs: []uuid.UUID{docA}, Ciphertext: sealed(held), RecordVersion: 1, CreatedAt: stamp, UpdatedAt: stamp,
	}, got)
	assert.Equal(t, got, res.Vendor)
	assert.Equal(t, &held, res.Protected)
	require.Len(t, f.events, 1)
	assert.Equal(t, vendor.EventChanged, f.events[0].Type)
	assert.Equal(t, rowID.String(), f.events[0].Subject)
	assert.Equal(t, vendor.Payload(got, 7), f.events[0].Payload)
	require.Len(t, f.entries, 1)
	assert.Equal(t, vendor.ActionCreated, f.entries[0].Action)
	assert.Equal(t, []string{rowID.String(), "7", "1"}, f.entries[0].KeyParts)
	assert.Equal(t, []string{"name", "erp_reference", "trades", "client_approvals", "prequalified_until", "prequalification_document_ids", "contacts", "notes"},
		f.entries[0].Metadata["fields"])
	f.valid()
}

func TestCreateWithNothingToCheckCallsNoPeerAndNoCatalogOfTrades(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.leased(idempotency.Result{Status: 201, ID: rowID})
	f.recorded()
	var got vendor.Vendor
	f.inserted(&got)

	res, err := f.svc.Create(context.Background(), procurementUser, key, body(t, `{"name":"Acme"}`))

	require.NoError(t, err)
	assert.Empty(t, res.Vendor.Trades)
	assert.Empty(t, f.crypto.encrypted, "nothing to seal")
	assert.Equal(t, []string{"begin", "end", "begin", "insert", "event", "audit", "end"}, f.order)
	assert.Equal(t, "", got.Ciphertext)
	assert.Equal(t, map[string]string{}, got.ClientApprovals)
}

func TestCreateByAnyoneButAProcurementUserIsRefusedBeforeAnyRead(t *testing.T) {
	for name, caller := range map[string]identity.Identity{"a Tenant Admin": tenantAdmin, "a Tender/BD user": bdUser} {
		f := newFix(t)
		f.departments()

		_, err := f.svc.Create(context.Background(), caller, key, fullFields(t))

		assert.Equal(t, "ROLE_INSUFFICIENT", codeOf(t, err), name)
		assert.Empty(t, f.order, name)
	}
}

func TestCreateReturnsTheCatalogFailure(t *testing.T) {
	f := newFix(t)
	f.depts.EXPECT().Resolve(gomock.Any(), tenant).Return(access.SystemDepartments{}, errcode.New(errcode.DepartmentsUnavailable, ""))

	_, err := f.svc.Create(context.Background(), procurementUser, key, fullFields(t))

	assert.Equal(t, "DEPARTMENTS_UNAVAILABLE", codeOf(t, err))
}

func TestUpdateReturnsTheCatalogFailureBeforeReadingTheVendor(t *testing.T) {
	f := newFix(t)
	f.depts.EXPECT().Resolve(gomock.Any(), tenant).Return(access.SystemDepartments{}, errcode.New(errcode.DepartmentsUnavailable, ""))

	_, err := f.svc.Update(context.Background(), procurementUser, rowID, 4, body(t, `{"name":"Other"}`))

	assert.Equal(t, "DEPARTMENTS_UNAVAILABLE", codeOf(t, err))
	assert.Empty(t, f.order)
}

func TestCreateRefusesAClientKeyThatIsNoUuidBeforeTheKeyIsTaken(t *testing.T) {
	f := newFix(t)
	f.departments()

	_, err := f.svc.Create(context.Background(), procurementUser, key, body(t, `{"name":"Acme","client_approvals":{"zzz":"approved","aaa":"approved"}}`))

	assert.Equal(t, "CLIENT_REFERENCE_INVALID", codeOf(t, err))
	assert.Equal(t, []string{"aaa", "zzz"}, extension(t, err, "client_ids"))
	assert.Empty(t, f.order)
}

func TestCreateRefusesATradeThatIsUnknownOrRetiredAndListsEveryOne(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.trades.EXPECT().Find(gomock.Any(), tenant, []uuid.UUID{tradeA, tradeB, tradeC}).Return([]trade.Trade{gone(tradeA, "Civil"), inUse(tradeC, "Plant")}, nil)
	f.leaseOnly()

	_, err := f.svc.Create(context.Background(), procurementUser, key, body(t, fmt.Sprintf(`{"name":"Acme","trade_ids":["%s","%s","%s"]}`, tradeA, tradeB, tradeC)))

	assert.Equal(t, "TRADE_REFERENCE_INVALID", codeOf(t, err))
	assert.Equal(t, []string{tradeA.String(), tradeB.String()}, extension(t, err, "trade_ids"))
}

func TestCreateRefusesAClientThatIsNotOneOfTheTenant(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.store.EXPECT().MissingClients(gomock.Any(), tenant, []uuid.UUID{clientX, clientY}).Return([]uuid.UUID{clientY}, nil)
	f.leaseOnly()

	_, err := f.svc.Create(context.Background(), procurementUser, key,
		body(t, fmt.Sprintf(`{"name":"Acme","client_approvals":{"%s":"approved","%s":"not_approved"}}`, clientY, clientX)))

	assert.Equal(t, "CLIENT_REFERENCE_INVALID", codeOf(t, err))
	assert.Equal(t, []string{clientY.String()}, extension(t, err, "client_ids"))
}

func TestCreateWithADocumentThatFailsTheCheckWritesNothingAndReleasesTheKey(t *testing.T) {
	for name, failure := range map[string]error{
		"refused":     errcode.New(errcode.DocumentReferenceInvalid, "").With("document_version_ids", []string{docA.String()}),
		"unavailable": errcode.New(errcode.DocumentCheckUnavailable, ""),
		"pending":     errcode.New(errcode.DocumentScanPending, "").With("document_version_ids", []string{docA.String()}),
	} {
		f := newFix(t)
		f.departments()
		f.docs.EXPECT().Check(gomock.Any(), tenant, port.PurposeVendorPrequalification, []uuid.UUID{docA}).Return(failure)
		f.leaseOnly()

		_, err := f.svc.Create(context.Background(), procurementUser, key, body(t, fmt.Sprintf(`{"name":"Acme","prequalification_document_ids":["%s","%s"]}`, docA, docA)))

		assert.Equal(t, failure.(*errcode.Error).Code.Name(), codeOf(t, err), name)
		assert.Equal(t, []string{"begin", "end", "begin", "end"}, f.order, name+": the lease and the release, no effect")
	}
}

func TestCreateFindsATradeRetiredAfterTheCheckInsideTheTransactionAndWritesNothing(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.trades.EXPECT().Find(gomock.Any(), tenant, []uuid.UUID{tradeA}).Return([]trade.Trade{inUse(tradeA, "Civil")}, nil)
	f.trades.EXPECT().LockShared(gomock.Any(), tenant, []uuid.UUID{tradeA}).Return([]trade.Trade{gone(tradeA, "Civil")}, nil)
	f.leasedThenReleased()

	_, err := f.svc.Create(context.Background(), procurementUser, key, body(t, fmt.Sprintf(`{"name":"Acme","trade_ids":["%s"]}`, tradeA)))

	assert.Equal(t, "TRADE_REFERENCE_INVALID", codeOf(t, err))
	assert.Equal(t, []string{tradeA.String()}, extension(t, err, "trade_ids"))
}

func TestCreateReturnsTheFailureOfAnyStepAndReleasesTheKey(t *testing.T) {
	steps := map[string]func(f *fix){
		"the key service": func(f *fix) { f.crypto.encryptErr = errBoom },
		"the trade read":  func(f *fix) {},
		"the insert": func(f *fix) {
			f.store.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(errcode.New(errcode.VendorNameTaken, ""))
		},
		"the lookup": func(f *fix) {
			f.store.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil)
			f.contacts.EXPECT().Replace(gomock.Any(), tenant, port.KindVendor, rowID, gomock.Any()).Return(errBoom)
		},
		"the epoch": func(f *fix) {
			f.store.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil)
			f.contacts.EXPECT().Replace(gomock.Any(), tenant, port.KindVendor, rowID, gomock.Any()).Return(nil)
			f.epoch.EXPECT().Current(gomock.Any()).Return(int64(0), errBoom)
		},
		"the event": func(f *fix) {
			f.store.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil)
			f.contacts.EXPECT().Replace(gomock.Any(), tenant, port.KindVendor, rowID, gomock.Any()).Return(nil)
			f.epoch.EXPECT().Current(gomock.Any()).Return(int64(1), nil)
			f.outbox.EXPECT().Enqueue(gomock.Any(), gomock.Any()).Return(errBoom)
		},
	}
	for name, step := range steps {
		f := newFix(t)
		f.departments()
		switch name {
		case "the key service":
			f.trades.EXPECT().Find(gomock.Any(), tenant, gomock.Any()).Return([]trade.Trade{inUse(tradeA, "Civil")}, nil)
			f.leaseOnly()
		case "the trade read":
			f.trades.EXPECT().Find(gomock.Any(), tenant, gomock.Any()).Return(nil, errBoom)
			f.leaseOnly()
		default:
			f.trades.EXPECT().Find(gomock.Any(), tenant, gomock.Any()).Return([]trade.Trade{inUse(tradeA, "Civil")}, nil)
			f.trades.EXPECT().LockShared(gomock.Any(), tenant, gomock.Any()).Return([]trade.Trade{inUse(tradeA, "Civil")}, nil)
			f.leasedThenReleased()
		}
		step(f)

		_, err := f.svc.Create(context.Background(), procurementUser, key, body(t, fmt.Sprintf(`{"name":"Acme","trade_ids":["%s"],"contacts":[{"name":"Ann","email":"a@x.example"}]}`, tradeA)))

		require.Error(t, err, name)
		if name == "the insert" {
			assert.Equal(t, "VENDOR_NAME_TAKEN", codeOf(t, err))
		} else {
			assert.ErrorIs(t, err, errBoom, name)
		}
	}
}

func TestCreateRepeatWhileTheLeaseLivesIsInFlightAndAfterItPassedRunsTheCheckAgain(t *testing.T) {
	fields := body(t, fmt.Sprintf(`{"name":"Acme","prequalification_document_ids":["%s"]}`, docA))
	leasedUntil := func(until time.Time) *idempotency.Record {
		return &idempotency.Record{Fingerprint: key.Fingerprint, LeaseUntil: &until}
	}

	f := newFix(t)
	f.departments()
	f.keys.EXPECT().Lease(gomock.Any(), tenant, key.Value, key.Fingerprint, gomock.Any()).Return(leasedUntil(now.Add(time.Nanosecond)), nil)
	_, err := f.svc.Create(context.Background(), procurementUser, key, fields)
	assert.Equal(t, "IDEMPOTENCY_KEY_IN_FLIGHT", codeOf(t, err))
	assert.Equal(t, []string{"begin", "end"}, f.order, "nothing is checked, written or released")

	f = newFix(t)
	f.departments()
	f.keys.EXPECT().Lease(gomock.Any(), tenant, key.Value, key.Fingerprint, gomock.Any()).Return(leasedUntil(now), nil)
	f.keys.EXPECT().TakeOver(gomock.Any(), tenant, key.Value, now.Add(30*time.Second)).Return(nil)
	f.keys.EXPECT().Lock(gomock.Any(), tenant, key.Value).Return(leasedUntil(now.Add(30*time.Second)), nil)
	f.keys.EXPECT().Complete(gomock.Any(), tenant, key.Value, idempotency.Result{Status: 201, ID: rowID}).Return(nil)
	f.documentsPass(docA)
	f.recorded()
	var got vendor.Vendor
	f.inserted(&got)
	res, err := f.svc.Create(context.Background(), procurementUser, key, fields)
	require.NoError(t, err)
	assert.False(t, res.Replayed)
	assert.Contains(t, f.order, "check-documents")
	assert.Equal(t, []uuid.UUID{docA}, got.DocumentIDs)
}

func TestCreateStopsAtTheFirstReferenceItRefuses(t *testing.T) {
	fields := fmt.Sprintf(`{"name":"Acme","trade_ids":["%s"],"client_approvals":{"%s":"approved"},"prequalification_document_ids":["%s"]}`,
		tradeA, clientX, docA)
	cases := map[string]struct {
		prep            func(f *fix)
		code, extension string
		refused         uuid.UUID
	}{
		"a retired trade asks neither the clients nor the documents": {
			func(f *fix) {
				f.trades.EXPECT().Find(gomock.Any(), tenant, []uuid.UUID{tradeA}).Return([]trade.Trade{gone(tradeA, "Civil")}, nil)
			}, "TRADE_REFERENCE_INVALID", "trade_ids", tradeA,
		},
		"a missing client does not ask the documents": {
			func(f *fix) {
				f.trades.EXPECT().Find(gomock.Any(), tenant, []uuid.UUID{tradeA}).Return([]trade.Trade{inUse(tradeA, "Civil")}, nil)
				f.store.EXPECT().MissingClients(gomock.Any(), tenant, []uuid.UUID{clientX}).Return([]uuid.UUID{clientX}, nil)
			}, "CLIENT_REFERENCE_INVALID", "client_ids", clientX,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFix(t)
			f.departments()
			f.leaseOnly()
			c.prep(f)

			_, err := f.svc.Create(context.Background(), procurementUser, key, body(t, fields))

			assert.Equal(t, c.code, codeOf(t, err))
			assert.Equal(t, []string{c.refused.String()}, extension(t, err, c.extension))
		})
	}
}

func TestCreateWithNotesAloneSealsAnEmptyContactList(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.leased(idempotency.Result{Status: 201, ID: rowID})
	f.recorded()
	var got vendor.Vendor
	f.inserted(&got)

	_, err := f.svc.Create(context.Background(), procurementUser, key, body(t, `{"name":"Acme","notes":"pays late"}`))

	require.NoError(t, err)
	assert.Contains(t, got.Ciphertext, `"contacts":[]`)
	assert.Contains(t, got.Ciphertext, `"notes":"pays late"`)
	assert.NotContains(t, f.order, "hash")
}

func TestCreateRepeatAnswersTheVendorAsItStandsNowWithoutAnyCheck(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.keys.EXPECT().Lease(gomock.Any(), tenant, key.Value, key.Fingerprint, gomock.Any()).
		Return(&idempotency.Record{Fingerprint: key.Fingerprint, Result: &idempotency.Result{Status: 201, ID: rowID}}, nil)
	f.depts.EXPECT().Resolve(gomock.Any(), tenant).Return(sys, nil)
	f.stored(row(func(v *vendor.Vendor) { v.Name = "Renamed since"; v.RecordVersion = 9 }))

	res, err := f.svc.Create(context.Background(), procurementUser, key, fullFields(t))

	require.NoError(t, err)
	assert.True(t, res.Replayed)
	assert.Equal(t, "Renamed since", res.Vendor.Name)
	assert.Equal(t, "Ann", res.Protected.Contacts[0].Name)
}

func TestCreateRepeatFailsWhenTheVendorCannotBeReadBack(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.keys.EXPECT().Lease(gomock.Any(), tenant, key.Value, key.Fingerprint, gomock.Any()).
		Return(&idempotency.Record{Fingerprint: key.Fingerprint, Result: &idempotency.Result{Status: 201, ID: rowID}}, nil)
	f.store.EXPECT().Get(gomock.Any(), tenant, rowID).Return(vendor.Vendor{}, errBoom)

	_, err := f.svc.Create(context.Background(), procurementUser, key, fullFields(t))

	assert.ErrorIs(t, err, errBoom)
}

func TestCreateWithAKeyOfAnotherRequestIsRefused(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.keys.EXPECT().Lease(gomock.Any(), tenant, key.Value, key.Fingerprint, gomock.Any()).Return(&idempotency.Record{Fingerprint: "another"}, nil)

	_, err := f.svc.Create(context.Background(), procurementUser, key, fullFields(t))

	assert.Equal(t, "IDEMPOTENCY_KEY_REUSED", codeOf(t, err))
}

func TestGetShowsContactsAndNotesOnlyToAProcurementUserAndATenantAdmin(t *testing.T) {
	for name, tc := range map[string]struct {
		caller identity.Identity
		sees   bool
	}{"procurement": {procurementUser, true}, "tenant admin": {tenantAdmin, true}, "bd": {bdUser, false}} {
		f := newFix(t)
		if name != "tenant admin" {
			f.departments()
		}
		f.stored(row())

		res, err := f.svc.Get(context.Background(), tc.caller, rowID)

		require.NoError(t, err, name)
		assert.Equal(t, "Acme", res.Vendor.Name)
		if tc.sees {
			require.NotNil(t, res.Protected, name)
			assert.Equal(t, held, *res.Protected)
		} else {
			assert.Nil(t, res.Protected, name)
			assert.Zero(t, f.crypto.decryptedObjects, name+": nothing is decrypted for a reader without the right")
		}
	}
}

func TestGetOfAVendorWithNoEncryptedObjectShowsEmptyContactsToAReader(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.stored(row(func(v *vendor.Vendor) { v.Ciphertext = "" }))

	res, err := f.svc.Get(context.Background(), procurementUser, rowID)

	require.NoError(t, err)
	require.NotNil(t, res.Protected)
	assert.Empty(t, res.Protected.Contacts)
	assert.Nil(t, res.Protected.Notes)
}

func TestGetFailures(t *testing.T) {
	f := newFix(t)
	f.store.EXPECT().Get(gomock.Any(), tenant, rowID).Return(vendor.Vendor{}, errcode.New(errcode.VendorNotFound, ""))
	_, err := f.svc.Get(context.Background(), tenantAdmin, rowID)
	assert.Equal(t, "VENDOR_NOT_FOUND", codeOf(t, err))

	f = newFix(t)
	f.stored(row())
	f.crypto.decryptErr = errBoom
	_, err = f.svc.Get(context.Background(), tenantAdmin, rowID)
	assert.ErrorIs(t, err, errBoom)

	f = newFix(t)
	f.stored(row())
	f.depts.EXPECT().Resolve(gomock.Any(), tenant).Return(access.SystemDepartments{}, errBoom)
	_, err = f.svc.Get(context.Background(), bdUser, rowID)
	assert.ErrorIs(t, err, errBoom)
}

func TestListPagesByNameAndNeverDecryptsOrAsksTheCatalog(t *testing.T) {
	f := newFix(t)
	a, b, c := row(), row(func(v *vendor.Vendor) { v.ID = uuid.New() }), row(func(v *vendor.Vendor) { v.ID = uuid.New() })
	q := vendor.ListQuery{Limit: 2}
	f.store.EXPECT().List(gomock.Any(), tenant, q).Return([]vendor.Entry{{Vendor: a, NameKey: "a"}, {Vendor: b, NameKey: "b"}, {Vendor: c, NameKey: "c"}}, nil)

	page, err := f.svc.List(context.Background(), bdUser, q)

	require.NoError(t, err)
	assert.Equal(t, []vendor.Vendor{a, b}, page.Items)
	assert.Equal(t, &vendor.Position{NameKey: "b", ID: b.ID}, page.Next)
	assert.Empty(t, f.order)

	f.store.EXPECT().List(gomock.Any(), tenant, q).Return([]vendor.Entry{{Vendor: a, NameKey: "a"}}, nil)
	page, err = f.svc.List(context.Background(), bdUser, q)
	require.NoError(t, err)
	assert.Nil(t, page.Next)

	f.store.EXPECT().List(gomock.Any(), tenant, q).Return(nil, errBoom)
	_, err = f.svc.List(context.Background(), bdUser, q)
	assert.ErrorIs(t, err, errBoom)
}

func TestUpdateOfAClearFieldRaisesTheVersionAndTouchesNoContactAndNoPeer(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.stored(row())
	f.locked(row())
	f.recorded()
	var got vendor.Vendor
	f.updated(&got)

	res, err := f.svc.Update(context.Background(), procurementUser, rowID, 4, body(t, `{"name":"Acme Ltd","erp_reference":null,"prequalified_until":"2032-01-01"}`))

	require.NoError(t, err)
	assert.EqualValues(t, 5, got.RecordVersion)
	assert.Equal(t, stamp, got.UpdatedAt)
	assert.Equal(t, "Acme Ltd", got.Name)
	assert.Nil(t, got.ERPReference)
	assert.Equal(t, row().Ciphertext, got.Ciphertext, "the encrypted object is left as it was")
	assert.Equal(t, []vendor.TradeRef{{ID: tradeA, Name: "Civil"}}, got.Trades)
	assert.Equal(t, &held, res.Protected)
	assert.Equal(t, []string{"begin", "update", "event", "audit", "end"}, f.order[len(f.order)-5:])
	assert.Equal(t, vendor.ActionUpdated, f.entries[0].Action)
	assert.Equal(t, []string{"name", "erp_reference", "prequalified_until"}, f.entries[0].Metadata["fields"])
	f.valid()
}

func TestUpdateNamingANewTradeReadsItOutsideAndLocksItSharedInsideKeepingARetiredOne(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.stored(row(func(v *vendor.Vendor) { v.Trades = []vendor.TradeRef{{ID: tradeA, Name: "Civil", Retired: true}} }))
	f.locked(row(func(v *vendor.Vendor) { v.Trades = []vendor.TradeRef{{ID: tradeA, Name: "Civil", Retired: true}} }))
	f.tradesFound([]uuid.UUID{tradeB}, inUse(tradeB, "Electrical"))
	f.recorded()
	var got vendor.Vendor
	f.updated(&got)

	res, err := f.svc.Update(context.Background(), procurementUser, rowID, 4, body(t, fmt.Sprintf(`{"trade_ids":["%s","%s"]}`, tradeB, tradeA)))

	require.NoError(t, err)
	assert.Equal(t, []vendor.TradeRef{{ID: tradeA, Name: "Civil", Retired: true}, {ID: tradeB, Name: "Electrical"}}, got.Trades)
	assert.Equal(t, got.Trades, res.Vendor.Trades)
	assert.Equal(t, []string{"trades"}, f.entries[0].Metadata["fields"])
	assert.EqualValues(t, 5, f.events[0].Payload.(vendor.ChangedPayload).RecordVersion, "a trade change raises the version and writes an event")
}

func TestUpdateNamingARetiredOrUnknownTradeNewlyIsRefused(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.stored(row())
	f.trades.EXPECT().Find(gomock.Any(), tenant, []uuid.UUID{tradeB, tradeC}).Return([]trade.Trade{gone(tradeB, "Electrical")}, nil)

	_, err := f.svc.Update(context.Background(), procurementUser, rowID, 4, body(t, fmt.Sprintf(`{"trade_ids":["%s","%s","%s"]}`, tradeA, tradeB, tradeC)))

	assert.Equal(t, "TRADE_REFERENCE_INVALID", codeOf(t, err))
	assert.Equal(t, []string{tradeB.String(), tradeC.String()}, extension(t, err, "trade_ids"))
}

func TestUpdateChecksOnlyTheClientsAndDocumentsItNamesNewly(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.stored(row())
	f.locked(row())
	f.clientsExist(clientY)
	f.documentsPass(docB)
	f.recorded()
	var got vendor.Vendor
	f.updated(&got)

	_, err := f.svc.Update(context.Background(), procurementUser, rowID, 4,
		body(t, fmt.Sprintf(`{"client_approvals":{"%s":"approved","%s":"pending_prequalification"},"prequalification_document_ids":["%s","%s"]}`, clientX, clientY, docA, docB)))

	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{docA, docB}, got.DocumentIDs)
	assert.Equal(t, map[string]string{clientX.String(): vendor.Approved, clientY.String(): vendor.PendingPrequalification}, got.ClientApprovals)
	assert.Equal(t, []string{"decrypt", "find-clients", "check-documents"}, f.order[:3])
}

func TestUpdateRefusalsOfTheChecksWriteNothing(t *testing.T) {
	cases := map[string]struct {
		body string
		prep func(f *fix)
		want string
	}{
		"a client of another tenant": {
			fmt.Sprintf(`{"client_approvals":{"%s":"approved"}}`, clientY),
			func(f *fix) {
				f.store.EXPECT().MissingClients(gomock.Any(), tenant, []uuid.UUID{clientY}).Return([]uuid.UUID{clientY}, nil)
			}, "CLIENT_REFERENCE_INVALID",
		},
		"a client key that is no uuid": {`{"client_approvals":{"x":"approved"}}`, func(f *fix) {}, "CLIENT_REFERENCE_INVALID"},
		"a document that fails": {
			fmt.Sprintf(`{"prequalification_document_ids":["%s"]}`, docB),
			func(f *fix) {
				f.docs.EXPECT().Check(gomock.Any(), tenant, port.PurposeVendorPrequalification, []uuid.UUID{docB}).Return(errcode.New(errcode.DocumentCheckUnavailable, ""))
			}, "DOCUMENT_CHECK_UNAVAILABLE",
		},
		"a trade read that fails": {
			fmt.Sprintf(`{"trade_ids":["%s"]}`, tradeB),
			func(f *fix) { f.trades.EXPECT().Find(gomock.Any(), tenant, gomock.Any()).Return(nil, errBoom) }, "",
		},
		"a client read that fails": {
			fmt.Sprintf(`{"client_approvals":{"%s":"approved"}}`, clientY),
			func(f *fix) {
				f.store.EXPECT().MissingClients(gomock.Any(), tenant, gomock.Any()).Return(nil, errBoom)
			}, "",
		},
	}
	for name, c := range cases {
		f := newFix(t)
		f.departments()
		f.stored(row())
		c.prep(f)

		_, err := f.svc.Update(context.Background(), procurementUser, rowID, 4, body(t, c.body))

		require.Error(t, err, name)
		if c.want != "" {
			assert.Equal(t, c.want, codeOf(t, err), name)
		}
		assert.NotContains(t, f.order, "begin", name+": no transaction")
	}
}

func TestUpdateOfContactsSealsHashesAndRewritesTheLookupAndOfNotesAloneLeavesIt(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.stored(row())
	f.locked(row())
	f.recorded()
	var got vendor.Vendor
	f.updated(&got)
	f.contacts.EXPECT().Replace(gomock.Any(), tenant, port.KindVendor, rowID, []string{"v3:h(bob@acme.example)"}).Return(nil)

	_, err := f.svc.Update(context.Background(), procurementUser, rowID, 4, body(t, `{"contacts":[{"name":"Bob","email":"Bob@Acme.example"}]}`))

	require.NoError(t, err)
	assert.Equal(t, sealed(vendor.Protected{Contacts: []contact.Contact{{Name: "Bob", Email: "Bob@Acme.example"}}, Notes: held.Notes}), got.Ciphertext)
	assert.Equal(t, []string{"contacts"}, f.entries[0].Metadata["fields"])
	assert.Empty(t, f.entries[0].Metadata["hashes"], "an encrypted field is named and never hashed")

	f = newFix(t)
	f.departments()
	f.stored(row())
	f.locked(row())
	f.recorded()
	f.updated(&got)
	_, err = f.svc.Update(context.Background(), procurementUser, rowID, 4, body(t, `{"notes":null}`))
	require.NoError(t, err)
	assert.Equal(t, []string{"notes"}, f.entries[0].Metadata["fields"])
	assert.Equal(t, sealed(vendor.Protected{Contacts: held.Contacts}), got.Ciphertext)
}

func TestUpdateRemovingEveryContactAndNoteClearsTheObjectAndTheLookup(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.stored(row())
	f.locked(row())
	f.recorded()
	var got vendor.Vendor
	f.updated(&got)
	f.contacts.EXPECT().Replace(gomock.Any(), tenant, port.KindVendor, rowID, []string{}).Return(nil)

	res, err := f.svc.Update(context.Background(), procurementUser, rowID, 4, body(t, `{"contacts":[],"notes":null}`))

	require.NoError(t, err)
	assert.Equal(t, "", got.Ciphertext)
	assert.Empty(t, res.Protected.Contacts)
}

func TestUpdateThatChangesNothingWritesNothingAndChecksNothing(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.stored(row())

	res, err := f.svc.Update(context.Background(), procurementUser, rowID, 4, body(t, fmt.Sprintf(
		`{"name":"Acme","trade_ids":["%s","%s"],"client_approvals":{"%s":"approved"},"prequalification_document_ids":["%s"],"notes":"pays late"}`,
		tradeA, tradeA, strings.ToUpper(clientX.String()), docA)))

	require.NoError(t, err)
	assert.EqualValues(t, 4, res.Vendor.RecordVersion)
	assert.Equal(t, &held, res.Protected)
	assert.NotContains(t, f.order, "begin")
}

func TestUpdateRefusals(t *testing.T) {
	cases := map[string]struct {
		caller  identity.Identity
		version int64
		setup   func(f *fix)
		want    string
	}{
		"a caller who may not": {bdUser, 4, func(f *fix) {}, "ROLE_INSUFFICIENT"},
		"a Tenant Admin":       {tenantAdmin, 4, func(f *fix) {}, "ROLE_INSUFFICIENT"},
		"a vendor that is missing": {procurementUser, 4, func(f *fix) {
			f.store.EXPECT().Get(gomock.Any(), tenant, rowID).Return(vendor.Vendor{}, errcode.New(errcode.VendorNotFound, ""))
		}, "VENDOR_NOT_FOUND"},
		"a version that is behind": {procurementUser, 3, func(f *fix) { f.stored(row()) }, "OPTIMISTIC_LOCK_CONFLICT"},
		"a version overtaken at the lock": {procurementUser, 4, func(f *fix) {
			f.stored(row())
			f.keys.EXPECT().Lock(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
			f.locked(row(func(v *vendor.Vendor) { v.RecordVersion = 5 }))
		}, "OPTIMISTIC_LOCK_CONFLICT"},
		"a lock that fails": {procurementUser, 4, func(f *fix) {
			f.stored(row())
			f.store.EXPECT().Lock(gomock.Any(), tenant, rowID).Return(vendor.Vendor{}, errBoom)
		}, ""},
		"a name taken": {procurementUser, 4, func(f *fix) {
			f.stored(row())
			f.locked(row())
			f.store.EXPECT().Update(gomock.Any(), gomock.Any()).Return(errcode.New(errcode.VendorNameTaken, ""))
		}, "VENDOR_NAME_TAKEN"},
	}
	for name, c := range cases {
		f := newFix(t)
		f.departments()
		c.setup(f)

		_, err := f.svc.Update(context.Background(), c.caller, rowID, c.version, body(t, `{"name":"Other"}`))

		require.Error(t, err, name)
		if c.want != "" {
			assert.Equal(t, c.want, codeOf(t, err), name)
		}
	}
}

func TestAVersionConflictNamesTheCurrentVersion(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.stored(row())

	_, err := f.svc.Update(context.Background(), procurementUser, rowID, 2, body(t, `{"name":"Other"}`))

	assert.EqualValues(t, int64(4), extension(t, err, "current_record_version"))
}

func TestUpdateReturnsTheFailureOfTheLookupAndTheRecordSteps(t *testing.T) {
	steps := map[string]func(f *fix){
		"the lookup": func(f *fix) {
			f.store.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
			f.contacts.EXPECT().Replace(gomock.Any(), tenant, port.KindVendor, rowID, gomock.Any()).Return(errBoom)
		},
		"the epoch": func(f *fix) {
			f.store.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
			f.contacts.EXPECT().Replace(gomock.Any(), tenant, port.KindVendor, rowID, gomock.Any()).Return(nil)
			f.epoch.EXPECT().Current(gomock.Any()).Return(int64(0), errBoom)
		},
		"the audit entry": func(f *fix) {
			f.store.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
			f.contacts.EXPECT().Replace(gomock.Any(), tenant, port.KindVendor, rowID, gomock.Any()).Return(nil)
			f.epoch.EXPECT().Current(gomock.Any()).Return(int64(1), nil)
			f.outbox.EXPECT().Enqueue(gomock.Any(), gomock.Any()).Return(nil)
			f.audit.EXPECT().Record(gomock.Any(), gomock.Any()).Return(errBoom)
		},
		"the key service": func(f *fix) { f.crypto.encryptErr = errBoom },
	}
	for name, step := range steps {
		f := newFix(t)
		f.departments()
		f.stored(row())
		if name != "the key service" {
			f.locked(row())
		}
		step(f)

		_, err := f.svc.Update(context.Background(), procurementUser, rowID, 4, body(t, `{"contacts":[{"name":"Bob","email":"bob@x.example"}]}`))

		assert.ErrorIs(t, err, errBoom, name)
	}
}

func TestUpdateComparesTradesAsASetAndDocumentsAsAList(t *testing.T) {
	both := func(v *vendor.Vendor) {
		v.Trades = []vendor.TradeRef{{ID: tradeA, Name: "Civil"}, {ID: tradeB, Name: "Electrical"}}
		v.DocumentIDs = []uuid.UUID{docA, docB}
	}
	cases := []struct {
		name    string
		body    string
		written bool
		fields  []string
	}{
		{"trades in another order", fmt.Sprintf(`{"trade_ids":["%s","%s"]}`, tradeB, tradeA), false, nil},
		{"documents in another order", fmt.Sprintf(`{"prequalification_document_ids":["%s","%s"]}`, docB, docA), true, []string{"prequalification_document_ids"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFix(t)
			f.departments()
			f.stored(row(both))
			var got vendor.Vendor
			if tc.written {
				f.locked(row(both))
				f.recorded()
				f.updated(&got)
			}

			res, err := f.svc.Update(context.Background(), procurementUser, rowID, 4, body(t, tc.body))

			require.NoError(t, err)
			if !tc.written {
				assert.EqualValues(t, 4, res.Vendor.RecordVersion)
				assert.NotContains(t, f.order, "begin")
				assert.Empty(t, f.events)
				assert.Empty(t, f.entries)
				return
			}
			assert.EqualValues(t, 5, res.Vendor.RecordVersion)
			assert.Equal(t, []uuid.UUID{docB, docA}, got.DocumentIDs)
			require.Len(t, f.events, 1)
			assert.EqualValues(t, 5, f.events[0].Payload.(vendor.ChangedPayload).RecordVersion)
			require.Len(t, f.entries, 1)
			assert.Equal(t, tc.fields, f.entries[0].Metadata["fields"])
		})
	}
}

func TestUpdateFindsANewTradeRetiredAfterTheCheckInsideTheTransactionAndWritesNothing(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.stored(row())
	f.locked(row())
	f.trades.EXPECT().Find(gomock.Any(), tenant, []uuid.UUID{tradeB}).Return([]trade.Trade{inUse(tradeB, "Electrical")}, nil)
	f.trades.EXPECT().LockShared(gomock.Any(), tenant, []uuid.UUID{tradeB}).Return([]trade.Trade{gone(tradeB, "Electrical")}, nil)

	_, err := f.svc.Update(context.Background(), procurementUser, rowID, 4, body(t, fmt.Sprintf(`{"trade_ids":["%s","%s"]}`, tradeA, tradeB)))

	assert.Equal(t, "TRADE_REFERENCE_INVALID", codeOf(t, err))
	assert.Equal(t, []string{tradeB.String()}, extension(t, err, "trade_ids"))
	assert.Equal(t, []string{"decrypt", "begin", "end"}, f.order, "the transaction ran and nothing was written in it")
	assert.Empty(t, f.events)
	assert.Empty(t, f.entries)
}

func TestAWriteNeedsTheKeyServiceWhenItOpensOrSealsTheObjectAndWritesNothingWithoutIt(t *testing.T) {
	down := errcode.New(errcode.EncryptionUnavailable, "")
	cases := []struct {
		name string
		prep func(f *fix)
		call func(f *fix) error
	}{
		{"create with contacts", func(f *fix) {
			f.crypto.encryptErr = down
			f.leaseOnly()
		}, func(f *fix) error {
			_, err := f.svc.Create(context.Background(), procurementUser, key, body(t, `{"name":"Acme","contacts":[{"name":"Ann","email":"a@x.example"}]}`))
			return err
		}},
		{"update of contacts", func(f *fix) {
			f.crypto.encryptErr = down
			f.stored(row())
		}, func(f *fix) error {
			_, err := f.svc.Update(context.Background(), procurementUser, rowID, 4, body(t, `{"contacts":[{"name":"Bob","email":"b@x.example"}]}`))
			return err
		}},
		{"update of the name only", func(f *fix) {
			f.crypto.decryptErr = down
			f.stored(row())
		}, func(f *fix) error {
			_, err := f.svc.Update(context.Background(), procurementUser, rowID, 4, body(t, `{"name":"Other"}`))
			return err
		}},
		{"archive", func(f *fix) {
			f.crypto.decryptErr = down
			f.stored(row())
		}, func(f *fix) error {
			_, err := f.svc.Archive(context.Background(), procurementUser, rowID, 4)
			return err
		}},
		{"replay of a create", func(f *fix) {
			f.crypto.decryptErr = down
			f.departments()
			f.keys.EXPECT().Lease(gomock.Any(), tenant, key.Value, key.Fingerprint, gomock.Any()).
				Return(&idempotency.Record{Fingerprint: key.Fingerprint, Result: &idempotency.Result{Status: 201, ID: rowID}}, nil)
			f.stored(row())
		}, func(f *fix) error {
			_, err := f.svc.Create(context.Background(), procurementUser, key, fullFields(t))
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFix(t)
			f.departments()
			tc.prep(f)

			err := tc.call(f)

			assert.Equal(t, "ENCRYPTION_UNAVAILABLE", codeOf(t, err))
			for _, step := range []string{"insert", "update", "event", "audit"} {
				assert.NotContains(t, f.order, step)
			}
		})
	}
}

func TestAnObjectlessVendorIsRenamedAndArchivedWithoutTheKeyService(t *testing.T) {
	plain := func(v *vendor.Vendor) { v.Ciphertext = "" }
	cases := []struct {
		name string
		call func(s *Service) (Result, error)
	}{
		{"rename", func(s *Service) (Result, error) {
			return s.Update(context.Background(), procurementUser, rowID, 4, body(t, `{"name":"Other"}`))
		}},
		{"archive", func(s *Service) (Result, error) { return s.Archive(context.Background(), procurementUser, rowID, 4) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFix(t)
			f.departments()
			f.stored(row(plain))
			f.locked(row(plain))
			f.recorded()
			f.updated(new(vendor.Vendor))
			f.crypto.decryptErr = errcode.New(errcode.EncryptionUnavailable, "")

			res, err := tc.call(f.svc)

			require.NoError(t, err)
			assert.EqualValues(t, 5, res.Vendor.RecordVersion)
		})
	}
}

func TestArchiveStampsTheVendorAndRestoreClearsItEachWithAnEventAndAnAuditEntry(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.stored(row())
	f.locked(row())
	f.recorded()
	var got vendor.Vendor
	f.updated(&got)

	res, err := f.svc.Archive(context.Background(), procurementUser, rowID, 4)

	require.NoError(t, err)
	assert.Equal(t, &stamp, got.ArchivedAt)
	assert.EqualValues(t, 5, got.RecordVersion)
	assert.Equal(t, vendor.ActionArchived, f.entries[0].Action)
	assert.Equal(t, []string{"archived_at"}, f.entries[0].Metadata["fields"])
	assert.Equal(t, &held, res.Protected)
	require.Len(t, f.events, 1)
	assert.Equal(t, &stamp, f.events[0].Payload.(vendor.ChangedPayload).ArchivedAt)
	f.valid()

	archived := row(func(v *vendor.Vendor) { v.ArchivedAt = &older })
	f = newFix(t)
	f.departments()
	f.stored(archived)
	f.locked(archived)
	f.recorded()
	f.updated(&got)

	_, err = f.svc.Restore(context.Background(), procurementUser, rowID, 4)

	require.NoError(t, err)
	assert.Nil(t, got.ArchivedAt)
	assert.Equal(t, vendor.ActionRestored, f.entries[0].Action)
	assert.Equal(t, []string{"archived_at"}, f.entries[0].Metadata["fields"])
	require.Len(t, f.events, 1)
	payload := f.events[0].Payload.(vendor.ChangedPayload)
	assert.Nil(t, payload.ArchivedAt)
	assert.EqualValues(t, 5, payload.RecordVersion)
	f.valid()
}

func TestArchiveAndRestoreRefusals(t *testing.T) {
	archived := row(func(v *vendor.Vendor) { v.ArchivedAt = &older })
	cases := map[string]struct {
		do   func(s *Service, caller identity.Identity) error
		have vendor.Vendor
		want string
	}{
		"archive twice": {func(s *Service, c identity.Identity) error {
			_, err := s.Archive(context.Background(), c, rowID, 4)
			return err
		}, archived, "RECORD_ALREADY_ARCHIVED"},
		"restore of a live": {func(s *Service, c identity.Identity) error {
			_, err := s.Restore(context.Background(), c, rowID, 4)
			return err
		}, row(), "RECORD_NOT_ARCHIVED"},
		"archive on a stale": {func(s *Service, c identity.Identity) error {
			_, err := s.Archive(context.Background(), c, rowID, 3)
			return err
		}, row(), "OPTIMISTIC_LOCK_CONFLICT"},
		"restore on a stale": {func(s *Service, c identity.Identity) error {
			_, err := s.Restore(context.Background(), c, rowID, 3)
			return err
		}, archived, "OPTIMISTIC_LOCK_CONFLICT"},
		"the version first": {func(s *Service, c identity.Identity) error {
			_, err := s.Archive(context.Background(), c, rowID, 3)
			return err
		}, archived, "OPTIMISTIC_LOCK_CONFLICT"},
		"restore by a non-pc": {func(s *Service, c identity.Identity) error {
			_, err := s.Restore(context.Background(), bdUser, rowID, 4)
			return err
		}, archived, "ROLE_INSUFFICIENT"},
	}
	for name, c := range cases {
		f := newFix(t)
		f.departments()
		if c.want != "ROLE_INSUFFICIENT" {
			f.stored(c.have)
		}

		err := c.do(f.svc, procurementUser)

		assert.Equal(t, c.want, codeOf(t, err), name)
		assert.NotContains(t, f.order, "begin", name)
	}
}

func TestArchiveRaceLostAtTheLockIsRefusedByState(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.stored(row())
	f.locked(row(func(v *vendor.Vendor) { v.ArchivedAt = &older; v.RecordVersion = 4 }))

	_, err := f.svc.Archive(context.Background(), procurementUser, rowID, 4)

	assert.Equal(t, "RECORD_ALREADY_ARCHIVED", codeOf(t, err))
}

func TestNewGivesEachVendorItsOwnId(t *testing.T) {
	s := New(Deps{})

	assert.NotEqual(t, s.newID(), s.newID())
}
