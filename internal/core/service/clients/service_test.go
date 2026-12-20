package clients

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
	deptCon  = uuid.MustParse("00000000-0000-7000-8000-0000000000d3")
	sys      = access.SystemDepartments{TenderBD: deptBD, Procurement: deptProc, Contracts: deptCon}

	// The service cuts a time to the microseconds the database keeps.
	now   = time.Date(2030, 5, 6, 7, 8, 9, 123456789, time.UTC)
	stamp = now.Truncate(time.Microsecond)
	older = time.Date(2029, 1, 2, 3, 4, 5, 0, time.UTC)

	bdUser          = member(deptBD)
	contractsUser   = member(deptCon)
	procurementUser = member(deptProc)
	tenderAdmin     = identity.Identity{TenantID: tenant, UserID: actor, Roles: []string{identity.RoleTenderAdmin}}
	tenantAdmin     = identity.Identity{TenantID: tenant, UserID: actor, Roles: []string{identity.RoleTenantAdmin}}
	key             = &write.Key{Value: "key-0001", Fingerprint: "fp-1"}
)

func member(dept uuid.UUID) identity.Identity {
	return identity.Identity{TenantID: tenant, UserID: actor, Departments: map[uuid.UUID]identity.Level{dept: identity.LevelPreparator}}
}

type fixedClock struct{}

func (fixedClock) Now() time.Time { return now }

// fakeCrypto seals under the table and row id it is given and opens only under the same, so a test sees that the
// object is bound to its row (LLD §6.2 item 2). Every call is recorded in the order of the fixture.
type fakeCrypto struct {
	order                                       *[]string
	encryptErr, decryptErr, hashErr, versionErr error
	encrypted, hashed                           []string
}

func (c *fakeCrypto) Encrypt(_ context.Context, tenantID uuid.UUID, table string, id uuid.UUID, plaintext []byte) (string, error) {
	*c.order = append(*c.order, "encrypt")
	if c.encryptErr != nil {
		return "", c.encryptErr
	}
	if tenantID != tenant {
		return "", errors.New("another tenant's key")
	}
	c.encrypted = append(c.encrypted, string(plaintext))
	return fmt.Sprintf("ct|%s|%s|%s", table, id, plaintext), nil
}

func (c *fakeCrypto) Decrypt(_ context.Context, tenantID uuid.UUID, items []port.Protected) ([][]byte, error) {
	*c.order = append(*c.order, "decrypt")
	if c.decryptErr != nil {
		return nil, c.decryptErr
	}
	out := make([][]byte, len(items))
	for i, it := range items {
		prefix := fmt.Sprintf("ct|%s|%s|", it.Table, it.RowID)
		if tenantID != tenant || !strings.HasPrefix(it.Ciphertext, prefix) {
			return nil, errors.New("the context does not match the ciphertext")
		}
		out[i] = []byte(strings.TrimPrefix(it.Ciphertext, prefix))
	}
	return out, nil
}

func (c *fakeCrypto) Hash(_ context.Context, _ uuid.UUID, keyVersion int, value string) (string, error) {
	*c.order = append(*c.order, "hash")
	if c.hashErr != nil {
		return "", c.hashErr
	}
	c.hashed = append(c.hashed, value)
	return fmt.Sprintf("v%d:h(%s)", keyVersion, value), nil
}

func (c *fakeCrypto) LatestKeyVersion(context.Context, uuid.UUID) (int, error) {
	*c.order = append(*c.order, "key-version")
	return 3, c.versionErr
}

type fix struct {
	t        *testing.T
	order    []string
	tx       *mocks.MockTransactor
	keys     *mocks.MockIdempotencyStore
	store    *mocks.MockClientStore
	contacts *mocks.MockContactLookup
	epoch    *mocks.MockRestoreEpoch
	outbox   *mocks.MockOutbox
	audit    *mocks.MockAuditTrail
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
		t: t, tx: mocks.NewMockTransactor(ctrl), keys: mocks.NewMockIdempotencyStore(ctrl), store: mocks.NewMockClientStore(ctrl),
		contacts: mocks.NewMockContactLookup(ctrl), epoch: mocks.NewMockRestoreEpoch(ctrl), outbox: mocks.NewMockOutbox(ctrl),
		audit: mocks.NewMockAuditTrail(ctrl), depts: mocks.NewMockDepartments(ctrl),
	}
	f.crypto = &fakeCrypto{order: &f.order}
	f.svc = New(Deps{
		Run: write.NewRunner(f.tx, f.keys, fixedClock{}), Store: f.store, Contacts: f.contacts, Epoch: f.epoch, Outbox: f.outbox,
		Audit: f.audit, Crypto: f.crypto, Departments: f.depts, Clock: fixedClock{},
	})
	f.svc.newID = func() uuid.UUID { return rowID }
	return f
}

func (f *fix) mark(step string) { f.order = append(f.order, step) }

// departments lets the Catalog answer once.
func (f *fix) departments() {
	f.depts.EXPECT().Resolve(gomock.Any(), tenant).Return(sys, nil)
}

// transaction runs the effect of one transaction, with its begin and end in the order.
func (f *fix) transaction() {
	f.tx.EXPECT().RunInTx(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
		f.mark("begin")
		defer f.mark("end")
		return fn(ctx)
	})
}

