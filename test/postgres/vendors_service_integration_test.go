//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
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
	pgclient "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/client"
	pgcontact "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/contact"
	pgidem "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/idempotency"
	pgstate "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/state"
	pgtrade "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/trade"
	pgvendor "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/vendors"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/access"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/trade"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/vendor"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/trades"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/vendors"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

// testDocuments stands for the Tender Service's document check. It records what it was asked and may fail or pause.
type testDocuments struct {
	mu    sync.Mutex
	calls [][]uuid.UUID
	err   error
	hook  func()
}

func (d *testDocuments) Check(_ context.Context, _ uuid.UUID, purpose string, ids []uuid.UUID) error {
	d.mu.Lock()
	d.calls = append(d.calls, ids)
	err, hook := d.err, d.hook
	d.mu.Unlock()
	if purpose != "vendor_prequalification" {
		return errors.New("a purpose the vendor register does not use")
	}
	if hook != nil {
		hook()
	}
	return err
}

func (d *testDocuments) asked() [][]uuid.UUID {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([][]uuid.UUID(nil), d.calls...)
}

type vendorsFixture struct {
	t       *testing.T
	pool    *pgcommon.Pool
	svc     *vendors.Service
	trades  *trades.Service
	crypto  *testCrypto
	depts   *testDepartments
	docs    *testDocuments
	faults  *faults
	metrics *securityEvents
	sys     access.SystemDepartments
	tenant  uuid.UUID
}

func newVendorsFixture(t *testing.T) *vendorsFixture {
	t.Helper()
	p := longLockPool(t)
	enq, err := audittrail.NewEnqueuer(auditConfig(t), nopLog{})
	require.NoError(t, err)
	f := &vendorsFixture{
		t: t, pool: p, crypto: &testCrypto{}, faults: &faults{}, metrics: &securityEvents{}, docs: &testDocuments{}, tenant: newID(),
		sys: access.SystemDepartments{TenderBD: newID(), Procurement: newID(), Contracts: newID()},
	}
	f.depts = &testDepartments{sys: f.sys}
	clock := fixedClock{at: time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)}
	runner := write.NewRunner(postgres.NewTransactor(p, f.metrics), pgidem.NewStore(p, clock), clock)
	f.svc = vendors.New(vendors.Deps{
		Run: runner, Store: pgvendor.NewStore(p), Trades: pgtrade.NewStore(p), Contacts: faultyContacts{pgcontact.NewStore(), f.faults},
		Epoch: faultyEpoch{pgstate.NewStore(p), f.faults}, Outbox: faultyOutbox{postgres.NewOutbox(), f.faults},
		Audit: faultyAudit{audittrail.New(enq, 0), f.faults}, Crypto: f.crypto, Documents: f.docs, Departments: f.depts, Clock: clock,
	})
	f.trades = trades.New(trades.Deps{
		Run: runner, Store: pgtrade.NewStore(p), Epoch: pgstate.NewStore(p), Audit: audittrail.New(enq, 0), Departments: f.depts, Clock: clock,
	})
	return f
}

func (f *vendorsFixture) ctx(tenant uuid.UUID) context.Context {
	return postgres.WithTenant(context.Background(), tenant)
}

func (f *vendorsFixture) procurement() identity.Identity {
	return identity.Identity{TenantID: f.tenant, UserID: newID(), Departments: map[uuid.UUID]identity.Level{f.sys.Procurement: identity.LevelPreparator}}
}

func (f *vendorsFixture) tenantAdmin() identity.Identity {
	return identity.Identity{TenantID: f.tenant, UserID: newID(), Roles: []string{identity.RoleTenantAdmin}}
}

func (f *vendorsFixture) newTrade(t *testing.T, name string) trade.Trade {
	t.Helper()
	res, err := f.trades.Create(f.ctx(f.tenant), f.tenantAdmin(), nil, name)
	require.NoError(t, err)
	return res.Trade
}

func (f *vendorsFixture) newClient(t *testing.T, tenant uuid.UUID, name string) uuid.UUID {
	t.Helper()
	c := client.Client{ID: newID(), TenantID: tenant, Name: name, Kind: client.KindOwner, RecordVersion: 1, CreatedAt: vendorStamp, UpdatedAt: vendorStamp}
	require.NoError(t, postgres.NewTransactor(f.pool, f.metrics).RunInTenantTx(context.Background(), tenant, func(ctx context.Context) error {
		return pgclient.NewStore(f.pool).Insert(ctx, c)
	}))
	return c.ID
}

func vbody(t *testing.T, s string) vendor.Fields {
	t.Helper()
	var fields vendor.Fields
	require.NoError(t, json.Unmarshal([]byte(s), &fields))
	return fields
}

func (f *vendorsFixture) create(t *testing.T, name string, extra string) vendors.Result {
	t.Helper()
	res, err := f.svc.Create(f.ctx(f.tenant), f.procurement(), *key("key-"+uuid.NewString(), "fp-"+name), vbody(t, `{"name":"`+name+`"`+extra+`}`))
	require.NoError(t, err)
	return res
}

type vendorTally struct{ vendors, links, lookups, events, audits, keys int }

func vendorTallyOf(t *testing.T, tenant uuid.UUID) vendorTally {
	t.Helper()
	var n vendorTally
	for sql, into := range map[string]*int{
		`SELECT count(*) FROM vendor WHERE tenant_id = $1`:                &n.vendors,
		`SELECT count(*) FROM vendor_trade WHERE tenant_id = $1`:          &n.links,
		`SELECT count(*) FROM contact_lookup WHERE tenant_id = $1`:        &n.lookups,
		`SELECT count(*) FROM outbox_events WHERE tenant_id = $1`:         &n.events,
		`SELECT count(*) FROM pending_audit_entries WHERE tenant_id = $1`: &n.audits,
		`SELECT count(*) FROM idempotency_key WHERE tenant_id = $1`:       &n.keys,
	} {
		require.NoError(t, admin(t).QueryRow(context.Background(), sql, tenant).Scan(into))
	}
	return n
}