// keyed makes the idempotency store find no row and accept the completed one.
func (f *fix) keyed(result idempotency.Result) {
	f.keys.EXPECT().Find(gomock.Any(), tenant, key.Value).Return(nil, nil)
	f.keys.EXPECT().InsertCompleted(gomock.Any(), tenant, key.Value, key.Fingerprint, result).Return(nil, nil)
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

func (f *fix) stored(c client.Client) *gomock.Call {
	return f.store.EXPECT().Get(gomock.Any(), tenant, c.ID).Return(c, nil)
}

func (f *fix) locked(c client.Client) {
	f.store.EXPECT().Lock(gomock.Any(), tenant, c.ID).Return(c, nil)
}

// updated keeps the client the store is asked to write.
func (f *fix) updated(got *client.Client) {
	f.store.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, c client.Client) error {
		f.mark("update")
		*got = c
		return nil
	})
}

func body(t *testing.T, s string) client.Fields {
	t.Helper()
	var fields client.Fields
	require.NoError(t, json.Unmarshal([]byte(s), &fields))
	return fields
}

func text(s string) *string { return &s }

// sealed is the ciphertext the fake key service gives an object of the row.
func sealed(p client.Protected) string {
	raw, _ := json.Marshal(p)
	return fmt.Sprintf("ct|%s|%s|%s", client.Table, rowID, raw)
}

var held = client.Protected{
	Contacts:                []client.Contact{{Name: "Ann", Email: "Ann@Acme.example", Phone: "123"}},
	CorrespondenceAddresses: []string{"1 High Street"},
}

func row(mods ...func(*client.Client)) client.Client {
	c := client.Client{
		ID: rowID, TenantID: tenant, Name: "Acme", Kind: client.KindOwner, Sector: text("energy"), RecordVersion: 4,
		Ciphertext: sealed(held), CreatedAt: older, UpdatedAt: older,
	}
	for _, m := range mods {
		m(&c)
	}
	return c
}

func codeOf(t *testing.T, err error) string {
	t.Helper()
	e, ok := errcode.As(err)
	require.True(t, ok, "%v is not a catalogue error", err)
	return e.Code.Name()
}

// valid checks every event against the schema the service registers for it.
func (f *fix) valid() {
	f.t.Helper()
	defs, err := eventbus.Definitions([]string{client.EventChanged})
	require.NoError(f.t, err)
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(defs[client.EventChanged]))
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

func TestCreateWritesTheClientItsHashesItsEventAndItsAuditEntryInOneTransactionAfterEncrypting(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.transaction()
	f.keyed(idempotency.Result{Status: 201, ID: rowID})
	var inserted client.Client
	f.store.EXPECT().Insert(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, c client.Client) error {
		f.mark("insert")
		inserted = c
		return nil
	})
	f.contacts.EXPECT().Replace(gomock.Any(), tenant, port.KindClient, rowID, []string{"v3:h(ann@acme.example)", "v3:h(bob@acme.example)"}).
		DoAndReturn(func(context.Context, uuid.UUID, string, uuid.UUID, []string) error { f.mark("replace"); return nil })
	f.recorded()

	res, err := f.svc.Create(context.Background(), bdUser, key, body(t, `{"name":"Acme","kind":"owner","sector":"energy","packaging_rules":{"max_file_bytes":2097152},
		"contacts":[{"name":"Ann","email":"Ann@Acme.example"},{"name":"Bob","email":" bob@acme.example"}],"correspondence_addresses":["1 High Street"]}`))

	require.NoError(t, err)
	assert.Equal(t, []string{"encrypt", "key-version", "hash", "hash", "begin", "insert", "replace", "event", "audit", "end"}, f.order,
		"the key service is called before the transaction begins, never inside it")
	assert.Equal(t, []string{"ann@acme.example", "bob@acme.example"}, f.crypto.hashed, "the hash is of the trimmed, lower-cased address")
	require.Len(t, f.crypto.encrypted, 1)
	assert.JSONEq(t, `{"contacts":[{"name":"Ann","email":"Ann@Acme.example"},{"name":"Bob","email":" bob@acme.example"}],"correspondence_addresses":["1 High Street"]}`, f.crypto.encrypted[0])
	assert.Equal(t, client.Client{
		ID: rowID, TenantID: tenant, Name: "Acme", Kind: client.KindOwner, Sector: text("energy"), PackagingRules: json.RawMessage(`{"max_file_bytes":2097152}`),
		Ciphertext: inserted.Ciphertext, RecordVersion: 1, CreatedAt: stamp, UpdatedAt: stamp,
	}, inserted)
	assert.True(t, strings.HasPrefix(inserted.Ciphertext, "ct|client|"+rowID.String()+"|"), "bound to the table and the row id")
	assert.Equal(t, inserted, res.Client)
	require.NotNil(t, res.Protected)
	assert.Len(t, res.Protected.Contacts, 2)
	assert.False(t, res.Replayed)

	require.Len(t, f.events, 1)
	assert.Equal(t, port.Event{Type: "CompanyClientChanged", TenantID: tenant, Subject: rowID.String(), Payload: client.Payload(inserted, 7)}, f.events[0])
	require.Len(t, f.entries, 1)
	e := f.entries[0]
	assert.Equal(t, "client.created", e.Action)
	assert.Equal(t, actor, e.ActorID)
	assert.Equal(t, "client", e.TargetKind)
	assert.Equal(t, rowID.String(), e.TargetID)
	assert.Equal(t, []string{rowID.String(), "7", "1"}, e.KeyParts, "the key derives from the record, the epoch and the version")
	assert.Equal(t, stamp, e.OccurredAt)
	assert.Equal(t, []string{"name", "kind", "sector", "packaging_rules", "contacts", "correspondence_addresses"}, e.Metadata["fields"])
	assert.NotContains(t, e.Metadata["hashes"], "contacts", "an encrypted field is named and never hashed")
	f.valid()
}

func TestCreateWithoutContactsOrAddressesSealsNothingAndWritesNoLookup(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.transaction()
	f.keyed(idempotency.Result{Status: 201, ID: rowID})
	var inserted client.Client
	f.store.EXPECT().Insert(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, c client.Client) error { inserted = c; return nil })
	f.recorded()

	res, err := f.svc.Create(context.Background(), bdUser, key, body(t, `{"name":"Plain","kind":"consultant"}`))

	require.NoError(t, err)
	assert.Empty(t, inserted.Ciphertext)
	assert.Nil(t, inserted.Sector)
	assert.Empty(t, f.crypto.encrypted)
	assert.NotContains(t, f.order, "encrypt")
	assert.NotContains(t, f.order, "key-version")
	require.NotNil(t, res.Protected, "a maintainer sees the contacts, and there are none")
	assert.True(t, res.Protected.Empty())
}

func TestCreateByTheTenderAdminNeedsNoDepartmentRead(t *testing.T) {
	f := newFix(t)
	f.transaction()
	f.keyed(idempotency.Result{Status: 201, ID: rowID})
	f.store.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil)
	f.recorded()

	_, err := f.svc.Create(context.Background(), tenderAdmin, key, body(t, `{"name":"Acme","kind":"owner"}`))

	require.NoError(t, err)
}

func TestCreateRefusalsLeaveNothingCalledButTheCatalog(t *testing.T) {
	cases := []struct {
		name   string
		caller identity.Identity
		body   string
		prep   func(f *fix)
		code   string
	}{
		{"a Contracts user may read clients and not create one", contractsUser, `{"name":"A","kind":"owner"}`, func(f *fix) { f.departments() }, "ROLE_INSUFFICIENT"},
		{"a Procurement user", procurementUser, `{"name":"A","kind":"owner"}`, func(f *fix) { f.departments() }, "ROLE_INSUFFICIENT"},
		{"a Tenant Admin alone", tenantAdmin, `{"name":"A","kind":"owner"}`, func(f *fix) { f.departments() }, "ROLE_INSUFFICIENT"},
		{"a member of no department", identity.Identity{TenantID: tenant, UserID: actor}, `{"name":"A","kind":"owner"}`, func(f *fix) { f.departments() }, "ROLE_INSUFFICIENT"},
		{"the Catalog down", bdUser, `{"name":"A","kind":"owner"}`, func(f *fix) {
			f.depts.EXPECT().Resolve(gomock.Any(), tenant).Return(access.SystemDepartments{}, errcode.New(errcode.DepartmentsUnavailable, ""))
		}, "DEPARTMENTS_UNAVAILABLE"},
		{"a rule set outside the schema", bdUser, `{"name":"A","kind":"owner","packaging_rules":{"colour":"red"}}`, func(f *fix) { f.departments() }, "PACKAGING_RULES_INVALID"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFix(t)
			c.prep(f)

			_, err := f.svc.Create(context.Background(), c.caller, key, body(t, c.body))

			assert.Equal(t, c.code, codeOf(t, err))
			assert.Empty(t, f.order, "no key service call and no transaction")
		})
	}
}

func TestCreateStopsBeforeTheTransactionWhenTheKeyServiceFails(t *testing.T) {
	cases := map[string]func(c *fakeCrypto){
		"encrypting":      func(c *fakeCrypto) { c.encryptErr = errcode.New(errcode.EncryptionUnavailable, "") },
		"the key version": func(c *fakeCrypto) { c.versionErr = errcode.New(errcode.EncryptionUnavailable, "") },
		"hashing":         func(c *fakeCrypto) { c.hashErr = errcode.New(errcode.EncryptionUnavailable, "") },
	}
	for name, fail := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFix(t)
			f.departments()
			fail(f.crypto)

			_, err := f.svc.Create(context.Background(), bdUser, key, body(t, `{"name":"A","kind":"owner","contacts":[{"name":"Ann","email":"a@x.org"}]}`))

			assert.Equal(t, "ENCRYPTION_UNAVAILABLE", codeOf(t, err))
			assert.NotContains(t, f.order, "begin", "nothing is written")
		})
	}
}

func TestCreateReturnsTheFailureOfAnyStepOfTheTransaction(t *testing.T) {
	boom := errors.New("boom")
	steps := []string{"insert", "replace", "epoch", "event", "audit", "key"}
	for i, failing := range steps {
		t.Run(failing, func(t *testing.T) {
			f := newFix(t)
			f.departments()
			// A taken name under a key is tried once more, because it may be the first request of the same key.
			runs := 1
			if i == 0 {
				runs = 2
			}
			for range runs {
				f.transaction()
			}
			f.keys.EXPECT().Find(gomock.Any(), tenant, key.Value).Return(nil, nil).Times(runs)
			result := func(step int, err error) error {
				if i == step {
					return err
				}
				return nil
			}
			f.store.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(result(0, errcode.New(errcode.ClientNameTaken, ""))).Times(runs)
			if i > 0 {
				f.contacts.EXPECT().Replace(gomock.Any(), tenant, port.KindClient, rowID, gomock.Any()).Return(result(1, boom))
			}
			if i > 1 {
				f.epoch.EXPECT().Current(gomock.Any()).Return(int64(7), result(2, boom))
			}
			if i > 2 {
				f.outbox.EXPECT().Enqueue(gomock.Any(), gomock.Any()).Return(result(3, boom))
			}
			if i > 3 {
				f.audit.EXPECT().Record(gomock.Any(), gomock.Any()).Return(result(4, boom))
			}
			if i > 4 {
				f.keys.EXPECT().InsertCompleted(gomock.Any(), tenant, key.Value, key.Fingerprint, gomock.Any()).Return(nil, boom)
			}

			_, err := f.svc.Create(context.Background(), bdUser, key, body(t, `{"name":"A","kind":"owner","contacts":[{"name":"Ann","email":"a@x.org"}]}`))

			require.Error(t, err)
			if i == 0 {
				assert.Equal(t, "CLIENT_NAME_TAKEN", codeOf(t, err))
			} else {
				assert.ErrorIs(t, err, boom)
			}
		})
	}
}