func vendorRowOf(t *testing.T, id uuid.UUID) (name string, version int64, protected *string, archived bool) {
	t.Helper()
	require.NoError(t, admin(t).QueryRow(context.Background(),
		`SELECT name, record_version, protected, archived_at IS NOT NULL FROM vendor WHERE id = $1`, id).Scan(&name, &version, &protected, &archived))
	return name, version, protected, archived
}

func TestAVendorLivesItsWholeLifeThroughTheService(t *testing.T) {
	f := newVendorsFixture(t)
	civil, electrical := f.newTrade(t, "Civil"), f.newTrade(t, "Electrical")
	acme := f.newClient(t, f.tenant, "Acme Corp")
	docA, docB := newID(), newID()
	ctx, proc := f.ctx(f.tenant), f.procurement()

	created, err := f.svc.Create(ctx, proc, *key("key-life-0001", "fp-life"), vbody(t, fmt.Sprintf(
		`{"name":"Acme Ltd","erp_reference":"ERP-1","trade_ids":["%s","%s"],"client_approvals":{"%s":"approved"},"prequalified_until":"2031-02-03",`+
			`"prequalification_document_ids":["%s"],"contacts":[{"name":"Ann","email":"Ann@Acme.example"}],"notes":"pays late"}`,
		electrical.ID, civil.ID, strings.ToUpper(acme.String()), docA)))
	require.NoError(t, err)
	id := created.Vendor.ID

	name, version, protected, _ := vendorRowOf(t, id)
	assert.Equal(t, "Acme Ltd", name)
	assert.EqualValues(t, 1, version)
	require.NotNil(t, protected)
	assert.NotContains(t, strings.ToLower(*protected), "acme.example", "the stored object shows nothing of the contacts")
	assert.NotContains(t, *protected, "pays late")
	assert.Len(t, hashesOf(t, f.tenant, id), 1)
	var kind string
	require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT record_kind FROM contact_lookup WHERE vendor_id = $1`, id).Scan(&kind))
	assert.Equal(t, "vendor", kind)
	assert.Equal(t, [][]uuid.UUID{{docA}}, f.docs.asked())
	assert.Equal(t, []string{"Civil", "Electrical"}, tradeNames(created.Vendor), "the trades come by name")
	assert.Equal(t, map[string]string{acme.String(): vendor.Approved}, created.Vendor.ClientApprovals, "the client key is the lower-case id")

	got, err := f.svc.Get(ctx, proc, id)
	require.NoError(t, err)
	require.NotNil(t, got.Protected)
	assert.Equal(t, "Ann", got.Protected.Contacts[0].Name)
	assert.Equal(t, "pays late", *got.Protected.Notes)
	assert.Equal(t, "2031-02-03", *got.Vendor.PrequalifiedUntil)

	// A trade change alone raises the version, writes an event and an audit entry, and checks no document.
	updated, err := f.svc.Update(ctx, proc, id, 1, vbody(t, fmt.Sprintf(`{"trade_ids":["%s"]}`, civil.ID)))
	require.NoError(t, err)
	assert.EqualValues(t, 2, updated.Vendor.RecordVersion)
	assert.Equal(t, []string{"Civil"}, tradeNames(updated.Vendor))
	assert.Len(t, f.docs.asked(), 1, "no document was newly named")

	// Naming one new document asks the Tender Service about that one only.
	_, err = f.svc.Update(ctx, proc, id, 2, vbody(t, fmt.Sprintf(`{"prequalification_document_ids":["%s","%s"]}`, docA, docB)))
	require.NoError(t, err)
	assert.Equal(t, [][]uuid.UUID{{docA}, {docB}}, f.docs.asked())

	// Replacing the contacts rewrites the lookup; removing them empties it.
	_, err = f.svc.Update(ctx, proc, id, 3, vbody(t, `{"contacts":[{"name":"Bob","email":"bob@acme.example"},{"name":"Cy","email":"cy@acme.example"}]}`))
	require.NoError(t, err)
	assert.Len(t, hashesOf(t, f.tenant, id), 2)
	_, err = f.svc.Update(ctx, proc, id, 4, vbody(t, `{"contacts":[],"notes":null}`))
	require.NoError(t, err)
	assert.Empty(t, hashesOf(t, f.tenant, id))
	_, _, protected, _ = vendorRowOf(t, id)
	assert.Nil(t, protected, "an object with nothing in it is not kept")

	archived, err := f.svc.Archive(ctx, proc, id, 5)
	require.NoError(t, err)
	assert.NotNil(t, archived.Vendor.ArchivedAt)
	_, err = f.svc.Archive(ctx, proc, id, 6)
	assert.Equal(t, "RECORD_ALREADY_ARCHIVED", codeNameOf(t, err))
	restored, err := f.svc.Restore(ctx, proc, id, 6)
	require.NoError(t, err)
	assert.Nil(t, restored.Vendor.ArchivedAt)
	_, err = f.svc.Restore(ctx, proc, id, 7)
	assert.Equal(t, "RECORD_NOT_ARCHIVED", codeNameOf(t, err))

	assert.Equal(t, []int64{1, 2, 3, 4, 5, 6, 7}, eventVersions(t, f.tenant)[:7], "every change publishes one event")
	assert.ElementsMatch(t, []string{
		"company_records.trade.created", "company_records.trade.created",
		"company_records.vendor.created", "company_records.vendor.updated", "company_records.vendor.updated", "company_records.vendor.updated",
		"company_records.vendor.updated", "company_records.vendor.archived", "company_records.vendor.restored",
	}, auditActions(t, f.tenant))
}

func tradeNames(v vendor.Vendor) []string {
	var out []string
	for _, t := range v.Trades {
		out = append(out, t.Name)
	}
	return out
}

func TestTheEventOfAVendorCarriesNoContactNoteOrTrade(t *testing.T) {
	f := newVendorsFixture(t)
	civil := f.newTrade(t, "Civil")
	created := f.create(t, "Acme", fmt.Sprintf(`,"trade_ids":["%s"],"contacts":[{"name":"Ann","email":"ann@acme.example"}],"notes":"private"`, civil.ID))

	types, payloads := outboxRows(t, f.tenant.String())

	require.Equal(t, []string{"CompanyVendorChanged"}, types)
	var ev struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(payloads[0]), &ev))
	keys := make([]string, 0, len(ev.Data))
	for k := range ev.Data {
		keys = append(keys, k)
	}
	assert.ElementsMatch(t, []string{
		"vendor_id", "record_version", "restore_epoch", "name", "client_approvals", "prequalified_until", "prequalification_document_ids", "archived_at",
	}, keys)
	assert.Equal(t, created.Vendor.ID.String(), ev.Data["vendor_id"])
	assert.NotContains(t, payloads[0], "private")
	assert.NotContains(t, payloads[0], "acme.example")
}

func TestAVendorOfOneTenantIsInvisibleToAnotherAndReferencesDoNotCrossTenants(t *testing.T) {
	f := newVendorsFixture(t)
	mine := f.create(t, "Shared Name", "")
	otherTenant := newID()
	stranger := identity.Identity{TenantID: otherTenant, UserID: newID(), Departments: map[uuid.UUID]identity.Level{f.sys.Procurement: identity.LevelPreparator}}
	ctx := f.ctx(otherTenant)

	_, err := f.svc.Get(ctx, stranger, mine.Vendor.ID)
	assert.Equal(t, "VENDOR_NOT_FOUND", codeNameOf(t, err))
	_, err = f.svc.Update(ctx, stranger, mine.Vendor.ID, 1, vbody(t, `{"name":"Taken over"}`))
	assert.Equal(t, "VENDOR_NOT_FOUND", codeNameOf(t, err))
	_, err = f.svc.Archive(ctx, stranger, mine.Vendor.ID, 1)
	assert.Equal(t, "VENDOR_NOT_FOUND", codeNameOf(t, err))
	_, err = f.svc.Restore(ctx, stranger, mine.Vendor.ID, 1)
	assert.Equal(t, "VENDOR_NOT_FOUND", codeNameOf(t, err))
	_, err = f.svc.Restore(f.ctx(f.tenant), f.procurement(), newID(), 1)
	assert.Equal(t, "VENDOR_NOT_FOUND", codeNameOf(t, err), "an unknown vendor of the caller's own tenant")
	page, err := f.svc.List(ctx, stranger, vendor.ListQuery{Limit: 10, IncludeArchived: true})
	require.NoError(t, err)
	assert.Empty(t, page.Items)

	theirs, err := f.svc.Create(ctx, stranger, *key("key-other-0001", "fp"), vbody(t, `{"name":"shared name"}`))
	require.NoError(t, err, "the name is free in another tenant")
	assert.NotEqual(t, mine.Vendor.ID, theirs.Vendor.ID)

	foreignTrade := f.newTrade(t, "Mine Only")
	foreignClient := f.newClient(t, f.tenant, "Mine Only Client")
	_, err = f.svc.Create(ctx, stranger, *key("key-other-0002", "fp2"), vbody(t, fmt.Sprintf(`{"name":"X","trade_ids":["%s"]}`, foreignTrade.ID)))
	assert.Equal(t, "TRADE_REFERENCE_INVALID", codeNameOf(t, err), "another tenant's trade answers as an unknown one")
	_, err = f.svc.Create(ctx, stranger, *key("key-other-0003", "fp3"), vbody(t, fmt.Sprintf(`{"name":"X","client_approvals":{"%s":"approved"}}`, foreignClient)))
	assert.Equal(t, "CLIENT_REFERENCE_INVALID", codeNameOf(t, err))
	e, _ := errcode.As(err)
	assert.Equal(t, []string{foreignClient.String()}, e.Extensions["client_ids"])
}

func TestANameIsUniqueIgnoringCaseAndARefusedCreateLeavesNothingAndFreesItsKey(t *testing.T) {
	f := newVendorsFixture(t)
	f.create(t, "Acme", "")
	before := vendorTallyOf(t, f.tenant)
	k := key("key-taken-0001", "fp-taken")

	_, err := f.svc.Create(f.ctx(f.tenant), f.procurement(), *k, vbody(t, `{"name":"ACME"}`))
	assert.Equal(t, "VENDOR_NAME_TAKEN", codeNameOf(t, err))

	assert.Equal(t, before, vendorTallyOf(t, f.tenant), "no vendor, no event, no audit entry and no key row")
	res, err := f.svc.Create(f.ctx(f.tenant), f.procurement(), *k, vbody(t, `{"name":"ACME"}`))
	assert.Equal(t, "VENDOR_NAME_TAKEN", codeNameOf(t, err), "the key was released, so the repeat runs again")
	_ = res
}

func TestARepeatOfACreateKeyAnswersTheVendorAsItStandsNowWithoutAnotherDocumentCheck(t *testing.T) {
	f := newVendorsFixture(t)
	ctx, proc := f.ctx(f.tenant), f.procurement()
	k := key("key-repeat-v1", "fingerprint-a")
	docs := fmt.Sprintf(`{"name":"Acme","prequalification_document_ids":["%s"]}`, newID())

	first, err := f.svc.Create(ctx, proc, *k, vbody(t, docs))
	require.NoError(t, err)
	assert.False(t, first.Replayed)
	_, err = f.svc.Update(ctx, proc, first.Vendor.ID, 1, vbody(t, `{"name":"Acme Ltd"}`))
	require.NoError(t, err)

	again, err := f.svc.Create(ctx, proc, *k, vbody(t, docs))

	require.NoError(t, err)
	assert.True(t, again.Replayed)
	assert.Equal(t, first.Vendor.ID, again.Vendor.ID)
	assert.Equal(t, "Acme Ltd", again.Vendor.Name)
	assert.Len(t, f.docs.asked(), 1, "a replay checks nothing")
	_, err = f.svc.Create(ctx, proc, *key("key-repeat-v1", "fingerprint-b"), vbody(t, `{"name":"Other"}`))
	assert.Equal(t, "IDEMPOTENCY_KEY_REUSED", codeNameOf(t, err))
	assert.Equal(t, 1, vendorTallyOf(t, f.tenant).vendors)
}

func TestADocumentThatFailsTheCheckWritesNothingAndFreesTheCreateKey(t *testing.T) {
	for name, failure := range map[string]error{
		"refused":     errcode.New(errcode.DocumentReferenceInvalid, "").With("document_version_ids", []string{"x"}),
		"unavailable": errcode.New(errcode.DocumentCheckUnavailable, ""),
		"pending":     errcode.New(errcode.DocumentScanPending, "").With("document_version_ids", []string{"x"}),
	} {
		t.Run(name, func(t *testing.T) {
			f := newVendorsFixture(t)
			created := f.create(t, "Acme", "")
			f.docs.err = failure
			before := vendorTallyOf(t, f.tenant)
			k := key("key-docs-0001", "fp-docs")
			docs := fmt.Sprintf(`"prequalification_document_ids":["%s"]`, newID())

			_, err := f.svc.Create(f.ctx(f.tenant), f.procurement(), *k, vbody(t, `{"name":"Beta",`+docs+`}`))
			assert.Equal(t, failure.(*errcode.Error).Code.Name(), codeNameOf(t, err))
			_, err = f.svc.Update(f.ctx(f.tenant), f.procurement(), created.Vendor.ID, 1, vbody(t, `{`+docs+`}`))
			assert.Equal(t, failure.(*errcode.Error).Code.Name(), codeNameOf(t, err))

			assert.Equal(t, before, vendorTallyOf(t, f.tenant))
			f.docs.err = nil
			_, err = f.svc.Create(f.ctx(f.tenant), f.procurement(), *k, vbody(t, `{"name":"Beta",`+docs+`}`))
			require.NoError(t, err, "the key was released, so the repeat runs from the start")
		})
	}
}

func TestEveryFailingDependencyOfAVendorWriteLeavesTheVendorAsItWas(t *testing.T) {
	boom := errors.New("boom")
	cases := []struct {
		name string
		set  func(f *vendorsFixture)
	}{
		{"the restore epoch cannot be read", func(f *vendorsFixture) { f.faults.epoch = boom }},
		{"the event fails", func(f *vendorsFixture) { f.faults.outbox = boom }},
		{"the audit entry fails", func(f *vendorsFixture) { f.faults.audit = boom }},
		{"the lookup fails", func(f *vendorsFixture) { f.faults.contacts = boom }},
		{"the key service fails", func(f *vendorsFixture) { f.crypto.encryptErr = boom }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newVendorsFixture(t)
			civil, plant := f.newTrade(t, "Civil"), f.newTrade(t, "Plant")
			created := f.create(t, "Acme", fmt.Sprintf(`,"trade_ids":["%s"]`, civil.ID))
			before := vendorTallyOf(t, f.tenant)
			c.set(f)
			change := fmt.Sprintf(`{"name":"Renamed","trade_ids":["%s"],"contacts":[{"name":"Ann","email":"ann@acme.example"}]}`, plant.ID)

			_, err := f.svc.Update(f.ctx(f.tenant), f.procurement(), created.Vendor.ID, 1, vbody(t, change))
			assert.ErrorIs(t, err, boom)
			_, err = f.svc.Create(f.ctx(f.tenant), f.procurement(), *key("key-fault-v1", "fp"), vbody(t, `{"name":"New","contacts":[{"name":"Ann","email":"ann@acme.example"}]}`))
			assert.ErrorIs(t, err, boom)

			assert.Equal(t, before, vendorTallyOf(t, f.tenant))
			name, version, _, _ := vendorRowOf(t, created.Vendor.ID)
			assert.Equal(t, "Acme", name)
			assert.EqualValues(t, 1, version)
			got, err := pgvendor.NewStore(f.pool).Get(f.ctx(f.tenant), f.tenant, created.Vendor.ID)
			require.NoError(t, err)
			assert.Equal(t, []string{"Civil"}, tradeNames(got), "the trade links are as they were")
		})
	}
}

func TestOnlyAProcurementUserWritesAndOnlyAProcurementUserOrATenantAdminReadsContacts(t *testing.T) {
	f := newVendorsFixture(t)
	created := f.create(t, "Acme", `,"contacts":[{"name":"Ann","email":"ann@acme.example"}],"notes":"private"`)
	id := created.Vendor.ID
	bd := identity.Identity{TenantID: f.tenant, UserID: newID(), Departments: map[uuid.UUID]identity.Level{f.sys.TenderBD: identity.LevelApprover}}
	tenderAdmin := identity.Identity{TenantID: f.tenant, UserID: newID(), Roles: []string{identity.RoleTenderAdmin}}
	before := vendorTallyOf(t, f.tenant)

	for name, caller := range map[string]identity.Identity{"a Tenant Admin": f.tenantAdmin(), "a Tender/BD approver": bd, "a Tender Admin": tenderAdmin} {
		_, err := f.svc.Create(f.ctx(f.tenant), caller, *key("key-role-"+strings.ReplaceAll(name, " ", ""), "fp"), vbody(t, `{"name":"Nope"}`))
		assert.Equal(t, "ROLE_INSUFFICIENT", codeNameOf(t, err), name)
		_, err = f.svc.Update(f.ctx(f.tenant), caller, id, 1, vbody(t, `{"name":"Nope"}`))
		assert.Equal(t, "ROLE_INSUFFICIENT", codeNameOf(t, err), name)
		_, err = f.svc.Archive(f.ctx(f.tenant), caller, id, 1)
		assert.Equal(t, "ROLE_INSUFFICIENT", codeNameOf(t, err), name)
	}
	assert.Equal(t, before, vendorTallyOf(t, f.tenant))

	for name, tc := range map[string]struct {
		caller identity.Identity
		sees   bool
	}{"procurement": {f.procurement(), true}, "tenant admin": {f.tenantAdmin(), true}, "bd": {bd, false}, "tender admin": {tenderAdmin, false}} {
		got, err := f.svc.Get(f.ctx(f.tenant), tc.caller, id)
		require.NoError(t, err, name)
		assert.Equal(t, "Acme", got.Vendor.Name, name)
		if tc.sees {
			require.NotNil(t, got.Protected, name)
			assert.Equal(t, "private", *got.Protected.Notes)
		} else {
			assert.Nil(t, got.Protected, name)
		}
	}
}

func TestAListDecryptsNothingAndAsksTheCatalogNothing(t *testing.T) {
	f := newVendorsFixture(t)
	f.create(t, "Acme", `,"contacts":[{"name":"Ann","email":"ann@acme.example"}],"notes":"private"`)
	f.create(t, "Beta", "")
	f.crypto.decryptErr = errors.New("the key service is down")
	f.depts.err = errcode.New(errcode.DepartmentsUnavailable, "")

	page, err := f.svc.List(f.ctx(f.tenant), identity.Identity{TenantID: f.tenant, UserID: newID()}, vendor.ListQuery{Limit: 1})

	require.NoError(t, err)
	assert.Len(t, page.Items, 1)
	require.NotNil(t, page.Next)
	rest, err := f.svc.List(f.ctx(f.tenant), identity.Identity{TenantID: f.tenant, UserID: newID()}, vendor.ListQuery{Limit: 1, After: page.Next})
	require.NoError(t, err)
	assert.Equal(t, []string{"Beta"}, []string{rest.Items[0].Name})
	assert.Nil(t, rest.Next)
}

func TestAClosedTenantRefusesEveryVendorWrite(t *testing.T) {
	f := newVendorsFixture(t)
	live := f.create(t, "Acme", "")
	archived := f.create(t, "Old Acme", "")
	_, err := f.svc.Archive(f.ctx(f.tenant), f.procurement(), archived.Vendor.ID, 1)
	require.NoError(t, err)
	before := vendorTallyOf(t, f.tenant)
	commitAs(t, "cr_app", f.tenant, func(tx pgx.Tx) { exec(t, tx, `INSERT INTO tenant_closure (tenant_id) VALUES ($1)`, f.tenant) })

	_, err = f.svc.Create(f.ctx(f.tenant), f.procurement(), *key("key-closed-v1", "fp"), vbody(t, `{"name":"Late"}`))
	assert.Equal(t, "TENANT_CLOSED", codeNameOf(t, err))
	_, err = f.svc.Update(f.ctx(f.tenant), f.procurement(), live.Vendor.ID, 1, vbody(t, `{"name":"Later"}`))
	assert.Equal(t, "TENANT_CLOSED", codeNameOf(t, err))
	_, err = f.svc.Archive(f.ctx(f.tenant), f.procurement(), live.Vendor.ID, 1)
	assert.Equal(t, "TENANT_CLOSED", codeNameOf(t, err))
	_, err = f.svc.Restore(f.ctx(f.tenant), f.procurement(), archived.Vendor.ID, 2)
	assert.Equal(t, "TENANT_CLOSED", codeNameOf(t, err))

	assert.Equal(t, before, vendorTallyOf(t, f.tenant))
	got, err := f.svc.Get(f.ctx(f.tenant), f.procurement(), live.Vendor.ID)
	require.NoError(t, err, "a closed tenant is still read")
	assert.Equal(t, "Acme", got.Vendor.Name)
}

func TestAVendorRowOfAnotherTenantIsRefusedByTheDatabaseAndCounted(t *testing.T) {
	f := newVendorsFixture(t)
	stranger := newID()

	_, err := f.svc.Create(f.ctx(stranger), f.procurement(), *key("key-stranger-1", "fp"), vbody(t, `{"name":"Acme"}`))

	assert.Equal(t, "INTERNAL_ERROR", codeNameOf(t, err))
	assert.Contains(t, f.metrics.events, "tenancy_violation")
	assert.Equal(t, vendorTally{}, vendorTallyOf(t, f.tenant))
	assert.Equal(t, vendorTally{}, vendorTallyOf(t, stranger))
}

func TestTwoEditorsOfOneVendorAreOrderedByTheRowLockAndTheSecondIsToldToReadAgain(t *testing.T) {
	pool := longLockPool(t)
	f := newVendorsFixture(t)
	created := f.create(t, "Acme", "")
	id := created.Vendor.ID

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
			if _, err := pgvendor.NewStore(pool).Lock(ctx, f.tenant, id); err != nil {
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked

	results := make([]error, 2)
	for i, change := range []string{`{"name":"Alpha"}`, `{"erp_reference":"E-2"}`} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, results[i] = f.svc.Update(f.ctx(f.tenant), f.procurement(), id, 1, vbody(t, change))
		}()
	}
	poll(t, "both edits blocked on the row lock", func() bool {
		var n int
		require.NoError(t, admin(t).QueryRow(context.Background(), `
			SELECT count(*) FROM pg_stat_activity
			WHERE datname = 'company_records' AND cardinality(pg_blocking_pids(pid)) > 0 AND query LIKE '%FROM vendor v%FOR UPDATE%'`).Scan(&n))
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
	_, version, _, _ := vendorRowOf(t, id)
	assert.EqualValues(t, 2, version)
	assert.Equal(t, []int64{1, 2}, eventVersions(t, f.tenant), "one event for the edit that won")
}

func TestTwoCreatesOfOneNameLeaveOneVendorAndTheLoserIsToldTheNameIsTaken(t *testing.T) {
	f := newVendorsFixture(t)
	var wg sync.WaitGroup
	results := make([]error, 2)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, results[i] = f.svc.Create(f.ctx(f.tenant), f.procurement(), *key(fmt.Sprintf("key-race-v%d-00", i), "fp"), vbody(t, `{"name":"Acme"}`))
		}()
	}
	wg.Wait()

	var won, taken int
	for _, err := range results {
		if err == nil {
			won++
			continue
		}
		assert.Equal(t, "VENDOR_NAME_TAKEN", codeNameOf(t, err))
		taken++
	}
	assert.Equal(t, 1, won)
	assert.Equal(t, 1, taken)
	assert.Equal(t, vendorTally{vendors: 1, events: 1, audits: 1, keys: 1}, vendorTallyOf(t, f.tenant), "the loser's key row is released")
}

func TestARetirementThatCommitsBetweenTheCheckAndTheWriteRefusesTheNewTradeAndWritesNothing(t *testing.T) {
	f := newVendorsFixture(t)
	civil := f.newTrade(t, "Civil")
	before := vendorTallyOf(t, f.tenant)
	retired := make(chan struct{})
	f.docs.hook = func() {
		// The document check runs after the trade was read and before the transaction, so the retirement lands between.
		_, err := f.trades.Retire(f.ctx(f.tenant), f.tenantAdmin(), civil.ID, 1)
		assert.NoError(t, err)
		close(retired)
	}
	k := key("key-retire-v1", "fp-retire")

	_, err := f.svc.Create(f.ctx(f.tenant), f.procurement(), *k, vbody(t, fmt.Sprintf(`{"name":"Acme","trade_ids":["%s"],"prequalification_document_ids":["%s"]}`, civil.ID, newID())))

	<-retired
	assert.Equal(t, "TRADE_REFERENCE_INVALID", codeNameOf(t, err))
	e, _ := errcode.As(err)
	assert.Equal(t, []string{civil.ID.String()}, e.Extensions["trade_ids"])
	after := vendorTallyOf(t, f.tenant)
	assert.Equal(t, before.vendors, after.vendors)
	assert.Equal(t, before.links, after.links)
	assert.Equal(t, before.keys, after.keys, "the key is released")
}

func TestARetirementThatCommitsBetweenTheCheckAndTheWriteOfAnUpdateRefusesTheNewTradeAndWritesNothing(t *testing.T) {
	f := newVendorsFixture(t)
	civil := f.newTrade(t, "Civil")
	created := f.create(t, "Acme", "")
	before := vendorTallyOf(t, f.tenant)
	retired := false
	f.docs.hook = func() {
		// The document check runs after the trade was read and before the transaction, so the retirement lands between.
		_, err := f.trades.Retire(f.ctx(f.tenant), f.tenantAdmin(), civil.ID, 1)
		assert.NoError(t, err)
		retired = true
	}

	_, err := f.svc.Update(f.ctx(f.tenant), f.procurement(), created.Vendor.ID, 1,
		vbody(t, fmt.Sprintf(`{"name":"Renamed","trade_ids":["%s"],"prequalification_document_ids":["%s"]}`, civil.ID, newID())))

	require.True(t, retired, "the retirement ran between the check and the write")
	assert.Equal(t, "TRADE_REFERENCE_INVALID", codeNameOf(t, err))
	e, _ := errcode.As(err)
	assert.Equal(t, []string{civil.ID.String()}, e.Extensions["trade_ids"])
	after := vendorTallyOf(t, f.tenant)
	assert.Equal(t, before.links, after.links)
	assert.Equal(t, before.events, after.events, "no event")
	name, version, _, _ := vendorRowOf(t, created.Vendor.ID)
	assert.Equal(t, "Acme", name)
	assert.EqualValues(t, 1, version)
}

func TestARenamedTradeReachesItsVendorsByReadAndNotByWrite(t *testing.T) {
	f := newVendorsFixture(t)
	civil := f.newTrade(t, "Civil")
	created := f.create(t, "Acme", fmt.Sprintf(`,"trade_ids":["%s"]`, civil.ID))
	before := vendorTallyOf(t, f.tenant)

	_, err := f.trades.Update(f.ctx(f.tenant), f.tenantAdmin(), civil.ID, 1, "Civil works")
	require.NoError(t, err)

	got, err := f.svc.Get(f.ctx(f.tenant), f.procurement(), created.Vendor.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"Civil works"}, tradeNames(got.Vendor))
	assert.EqualValues(t, 1, got.Vendor.RecordVersion)
	after := vendorTallyOf(t, f.tenant)
	assert.Equal(t, before.events, after.events, "the rename publishes no event")
	assert.Equal(t, before.audits+1, after.audits, "only the trade's own audit entry is new")
	_, version, _, _ := vendorRowOf(t, created.Vendor.ID)
	assert.EqualValues(t, 1, version)
}

func TestARenameToANameAnotherVendorHoldsLeavesNoLinkHashEventOrAuditEntry(t *testing.T) {
	f := newVendorsFixture(t)
	civil, plant := f.newTrade(t, "Civil"), f.newTrade(t, "Plant")
	f.create(t, "Acme", "")
	beta := f.create(t, "Beta", fmt.Sprintf(`,"trade_ids":["%s"],"contacts":[{"name":"Ann","email":"ann@beta.example"}]`, civil.ID))
	before := vendorTallyOf(t, f.tenant)

	_, err := f.svc.Update(f.ctx(f.tenant), f.procurement(), beta.Vendor.ID, 1,
		vbody(t, fmt.Sprintf(`{"name":"ACME","trade_ids":["%s"],"contacts":[{"name":"Bob","email":"bob@beta.example"}]}`, plant.ID)))

	assert.Equal(t, "VENDOR_NAME_TAKEN", codeNameOf(t, err))
	assert.Equal(t, before, vendorTallyOf(t, f.tenant))
	got, err := pgvendor.NewStore(f.pool).Get(f.ctx(f.tenant), f.tenant, beta.Vendor.ID)
	require.NoError(t, err)
	assert.Equal(t, "Beta", got.Name)
	assert.Equal(t, []string{"Civil"}, tradeNames(got))
	assert.EqualValues(t, 1, got.RecordVersion)
	assert.Len(t, hashesOf(t, f.tenant, beta.Vendor.ID), 1, "the lookup still holds the first contact's hash")
}

func TestARepeatOfAVendorCreateWhileTheFirstIsInTheDocumentCheckAnswersInFlight(t *testing.T) {
	f := newVendorsFixture(t)
	reached, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	f.docs.hook = func() {
		once.Do(func() {
			close(reached)
			select {
			case <-release:
			case <-time.After(30 * time.Second):
			}
		})
	}
	k := key("key-inflight-v1", "fp-inflight")
	docs := fmt.Sprintf(`{"name":"Acme","prequalification_document_ids":["%s"]}`, newID())
	var wg sync.WaitGroup
	var firstErr error
	var first vendors.Result
	wg.Add(1)
	go func() {
		defer wg.Done()
		first, firstErr = f.svc.Create(f.ctx(f.tenant), f.procurement(), *k, vbody(t, docs))
	}()
	<-reached

	_, err := f.svc.Create(f.ctx(f.tenant), f.procurement(), *k, vbody(t, docs))
	close(release)
	wg.Wait()

	assert.Equal(t, "IDEMPOTENCY_KEY_IN_FLIGHT", codeNameOf(t, err))
	require.NoError(t, firstErr)
	assert.Len(t, f.docs.asked(), 1, "the repeat never reached the document check")
	assert.Equal(t, 1, vendorTallyOf(t, f.tenant).vendors)
	assert.Equal(t, "Acme", first.Vendor.Name)
}

func TestAKeyServiceThatIsDownAnswersEncryptionUnavailableAndWritesNothing(t *testing.T) {
	f := newVendorsFixture(t)
	ctx, proc := f.ctx(f.tenant), f.procurement()
	k := key("key-replay-down-v1", "fp-replay-down")
	contacts := `,"contacts":[{"name":"Ann","email":"ann@acme.example"}],"notes":"private"`
	sealedVendor := f.create(t, "Acme", contacts)
	plain := f.create(t, "Plain", "")
	_, err := f.svc.Create(ctx, proc, *k, vbody(t, `{"name":"Keyed"`+contacts+`}`))
	require.NoError(t, err)
	before := vendorTallyOf(t, f.tenant)
	down := errcode.New(errcode.EncryptionUnavailable, "")
	f.crypto.encryptErr, f.crypto.decryptErr = down, down

	calls := map[string]func() error{
		"a create with contacts": func() error {
			_, err := f.svc.Create(ctx, proc, *key("key-new-down-v1", "fp-new"), vbody(t, `{"name":"New"`+contacts+`}`))
			return err
		},
		"an update of the contacts": func() error {
			_, err := f.svc.Update(ctx, proc, sealedVendor.Vendor.ID, 1, vbody(t, `{"contacts":[{"name":"Bob","email":"bob@acme.example"}]}`))
			return err
		},
		"a rename of a vendor with an object": func() error {
			_, err := f.svc.Update(ctx, proc, sealedVendor.Vendor.ID, 1, vbody(t, `{"name":"Acme Ltd"}`))
			return err
		},
		"an archive of a vendor with an object": func() error {
			_, err := f.svc.Archive(ctx, proc, sealedVendor.Vendor.ID, 1)
			return err
		},
		"a replay of a create": func() error {
			_, err := f.svc.Create(ctx, proc, *k, vbody(t, `{"name":"Keyed"`+contacts+`}`))
			return err
		},
	}
	for name, call := range calls {
		assert.Equal(t, "ENCRYPTION_UNAVAILABLE", codeNameOf(t, call()), name)
	}

	assert.Equal(t, before, vendorTallyOf(t, f.tenant))
	name, version, _, archived := vendorRowOf(t, sealedVendor.Vendor.ID)
	assert.Equal(t, "Acme", name)
	assert.EqualValues(t, 1, version)
	assert.False(t, archived)
	_, err = f.svc.Update(ctx, proc, plain.Vendor.ID, 1, vbody(t, `{"name":"Plain Ltd"}`))
	require.NoError(t, err, "a vendor with no object needs no decryption")
	_, err = f.svc.Archive(ctx, proc, plain.Vendor.ID, 2)
	require.NoError(t, err)
}

func TestAFailingEventOrAuditEntryRollsBackAnArchiveAndARestore(t *testing.T) {
	boom := errors.New("boom")
	cases := []struct {
		name string
		set  func(f *vendorsFixture)
	}{
		{"the restore epoch cannot be read", func(f *vendorsFixture) { f.faults.epoch = boom }},
		{"the event fails", func(f *vendorsFixture) { f.faults.outbox = boom }},
		{"the audit entry fails", func(f *vendorsFixture) { f.faults.audit = boom }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newVendorsFixture(t)
			live, shelved := f.create(t, "Live", ""), f.create(t, "Shelved", "")
			_, err := f.svc.Archive(f.ctx(f.tenant), f.procurement(), shelved.Vendor.ID, 1)
			require.NoError(t, err)
			before := vendorTallyOf(t, f.tenant)
			c.set(f)

			_, err = f.svc.Archive(f.ctx(f.tenant), f.procurement(), live.Vendor.ID, 1)
			assert.ErrorIs(t, err, boom)
			_, err = f.svc.Restore(f.ctx(f.tenant), f.procurement(), shelved.Vendor.ID, 2)
			assert.ErrorIs(t, err, boom)

			assert.Equal(t, before, vendorTallyOf(t, f.tenant))
			_, liveVersion, _, liveArchived := vendorRowOf(t, live.Vendor.ID)
			assert.EqualValues(t, 1, liveVersion)
			assert.False(t, liveArchived)
			_, shelvedVersion, _, shelvedArchived := vendorRowOf(t, shelved.Vendor.ID)
			assert.EqualValues(t, 2, shelvedVersion)
			assert.True(t, shelvedArchived)
		})
	}
}

func TestARetirementWaitsForAVendorWriteThatHoldsTheTradeAndTheVendorKeepsIt(t *testing.T) {
	f := newVendorsFixture(t)
	civil := f.newTrade(t, "Civil")
	f.faults.pause = newPausedFirst(t)
	var wg sync.WaitGroup
	var createErr, retireErr error
	var created vendors.Result

	wg.Add(1)
	go func() {
		defer wg.Done()
		created, createErr = f.svc.Create(f.ctx(f.tenant), f.procurement(), *key("key-hold-v1", "fp-hold"), vbody(t, fmt.Sprintf(`{"name":"Acme","trade_ids":["%s"]}`, civil.ID)))
	}()
	<-f.faults.pause.reached // the vendor's transaction holds the shared lock on the trade
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, retireErr = f.trades.Retire(f.ctx(f.tenant), f.tenantAdmin(), civil.ID, 1)
	}()
	waitForBlockedBackend(t, "FROM trade")
	f.faults.pause.let()
	wg.Wait()

	require.NoError(t, createErr)
	require.NoError(t, retireErr)
	got, err := f.svc.Get(f.ctx(f.tenant), f.procurement(), created.Vendor.ID)
	require.NoError(t, err)
	require.Len(t, got.Vendor.Trades, 1)
	assert.True(t, got.Vendor.Trades[0].Retired, "the vendor was written first and keeps the trade, now retired")

	// A kept retired trade is not asked again; a retired one cannot be newly named.
	_, err = f.svc.Update(f.ctx(f.tenant), f.procurement(), created.Vendor.ID, 1, vbody(t, fmt.Sprintf(`{"name":"Acme Ltd","trade_ids":["%s"]}`, civil.ID)))
	require.NoError(t, err)
	other := f.create(t, "Beta", "")
	_, err = f.svc.Update(f.ctx(f.tenant), f.procurement(), other.Vendor.ID, 1, vbody(t, fmt.Sprintf(`{"trade_ids":["%s"]}`, civil.ID)))
	assert.Equal(t, "TRADE_REFERENCE_INVALID", codeNameOf(t, err))
}

func TestTwoApprovalKeysOfOneClientDifferingInCaseCollapseToOneAndTheClientFilterFindsIt(t *testing.T) {
	f := newVendorsFixture(t)
	acme := f.newClient(t, f.tenant, "Acme Corp")
	created := f.create(t, "Beta", fmt.Sprintf(`,"client_approvals":{"%s":"approved","%s":"not_approved"}`, strings.ToUpper(acme.String()), acme))

	assert.Equal(t, map[string]string{acme.String(): vendor.NotApproved}, created.Vendor.ClientApprovals)
	page, err := f.svc.List(f.ctx(f.tenant), f.procurement(), vendor.ListQuery{Limit: 10, ClientID: &acme, Approval: vendor.NotApproved})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.Equal(t, created.Vendor.ID, page.Items[0].ID)
}

func TestAnArchivedVendorIsEditedAndStaysArchived(t *testing.T) {
	f := newVendorsFixture(t)
	created := f.create(t, "Acme", "")
	_, err := f.svc.Archive(f.ctx(f.tenant), f.procurement(), created.Vendor.ID, 1)
	require.NoError(t, err)

	got, err := f.svc.Update(f.ctx(f.tenant), f.procurement(), created.Vendor.ID, 2, vbody(t, `{"erp_reference":"E-1"}`))

	require.NoError(t, err)
	assert.NotNil(t, got.Vendor.ArchivedAt)
	assert.EqualValues(t, 3, got.Vendor.RecordVersion)
}

func TestTheVendorListFiltersByTradeAndByClientStatusAndPages(t *testing.T) {
	f := newVendorsFixture(t)
	civil := f.newTrade(t, "Civil")
	acme := f.newClient(t, f.tenant, "Acme Corp")
	f.create(t, "beta", fmt.Sprintf(`,"trade_ids":["%s"],"client_approvals":{"%s":"approved"}`, civil.ID, acme))
	f.create(t, "Alpha", fmt.Sprintf(`,"client_approvals":{"%s":"not_approved"}`, acme))
	f.create(t, "gamma", "")
	ctx, id := f.ctx(f.tenant), f.procurement()
	names := func(q vendor.ListQuery) (out []string) {
		q.Limit = 10
		page, err := f.svc.List(ctx, id, q)
		require.NoError(t, err)
		for _, v := range page.Items {
			out = append(out, v.Name)
		}
		return out
	}

	assert.Equal(t, []string{"Alpha", "beta", "gamma"}, names(vendor.ListQuery{}))
	assert.Equal(t, []string{"beta"}, names(vendor.ListQuery{TradeID: &civil.ID}))
	assert.Equal(t, []string{"Alpha", "beta"}, names(vendor.ListQuery{ClientID: &acme}))
	assert.Equal(t, []string{"beta"}, names(vendor.ListQuery{ClientID: &acme, Approval: vendor.Approved}))
	assert.Equal(t, []string{"gamma"}, names(vendor.ListQuery{Prefix: "GAM"}))
	first, err := f.svc.List(ctx, id, vendor.ListQuery{Limit: 2})
	require.NoError(t, err)
	require.NotNil(t, first.Next)
	rest, err := f.svc.List(ctx, id, vendor.ListQuery{Limit: 2, After: first.Next})
	require.NoError(t, err)
	assert.Len(t, rest.Items, 1)
	assert.Nil(t, rest.Next)
	assert.Equal(t, []string{"Civil"}, tradeNames(first.Items[1]), "a listed vendor carries its trades by name")
}