func TestCreateRepeatAnswersTheRecordAsItStandsNow(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.transaction()
	f.keys.EXPECT().Find(gomock.Any(), tenant, key.Value).
		Return(&idempotency.Record{Fingerprint: key.Fingerprint, Result: &idempotency.Result{Status: 201, ID: rowID}}, nil)
	f.stored(row(func(c *client.Client) { c.Name = "Renamed since"; c.RecordVersion = 9 }))

	res, err := f.svc.Create(context.Background(), bdUser, key, body(t, `{"name":"Acme","kind":"owner"}`))

	require.NoError(t, err)
	assert.True(t, res.Replayed)
	assert.Equal(t, "Renamed since", res.Client.Name)
	assert.EqualValues(t, 9, res.Client.RecordVersion)
	require.NotNil(t, res.Protected)
	assert.Equal(t, "Ann", res.Protected.Contacts[0].Name)
}

func TestCreateRepeatedWhileTheFirstRunsMeetsItsNameAndThenReplaysItsKey(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.transaction()
	f.transaction()
	gomock.InOrder(
		f.keys.EXPECT().Find(gomock.Any(), tenant, key.Value).Return(nil, nil),
		f.keys.EXPECT().Find(gomock.Any(), tenant, key.Value).
			Return(&idempotency.Record{Fingerprint: key.Fingerprint, Result: &idempotency.Result{Status: 201, ID: rowID}}, nil),
	)
	f.store.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(errcode.New(errcode.ClientNameTaken, ""))
	f.stored(row())

	res, err := f.svc.Create(context.Background(), bdUser, key, body(t, `{"name":"Acme","kind":"owner"}`))

	require.NoError(t, err)
	assert.True(t, res.Replayed)
	assert.Equal(t, rowID, res.Client.ID)
}

func TestCreateWithNoKeyAnswersATakenNameAtOnce(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.transaction()
	f.store.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(errcode.New(errcode.ClientNameTaken, ""))

	_, err := f.svc.Create(context.Background(), bdUser, nil, body(t, `{"name":"Acme","kind":"owner"}`))

	assert.Equal(t, "CLIENT_NAME_TAKEN", codeOf(t, err))
}

func TestCreateWithAKeyOfAnotherRequestIsRefused(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.transaction()
	f.keys.EXPECT().Find(gomock.Any(), tenant, key.Value).Return(&idempotency.Record{Fingerprint: "another"}, nil)

	_, err := f.svc.Create(context.Background(), bdUser, key, body(t, `{"name":"Acme","kind":"owner"}`))

	assert.Equal(t, "IDEMPOTENCY_KEY_REUSED", codeOf(t, err))
}

func TestGetShowsContactsOnlyToThoseWhoReadThem(t *testing.T) {
	cases := []struct {
		name     string
		caller   identity.Identity
		resolve  bool
		contacts bool
	}{
		{"a Tender/BD user", bdUser, true, true},
		{"a Contracts user", contractsUser, true, true},
		{"a Tender Admin, with no department read", tenderAdmin, false, true},
		{"a Tenant Admin, with no department read", tenantAdmin, false, true},
		{"a Procurement user", procurementUser, true, false},
		{"a member of no department", identity.Identity{TenantID: tenant, UserID: actor}, true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFix(t)
			f.stored(row())
			if c.resolve {
				f.departments()
			}

			res, err := f.svc.Get(context.Background(), c.caller, rowID)

			require.NoError(t, err)
			assert.Equal(t, "Acme", res.Client.Name)
			if !c.contacts {
				assert.Nil(t, res.Protected)
				assert.NotContains(t, f.order, "decrypt", "nothing is decrypted for a caller who does not see it")
				return
			}
			require.NotNil(t, res.Protected)
			assert.Equal(t, held, *res.Protected)
		})
	}
}

func TestGetOfAClientWithNoEncryptedObjectShowsEmptyContactsToAReader(t *testing.T) {
	f := newFix(t)
	f.stored(row(func(c *client.Client) { c.Ciphertext = "" }))

	res, err := f.svc.Get(context.Background(), tenderAdmin, rowID)

	require.NoError(t, err)
	require.NotNil(t, res.Protected)
	assert.True(t, res.Protected.Empty())
	assert.Empty(t, f.order)
}

func TestGetFailures(t *testing.T) {
	t.Run("no such client", func(t *testing.T) {
		f := newFix(t)
		f.store.EXPECT().Get(gomock.Any(), tenant, rowID).Return(client.Client{}, errcode.New(errcode.ClientNotFound, ""))

		_, err := f.svc.Get(context.Background(), tenderAdmin, rowID)

		assert.Equal(t, "CLIENT_NOT_FOUND", codeOf(t, err))
	})
	t.Run("the Catalog down decides who sees contacts", func(t *testing.T) {
		f := newFix(t)
		f.stored(row())
		f.depts.EXPECT().Resolve(gomock.Any(), tenant).Return(access.SystemDepartments{}, errcode.New(errcode.DepartmentsUnavailable, ""))

		_, err := f.svc.Get(context.Background(), bdUser, rowID)

		assert.Equal(t, "DEPARTMENTS_UNAVAILABLE", codeOf(t, err))
	})
	t.Run("the key service down for a reader", func(t *testing.T) {
		f := newFix(t)
		f.stored(row())
		f.crypto.decryptErr = errcode.New(errcode.EncryptionUnavailable, "")

		_, err := f.svc.Get(context.Background(), tenderAdmin, rowID)

		assert.Equal(t, "ENCRYPTION_UNAVAILABLE", codeOf(t, err))
	})
	t.Run("the key service down for a member who sees no contacts", func(t *testing.T) {
		f := newFix(t)
		f.stored(row())
		f.departments()
		f.crypto.decryptErr = errcode.New(errcode.EncryptionUnavailable, "")

		res, err := f.svc.Get(context.Background(), procurementUser, rowID)

		require.NoError(t, err, "a read that decrypts nothing still answers (LLD §7.3)")
		assert.Equal(t, "Acme", res.Client.Name)
	})
	t.Run("an object that does not decode", func(t *testing.T) {
		f := newFix(t)
		f.stored(row(func(c *client.Client) { c.Ciphertext = fmt.Sprintf("ct|client|%s|not json", rowID) }))

		_, err := f.svc.Get(context.Background(), tenderAdmin, rowID)

		assert.Equal(t, "INTERNAL_ERROR", codeOf(t, err))
	})
}

func TestListPagesByNameAndNeverTouchesDepartmentsOrTheKeyService(t *testing.T) {
	a, b, c := row(func(c *client.Client) { c.Name = "A" }), row(func(c *client.Client) { c.Name = "B" }), row(func(c *client.Client) { c.Name = "C" })
	entries := []client.Entry{{Client: a, NameKey: "a"}, {Client: b, NameKey: "b"}, {Client: c, NameKey: "c"}}
	f := newFix(t)
	q := client.ListQuery{Limit: 2}
	f.store.EXPECT().List(gomock.Any(), tenant, q).Return(entries, nil)
	f.store.EXPECT().List(gomock.Any(), tenant, q).Return(entries[:2], nil)

	page, err := f.svc.List(context.Background(), procurementUser, q)
	require.NoError(t, err)
	assert.Equal(t, []client.Client{a, b}, page.Items)
	assert.Equal(t, &client.Position{NameKey: "b", ID: rowID}, page.Next)

	last, err := f.svc.List(context.Background(), procurementUser, q)
	require.NoError(t, err)
	assert.Len(t, last.Items, 2)
	assert.Nil(t, last.Next, "no page follows")
	assert.Empty(t, f.order)
}

func TestListReturnsTheStoreFailure(t *testing.T) {
	f := newFix(t)
	f.store.EXPECT().List(gomock.Any(), tenant, gomock.Any()).Return(nil, assert.AnError)

	_, err := f.svc.List(context.Background(), bdUser, client.ListQuery{Limit: 5})

	assert.ErrorIs(t, err, assert.AnError)
}

func TestUpdateOfAClearFieldRaisesTheVersionAndTouchesNoContact(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.stored(row())
	f.locked(row())
	f.transaction()
	f.keys.EXPECT().Find(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
	var written client.Client
	f.updated(&written)
	f.recorded()

	res, err := f.svc.Update(context.Background(), bdUser, rowID, 4, body(t, `{"record_version":4,"name":"Acme Ltd","sector":null,"region":"north"}`))

	require.NoError(t, err)
	assert.Equal(t, []string{"decrypt", "begin", "update", "event", "audit", "end"}, f.order, "the contacts are opened before the transaction, and no lookup is rewritten")
	assert.Equal(t, "Acme Ltd", written.Name)
	assert.Nil(t, written.Sector)
	assert.Equal(t, "north", *written.Region)
	assert.EqualValues(t, 5, written.RecordVersion)
	assert.Equal(t, stamp, written.UpdatedAt)
	assert.Equal(t, older, written.CreatedAt)
	assert.Equal(t, sealed(held), written.Ciphertext, "the object is kept as it was")
	assert.Equal(t, written, res.Client)
	assert.Equal(t, held, *res.Protected)
	e := f.entries[0]
	assert.Equal(t, "client.updated", e.Action)
	assert.Equal(t, []string{rowID.String(), "7", "5"}, e.KeyParts)
	assert.Equal(t, []string{"name", "sector", "region"}, e.Metadata["fields"])
	f.valid()
	assert.EqualValues(t, 5, f.events[0].Payload.(client.ChangedPayload).RecordVersion)
}

func TestUpdateOfContactsEncryptsHashesAndRewritesTheLookup(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.stored(row())
	f.locked(row())
	f.transaction()
	var written client.Client
	f.updated(&written)
	f.contacts.EXPECT().Replace(gomock.Any(), tenant, port.KindClient, rowID, []string{"v3:h(bob@acme.example)"}).Return(nil)
	f.recorded()

	res, err := f.svc.Update(context.Background(), bdUser, rowID, 4, body(t, `{"record_version":4,"contacts":[{"name":"Bob","email":"BOB@acme.example"}]}`))

	require.NoError(t, err)
	want := client.Protected{Contacts: []client.Contact{{Name: "Bob", Email: "BOB@acme.example"}}, CorrespondenceAddresses: held.CorrespondenceAddresses}
	assert.Equal(t, sealed(want), written.Ciphertext, "the whole object is sealed again, the addresses kept")
	assert.Equal(t, want, *res.Protected)
	assert.Equal(t, []string{"contacts"}, f.entries[0].Metadata["fields"])
	assert.Equal(t, []string{"decrypt", "encrypt", "key-version", "hash", "begin", "update", "event", "audit", "end"}, f.order[:9])
}

func TestUpdateOfAddressesSealsAgainAndLeavesTheLookup(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.stored(row())
	f.locked(row())
	f.transaction()
	var written client.Client
	f.updated(&written)
	f.recorded()

	_, err := f.svc.Update(context.Background(), bdUser, rowID, 4, body(t, `{"record_version":4,"correspondence_addresses":[]}`))

	require.NoError(t, err)
	assert.Equal(t, sealed(client.Protected{Contacts: held.Contacts, CorrespondenceAddresses: []string{}}), written.Ciphertext)
	assert.Equal(t, []string{"correspondence_addresses"}, f.entries[0].Metadata["fields"])
	assert.NotContains(t, f.order, "hash")
}

func TestUpdateRemovingEveryContactAndAddressClearsTheObjectAndTheLookup(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.stored(row())
	f.locked(row())
	f.transaction()
	var written client.Client
	f.updated(&written)
	f.contacts.EXPECT().Replace(gomock.Any(), tenant, port.KindClient, rowID, []string{}).Return(nil)
	f.recorded()

	_, err := f.svc.Update(context.Background(), bdUser, rowID, 4, body(t, `{"record_version":4,"contacts":[],"correspondence_addresses":[]}`))

	require.NoError(t, err)
	assert.Empty(t, written.Ciphertext, "no object is kept when none is held")
	assert.Equal(t, []string{"contacts", "correspondence_addresses"}, f.entries[0].Metadata["fields"])
}

func TestUpdateThatChangesNothingWritesNothing(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.stored(row())

	res, err := f.svc.Update(context.Background(), bdUser, rowID, 4, body(t, `{"record_version":4,"name":"Acme","sector":"energy","contacts":[{"name":"Ann","email":"Ann@Acme.example","phone":"123"}]}`))

	require.NoError(t, err)
	assert.EqualValues(t, 4, res.Client.RecordVersion, "the version does not move")
	assert.Equal(t, held, *res.Protected)
	assert.NotContains(t, f.order, "begin", "no transaction, no event, no audit entry")
}

func TestUpdateRefusals(t *testing.T) {
	cases := []struct {
		name    string
		prep    func(f *fix)
		body    string
		version int64
		caller  identity.Identity
		code    string
		with    int64
	}{
		{"a stale version names the current one", func(f *fix) { f.departments(); f.stored(row()) }, `{"name":"X"}`, 3, bdUser, "OPTIMISTIC_LOCK_CONFLICT", 4},
		{"no such client", func(f *fix) {
			f.departments()
			f.store.EXPECT().Get(gomock.Any(), tenant, rowID).Return(client.Client{}, errcode.New(errcode.ClientNotFound, ""))
		}, `{"name":"X"}`, 4, bdUser, "CLIENT_NOT_FOUND", 0},
		{"a rule set outside the schema", func(f *fix) { f.departments(); f.stored(row()) }, `{"packaging_rules":{"x":1}}`, 4, bdUser, "PACKAGING_RULES_INVALID", 0},
		{"a key service that cannot open the contacts", func(f *fix) {
			f.departments()
			f.stored(row())
			f.crypto.decryptErr = errcode.New(errcode.EncryptionUnavailable, "")
		}, `{"name":"X"}`, 4, bdUser, "ENCRYPTION_UNAVAILABLE", 0},
		{"a key service that cannot seal", func(f *fix) {
			f.departments()
			f.stored(row())
			f.crypto.encryptErr = errcode.New(errcode.EncryptionUnavailable, "")
		}, `{"correspondence_addresses":["x"]}`, 4, bdUser, "ENCRYPTION_UNAVAILABLE", 0},
		{"a name another client holds", func(f *fix) {
			f.departments()
			f.stored(row())
			f.locked(row())
			f.transaction()
			f.store.EXPECT().Update(gomock.Any(), gomock.Any()).Return(errcode.New(errcode.ClientNameTaken, ""))
		}, `{"name":"Taken"}`, 4, bdUser, "CLIENT_NAME_TAKEN", 0},
		{"another edit that won the lock first", func(f *fix) {
			f.departments()
			f.stored(row())
			f.locked(row(func(c *client.Client) { c.RecordVersion = 5 }))
			f.transaction()
		}, `{"name":"X"}`, 4, bdUser, "OPTIMISTIC_LOCK_CONFLICT", 5},
		{"a client deleted between the read and the lock", func(f *fix) {
			f.departments()
			f.stored(row())
			f.store.EXPECT().Lock(gomock.Any(), tenant, rowID).Return(client.Client{}, errcode.New(errcode.ClientNotFound, ""))
			f.transaction()
		}, `{"name":"X"}`, 4, bdUser, "CLIENT_NOT_FOUND", 0},
		{"a Contracts user", func(f *fix) { f.departments() }, `{"name":"X"}`, 4, contractsUser, "ROLE_INSUFFICIENT", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFix(t)
			c.prep(f)

			_, err := f.svc.Update(context.Background(), c.caller, rowID, c.version, body(t, c.body))

			assert.Equal(t, c.code, codeOf(t, err))
			if c.with != 0 {
				e, _ := errcode.As(err)
				assert.EqualValues(t, c.with, e.Extensions["current_record_version"])
			}
			assert.NotContains(t, f.order, "event")
		})
	}
}

func TestArchiveStampsTheClientAndRestoreClearsIt(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.stored(row())
	f.locked(row())
	f.transaction()
	var archived client.Client
	f.updated(&archived)
	f.recorded()

	res, err := f.svc.Archive(context.Background(), bdUser, rowID, 4)

	require.NoError(t, err)
	require.NotNil(t, archived.ArchivedAt)
	assert.Equal(t, stamp, *archived.ArchivedAt)
	assert.EqualValues(t, 5, archived.RecordVersion)
	assert.Equal(t, archived, res.Client)
	assert.Equal(t, held, *res.Protected, "the answer is shaped as a read is, contacts included")
	assert.Equal(t, "client.archived", f.entries[0].Action)
	assert.Equal(t, []string{"archived_at"}, f.entries[0].Metadata["fields"])
	assert.Equal(t, []string{"decrypt", "begin", "update", "event", "audit", "end"}, f.order)
	f.valid()
	assert.Equal(t, &stamp, f.events[0].Payload.(client.ChangedPayload).ArchivedAt)

	g := newFix(t)
	g.departments()
	g.stored(row(func(c *client.Client) { c.ArchivedAt = &older }))
	g.locked(row(func(c *client.Client) { c.ArchivedAt = &older }))
	g.transaction()
	var restored client.Client
	g.updated(&restored)
	g.recorded()

	_, err = g.svc.Restore(context.Background(), bdUser, rowID, 4)

	require.NoError(t, err)
	assert.Nil(t, restored.ArchivedAt)
	assert.EqualValues(t, 5, restored.RecordVersion)
	assert.Equal(t, "client.restored", g.entries[0].Action)
	g.valid()
	assert.Nil(t, g.events[0].Payload.(client.ChangedPayload).ArchivedAt)
}

func TestArchiveAndRestoreRefusals(t *testing.T) {
	archived := func(c *client.Client) { c.ArchivedAt = &older }
	cases := []struct {
		name string
		run  func(s *Service) error
		prep func(f *fix)
		code string
	}{
		{"archiving an archived client", func(s *Service) error { _, err := s.Archive(context.Background(), bdUser, rowID, 4); return err },
			func(f *fix) { f.stored(row(archived)) }, "RECORD_ALREADY_ARCHIVED"},
		{"restoring an active client", func(s *Service) error { _, err := s.Restore(context.Background(), bdUser, rowID, 4); return err },
			func(f *fix) { f.stored(row()) }, "RECORD_NOT_ARCHIVED"},
		{"a stale version comes before the state", func(s *Service) error { _, err := s.Archive(context.Background(), bdUser, rowID, 2); return err },
			func(f *fix) { f.stored(row(archived)) }, "OPTIMISTIC_LOCK_CONFLICT"},
		{"no such client", func(s *Service) error { _, err := s.Archive(context.Background(), bdUser, rowID, 4); return err },
			func(f *fix) {
				f.store.EXPECT().Get(gomock.Any(), tenant, rowID).Return(client.Client{}, errcode.New(errcode.ClientNotFound, ""))
			}, "CLIENT_NOT_FOUND"},
		{"another request archived it between the read and the lock", func(s *Service) error { _, err := s.Archive(context.Background(), bdUser, rowID, 4); return err },
			func(f *fix) {
				f.stored(row())
				f.locked(row(archived, func(c *client.Client) { c.RecordVersion = 4 }))
				f.transaction()
			}, "RECORD_ALREADY_ARCHIVED"},
		{"the key service cannot open the contacts", func(s *Service) error { _, err := s.Restore(context.Background(), bdUser, rowID, 4); return err },
			func(f *fix) {
				f.stored(row(archived))
				f.crypto.decryptErr = errcode.New(errcode.EncryptionUnavailable, "")
			}, "ENCRYPTION_UNAVAILABLE"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFix(t)
			f.departments()
			c.prep(f)

			err := c.run(f.svc)

			assert.Equal(t, c.code, codeOf(t, err))
			assert.NotContains(t, f.order, "event")
		})
	}
}

func TestArchiveAndRestoreFailWithNothingChangedWhenTheCatalogOrTheKeyServiceIsDown(t *testing.T) {
	archived := func(c *client.Client) { c.ArchivedAt = &older }
	run := map[string]func(s *Service) error{
		"archive": func(s *Service) error { _, err := s.Archive(context.Background(), bdUser, rowID, 4); return err },
		"restore": func(s *Service) error { _, err := s.Restore(context.Background(), bdUser, rowID, 4); return err },
	}
	for name, call := range run {
		t.Run(name+" with the Catalog down", func(t *testing.T) {
			f := newFix(t)
			f.depts.EXPECT().Resolve(gomock.Any(), tenant).Return(access.SystemDepartments{}, errcode.New(errcode.DepartmentsUnavailable, ""))

			assert.Equal(t, "DEPARTMENTS_UNAVAILABLE", codeOf(t, call(f.svc)))
			assert.Empty(t, f.order)
		})
		t.Run(name+" with the contacts undecryptable", func(t *testing.T) {
			f := newFix(t)
			f.departments()
			if name == "archive" {
				f.stored(row())
			} else {
				f.stored(row(archived))
			}
			f.crypto.decryptErr = errcode.New(errcode.EncryptionUnavailable, "")

			assert.Equal(t, "ENCRYPTION_UNAVAILABLE", codeOf(t, call(f.svc)))
			assert.Equal(t, []string{"decrypt"}, f.order, "no transaction, update, event or audit entry follows")
		})
	}
}

func TestNewGivesEachClientItsOwnId(t *testing.T) {
	s := New(Deps{})

	a, b := s.newID(), s.newID()

	assert.NotEqual(t, uuid.Nil, a)
	assert.NotEqual(t, a, b)
}

func TestCreateWithOnlyAddressesSealsThemWithNoContactList(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.transaction()
	f.keyed(idempotency.Result{Status: 201, ID: rowID})
	f.store.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil)
	f.recorded()

	_, err := f.svc.Create(context.Background(), bdUser, key, body(t, `{"name":"A","kind":"owner","correspondence_addresses":["1 High Street"]}`))

	require.NoError(t, err)
	require.Len(t, f.crypto.encrypted, 1)
	assert.JSONEq(t, `{"contacts":[],"correspondence_addresses":["1 High Street"]}`, f.crypto.encrypted[0])
	assert.Empty(t, f.crypto.hashed)
}

func TestCreateRepeatFailsWhenTheClientCannotBeReadBack(t *testing.T) {
	replayed := &idempotency.Record{Fingerprint: key.Fingerprint, Result: &idempotency.Result{Status: 201, ID: rowID}}
	t.Run("it is gone", func(t *testing.T) {
		f := newFix(t)
		f.departments()
		f.transaction()
		f.keys.EXPECT().Find(gomock.Any(), tenant, key.Value).Return(replayed, nil)
		f.store.EXPECT().Get(gomock.Any(), tenant, rowID).Return(client.Client{}, errcode.New(errcode.ClientNotFound, ""))

		_, err := f.svc.Create(context.Background(), bdUser, key, body(t, `{"name":"Acme","kind":"owner"}`))

		assert.Equal(t, "CLIENT_NOT_FOUND", codeOf(t, err))
	})
	t.Run("the key service is down", func(t *testing.T) {
		f := newFix(t)
		f.departments()
		f.transaction()
		f.keys.EXPECT().Find(gomock.Any(), tenant, key.Value).Return(replayed, nil)
		f.stored(row())
		f.crypto.decryptErr = errcode.New(errcode.EncryptionUnavailable, "")

		_, err := f.svc.Create(context.Background(), bdUser, key, body(t, `{"name":"Acme","kind":"owner"}`))

		assert.Equal(t, "ENCRYPTION_UNAVAILABLE", codeOf(t, err))
	})
}

func TestUpdateReturnsTheFailureOfTheLookupAndTheRecordSteps(t *testing.T) {
	boom := errors.New("boom")
	steps := []string{"update", "lookup", "epoch", "event", "audit"}
	for i, failing := range steps {
		t.Run(failing, func(t *testing.T) {
			f := newFix(t)
			f.departments()
			f.stored(row())
			f.locked(row())
			f.transaction()
			fail := func(step int) error {
				if i == step {
					return boom
				}
				return nil
			}
			f.store.EXPECT().Update(gomock.Any(), gomock.Any()).Return(fail(0))
			if i > 0 {
				f.contacts.EXPECT().Replace(gomock.Any(), tenant, port.KindClient, rowID, gomock.Any()).Return(fail(1))
			}
			if i > 1 {
				f.epoch.EXPECT().Current(gomock.Any()).Return(int64(7), fail(2))
			}
			if i > 2 {
				f.outbox.EXPECT().Enqueue(gomock.Any(), gomock.Any()).Return(fail(3))
			}
			if i > 3 {
				f.audit.EXPECT().Record(gomock.Any(), gomock.Any()).Return(fail(4))
			}

			_, err := f.svc.Update(context.Background(), bdUser, rowID, 4, body(t, `{"record_version":4,"contacts":[{"name":"Bob","email":"b@x.org"}]}`))

			assert.ErrorIs(t, err, boom)
		})
	}
}

func TestAnObjectThatDecryptsToAnotherCountOfItemsIsAnInternalError(t *testing.T) {
	f := newFix(t)
	f.stored(row())
	s := f.svc
	s.d.Crypto = shortCrypto{f.crypto}

	_, err := s.Get(context.Background(), tenderAdmin, rowID)

	assert.Equal(t, "INTERNAL_ERROR", codeOf(t, err))
}

// shortCrypto answers a Decrypt with no item.
type shortCrypto struct{ *fakeCrypto }

func (shortCrypto) Decrypt(context.Context, uuid.UUID, []port.Protected) ([][]byte, error) {
	return nil, nil
}

func TestArchiveByAMemberWhoMayNotIsRefusedBeforeAnyRead(t *testing.T) {
	f := newFix(t)
	f.departments()

	_, err := f.svc.Archive(context.Background(), procurementUser, rowID, 4)

	assert.Equal(t, "ROLE_INSUFFICIENT", codeOf(t, err))
}
