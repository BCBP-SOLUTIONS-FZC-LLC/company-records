//go:build integration

package postgres_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/access"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/clients"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

// testCrypto stands for the key service. It binds an object to its tenant, table and row id and shows nothing of it
// in the stored text.
type testCrypto struct{ encryptErr, decryptErr, hashErr error }

func (c *testCrypto) Encrypt(_ context.Context, tenantID uuid.UUID, table string, rowID uuid.UUID, plaintext []byte) (string, error) {
	if c.encryptErr != nil {
		return "", c.encryptErr
	}
	return fmt.Sprintf("enc|%s|%s|%s|%s", tenantID, table, rowID, base64.StdEncoding.EncodeToString(plaintext)), nil
}

func (c *testCrypto) Decrypt(_ context.Context, tenantID uuid.UUID, items []port.Protected) ([][]byte, error) {
	if c.decryptErr != nil {
		return nil, c.decryptErr
	}
	out := make([][]byte, len(items))
	for i, it := range items {
		prefix := fmt.Sprintf("enc|%s|%s|%s|", tenantID, it.Table, it.RowID)
		rest, ok := strings.CutPrefix(it.Ciphertext, prefix)
		if !ok {
			return nil, errors.New("the context does not match the ciphertext")
		}
		raw, err := base64.StdEncoding.DecodeString(rest)
		if err != nil {
			return nil, err
		}
		out[i] = raw
	}
	return out, nil
}

func (c *testCrypto) Hash(_ context.Context, _ uuid.UUID, keyVersion int, value string) (string, error) {
	if c.hashErr != nil {
		return "", c.hashErr
	}
	return fmt.Sprintf("v%d:%x", keyVersion, sha256.Sum256([]byte(value))), nil
}

func (c *testCrypto) LatestKeyVersion(context.Context, uuid.UUID) (int, error) { return 1, c.hashErr }

type testDepartments struct {
	sys access.SystemDepartments
	err error
}

func (d *testDepartments) Resolve(context.Context, uuid.UUID) (access.SystemDepartments, error) {
	return d.sys, d.err
}

// Has knows every department: the database tests do not exercise the Catalog check.
func (d *testDepartments) Has(context.Context, uuid.UUID, uuid.UUID) (bool, error) {
	return d.err == nil, d.err
}

// pausedFirst holds the first call of a hook until the test lets it go.
type pausedFirst struct {
	reached, release chan struct{}
	once             sync.Once
	n                int
	mu               sync.Mutex
}

func newPausedFirst(t *testing.T) *pausedFirst {
	p := &pausedFirst{reached: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(p.let)
	return p
}

func (p *pausedFirst) let() { p.once.Do(func() { close(p.release) }) }

// hold parks the first caller, which signals that it got there, and lets every other caller through.
func (p *pausedFirst) hold() {
	p.mu.Lock()
	p.n++
	first := p.n == 1
	p.mu.Unlock()
	if !first {
		return
	}
	close(p.reached)
	select {
	case <-p.release:
	case <-time.After(time.Minute):
	}
}

// faults wrap the dependencies of one transaction: each fails with its error when set, and the outbox may pause.
type faults struct {
	outbox, audit, contacts, epoch error
	pause                          *pausedFirst
	// only limits the outbox, audit and contacts faults to the writes of one record; empty means every write.
	only string
}

func (f *faults) hits(record string) bool { return f.only == "" || f.only == record }

type faultyOutbox struct {
	port.Outbox
	f *faults
}

func (o faultyOutbox) Enqueue(ctx context.Context, evs ...port.Event) error {
	if o.f.pause != nil {
		o.f.pause.hold()
	}
	if o.f.outbox != nil && o.f.hits(evs[0].Subject) {
		return o.f.outbox
	}
	return o.Outbox.Enqueue(ctx, evs...)
}

type faultyAudit struct {
	port.AuditTrail
	f *faults
}

func (a faultyAudit) Record(ctx context.Context, e port.AuditEntry) error {
	if a.f.audit != nil && a.f.hits(e.TargetID) {
		return a.f.audit
	}
	return a.AuditTrail.Record(ctx, e)
}

type faultyContacts struct {
	port.ContactLookup
	f *faults
}

func (c faultyContacts) Replace(ctx context.Context, tenantID uuid.UUID, kind string, id uuid.UUID, hashes []string) error {
	if c.f.contacts != nil && c.f.hits(id.String()) {
		return c.f.contacts
	}
	return c.ContactLookup.Replace(ctx, tenantID, kind, id, hashes)
}

type faultyEpoch struct {
	port.RestoreEpoch
	f *faults
}

func (e faultyEpoch) Current(ctx context.Context) (int64, error) {
	if e.f.epoch != nil {
		return 0, e.f.epoch
	}
	return e.RestoreEpoch.Current(ctx)
}

type serviceFixture struct {
	t       *testing.T
	svc     *clients.Service
	crypto  *testCrypto
	depts   *testDepartments
	faults  *faults
	metrics *securityEvents
	sys     access.SystemDepartments
	tenant  uuid.UUID
}

// longLockPool is a pool whose lock wait outlasts a driven interleaving, so a waiter is not given up on while the test
// sets the race up.
func longLockPool(t *testing.T) *pgcommon.Pool {
	t.Helper()
	pool, err := openPool(t, postgres.RoleApp, postgres.PoolSpec{Name: "app", Role: postgres.RoleApp, TenantScoped: true},
		config.Database{StatementTimeout: time.Minute, LockTimeout: time.Minute})
	require.NoError(t, err)
	return pool
}

func newServiceFixture(t *testing.T, pool *pgcommon.Pool) *serviceFixture {
	t.Helper()
	enq, err := audittrail.NewEnqueuer(auditConfig(t), nopLog{})
	require.NoError(t, err)
	f := &serviceFixture{
		t: t, crypto: &testCrypto{}, faults: &faults{}, metrics: &securityEvents{}, tenant: newID(),
		sys: access.SystemDepartments{TenderBD: newID(), Procurement: newID(), Contracts: newID()},
	}
	f.depts = &testDepartments{sys: f.sys}
	clock := fixedClock{at: time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)}
	runner := write.NewRunner(postgres.NewTransactor(pool, f.metrics), pgidem.NewStore(pool, clock), clock)
	f.svc = clients.New(clients.Deps{
		Run: runner, Store: pgclient.NewStore(pool), Epoch: faultyEpoch{pgstate.NewStore(pool), f.faults},
		Contacts: faultyContacts{pgcontact.NewStore(), f.faults}, Outbox: faultyOutbox{postgres.NewOutbox(), f.faults},
		Audit: faultyAudit{audittrail.New(enq, 0), f.faults}, Crypto: f.crypto, Departments: f.depts, Clock: clock,
	})
	return f
}

func (f *serviceFixture) ctx(tenant uuid.UUID) context.Context {
	return postgres.WithTenant(context.Background(), tenant)
}

func (f *serviceFixture) admin() identity.Identity {
	return identity.Identity{TenantID: f.tenant, UserID: newID(), Roles: []string{identity.RoleTenderAdmin}}
}

func (f *serviceFixture) member(dept uuid.UUID) identity.Identity {
	return identity.Identity{TenantID: f.tenant, UserID: newID(), Departments: map[uuid.UUID]identity.Level{dept: identity.LevelPreparator}}
}

func (f *serviceFixture) of(tenant uuid.UUID, id identity.Identity) identity.Identity {
	id.TenantID = tenant
	return id
}

func body(t *testing.T, s string) client.Fields {
	t.Helper()
	var fields client.Fields
	require.NoError(t, json.Unmarshal([]byte(s), &fields))
	return fields
}

func (f *serviceFixture) create(t *testing.T, name string, extra string) clients.Result {
	t.Helper()
	res, err := f.svc.Create(f.ctx(f.tenant), f.admin(), nil, body(t, `{"name":"`+name+`","kind":"owner"`+extra+`}`))
	require.NoError(t, err)
	return res
}

func key(value, fingerprint string) *write.Key {
	return &write.Key{Value: value, Fingerprint: fingerprint}
}

type tally struct{ clients, lookups, events, audits, keys int }

func tallyOf(t *testing.T, tenant uuid.UUID) tally {
	t.Helper()
	var n tally
	for sql, into := range map[string]*int{
		`SELECT count(*) FROM client WHERE tenant_id = $1`:                &n.clients,
		`SELECT count(*) FROM contact_lookup WHERE tenant_id = $1`:        &n.lookups,
		`SELECT count(*) FROM outbox_events WHERE tenant_id = $1`:         &n.events,
		`SELECT count(*) FROM pending_audit_entries WHERE tenant_id = $1`: &n.audits,
		`SELECT count(*) FROM idempotency_key WHERE tenant_id = $1`:       &n.keys,
	} {
		require.NoError(t, admin(t).QueryRow(context.Background(), sql, tenant).Scan(into))
	}
	return n
}

func eventVersions(t *testing.T, tenant uuid.UUID) []int64 {
	t.Helper()
	_, payloads := outboxRows(t, tenant.String())
	var out []int64
	for _, p := range payloads {
		var ev struct {
			Payload struct {
				RecordVersion int64 `json:"record_version"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal([]byte(p), &ev))
		out = append(out, ev.Payload.RecordVersion)
	}
	slices.Sort(out)
	return out
}

func auditActions(t *testing.T, tenant uuid.UUID) []string {
	t.Helper()
	rows, err := admin(t).Query(context.Background(), `SELECT entry->>'entry_type' FROM pending_audit_entries WHERE tenant_id = $1`, tenant)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		require.NoError(t, rows.Scan(&a))
		out = append(out, a)
	}
	require.NoError(t, rows.Err())
	return out
}

func rowOf(t *testing.T, id uuid.UUID) (name string, version int64, protected *string) {
	t.Helper()
	require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT name, record_version, protected FROM client WHERE id = $1`, id).Scan(&name, &version, &protected))
	return name, version, protected
}

func codeNameOf(t *testing.T, err error) string {
	t.Helper()
	return codeOf(t, err).Name()
}

func TestAClientLivesItsWholeLifeThroughTheService(t *testing.T) {
	f := newServiceFixture(t, appPool(t))
	ctx, tenderAdmin := f.ctx(f.tenant), f.admin()

	created, err := f.svc.Create(ctx, tenderAdmin, nil, body(t, `{"name":"Acme","kind":"consultant","sector":"energy","packaging_rules":{"max_file_bytes":2097152},
		"contacts":[{"name":"Ann","email":"Ann@Acme.example"},{"name":"Bob","email":"bob@acme.example"}],"correspondence_addresses":["1 High Street"]}`))
	require.NoError(t, err)
	id := created.Client.ID

	name, version, protected := rowOf(t, id)
	assert.Equal(t, "Acme", name)
	assert.EqualValues(t, 1, version)
	require.NotNil(t, protected)
	assert.NotContains(t, strings.ToLower(*protected), "acme.example", "the stored object shows nothing of the contacts")
	assert.ElementsMatch(t, []string{
		fmt.Sprintf("v1:%x", sha256.Sum256([]byte("ann@acme.example"))), fmt.Sprintf("v1:%x", sha256.Sum256([]byte("bob@acme.example"))),
	}, hashesOf(t, f.tenant, id), "the lookup holds the keyed hash of each normalised address")

	var epoch int64
	require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT restore_epoch FROM service_state`).Scan(&epoch))
	_, payloads := outboxRows(t, f.tenant.String())
	require.Len(t, payloads, 1)
	var envelope struct {
		Subject string         `json:"subject"`
		Payload map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(payloads[0]), &envelope))
	ev := envelope.Payload
	assert.Equal(t, id.String(), envelope.Subject)
	assert.EqualValues(t, epoch, ev["restore_epoch"])
	assert.Equal(t, id.String(), ev["client_id"])
	assert.NotContains(t, payloads[0], "acme.example", "an event carries no contact")

	read, err := f.svc.Get(ctx, tenderAdmin, id)
	require.NoError(t, err)
	require.NotNil(t, read.Protected)
	assert.Equal(t, "Ann", read.Protected.Contacts[0].Name)
	assert.Equal(t, []string{"1 High Street"}, read.Protected.CorrespondenceAddresses)
	hidden, err := f.svc.Get(ctx, f.member(f.sys.Procurement), id)
	require.NoError(t, err)
	assert.Nil(t, hidden.Protected, "a Procurement user does not read contacts")
	shown, err := f.svc.Get(ctx, f.member(f.sys.Contracts), id)
	require.NoError(t, err)
	assert.NotNil(t, shown.Protected, "a Contracts user reads them")

	_, err = f.svc.Update(ctx, tenderAdmin, id, 1, body(t, `{"contacts":[{"name":"Cy","email":"cy@acme.example"}]}`))
	require.NoError(t, err)
	assert.Equal(t, []string{fmt.Sprintf("v1:%x", sha256.Sum256([]byte("cy@acme.example")))}, hashesOf(t, f.tenant, id), "the lookup is rewritten with the contacts")

	renamed, err := f.svc.Update(ctx, tenderAdmin, id, 2, body(t, `{"name":"Acme Ltd","sector":null}`))
	require.NoError(t, err)
	assert.Equal(t, "Acme Ltd", renamed.Client.Name)
	assert.Nil(t, renamed.Client.Sector)
	assert.Len(t, hashesOf(t, f.tenant, id), 1, "an edit of other fields leaves the lookup")
	assert.Equal(t, "Cy", renamed.Protected.Contacts[0].Name, "the contacts survive an edit that does not name them")

	archived, err := f.svc.Archive(ctx, tenderAdmin, id, 3)
	require.NoError(t, err)
	assert.NotNil(t, archived.Client.ArchivedAt)
	_, err = f.svc.Archive(ctx, tenderAdmin, id, 4)
	assert.Equal(t, "RECORD_ALREADY_ARCHIVED", codeNameOf(t, err))
	restored, err := f.svc.Restore(ctx, tenderAdmin, id, 4)
	require.NoError(t, err)
	assert.Nil(t, restored.Client.ArchivedAt)
	assert.EqualValues(t, 5, restored.Client.RecordVersion)

	assert.Equal(t, []int64{1, 2, 3, 4, 5}, eventVersions(t, f.tenant))
	assert.ElementsMatch(t, []string{
		"company_records.client.created", "company_records.client.updated", "company_records.client.updated",
		"company_records.client.archived", "company_records.client.restored",
	}, auditActions(t, f.tenant))
}

func TestAClientOfOneTenantIsInvisibleToAnotherAndNamesAreUniquePerTenant(t *testing.T) {
	f := newServiceFixture(t, appPool(t))
	mine := f.create(t, "Shared Name", "")
	other := newID()
	stranger := f.of(other, f.admin())

	_, err := f.svc.Get(f.ctx(other), stranger, mine.Client.ID)
	assert.Equal(t, "CLIENT_NOT_FOUND", codeNameOf(t, err))
	_, err = f.svc.Update(f.ctx(other), stranger, mine.Client.ID, 1, body(t, `{"name":"Taken over"}`))
	assert.Equal(t, "CLIENT_NOT_FOUND", codeNameOf(t, err))
	_, err = f.svc.Archive(f.ctx(other), stranger, mine.Client.ID, 1)
	assert.Equal(t, "CLIENT_NOT_FOUND", codeNameOf(t, err))
	page, err := f.svc.List(f.ctx(other), stranger, client.ListQuery{Limit: 10})
	require.NoError(t, err)
	assert.Empty(t, page.Items)

	theirs, err := f.svc.Create(f.ctx(other), stranger, nil, body(t, `{"name":"shared name","kind":"owner"}`))
	require.NoError(t, err, "the name is free in another tenant")
	assert.NotEqual(t, mine.Client.ID, theirs.Client.ID)
	name, version, _ := rowOf(t, mine.Client.ID)
	assert.Equal(t, "Shared Name", name)
	assert.EqualValues(t, 1, version)
}

func TestANameIsUniqueIgnoringCaseAndARefusedWriteLeavesNothing(t *testing.T) {
	f := newServiceFixture(t, appPool(t))
	first := f.create(t, "Acme", "")
	second := f.create(t, "Beta", "")
	before := tallyOf(t, f.tenant)

	_, err := f.svc.Create(f.ctx(f.tenant), f.admin(), key("key-taken-1", "fp-1"), body(t, `{"name":"ACME","kind":"owner"}`))
	assert.Equal(t, "CLIENT_NAME_TAKEN", codeNameOf(t, err))
	_, err = f.svc.Update(f.ctx(f.tenant), f.admin(), second.Client.ID, 1, body(t, `{"name":"acme"}`))
	assert.Equal(t, "CLIENT_NAME_TAKEN", codeNameOf(t, err))

	assert.Equal(t, before, tallyOf(t, f.tenant), "no row, no lookup, no event, no audit entry and no key")
	_, version, _ := rowOf(t, second.Client.ID)
	assert.EqualValues(t, 1, version)
	_, err = f.svc.Update(f.ctx(f.tenant), f.admin(), first.Client.ID, 1, body(t, `{"name":"ACME"}`))
	require.NoError(t, err, "a change of case alone is the client's own name")
}

func TestARepeatOfACreateKeyAnswersTheClientAsItStandsNowAndAnotherBodyIsRefused(t *testing.T) {
	f := newServiceFixture(t, appPool(t))
	ctx, admin := f.ctx(f.tenant), f.admin()
	k := key("key-repeat-1", "fingerprint-a")

	first, err := f.svc.Create(ctx, admin, k, body(t, `{"name":"Acme","kind":"owner"}`))
	require.NoError(t, err)
	assert.False(t, first.Replayed)
	_, err = f.svc.Update(ctx, admin, first.Client.ID, 1, body(t, `{"name":"Acme Ltd"}`))
	require.NoError(t, err)

	again, err := f.svc.Create(ctx, admin, k, body(t, `{"name":"Acme","kind":"owner"}`))
	require.NoError(t, err)
	assert.True(t, again.Replayed)
	assert.Equal(t, first.Client.ID, again.Client.ID)
	assert.Equal(t, "Acme Ltd", again.Client.Name, "the record as it stands now")

	_, err = f.svc.Create(ctx, admin, key("key-repeat-1", "fingerprint-b"), body(t, `{"name":"Other","kind":"owner"}`))
	assert.Equal(t, "IDEMPOTENCY_KEY_REUSED", codeNameOf(t, err))
	assert.Equal(t, 1, tallyOf(t, f.tenant).clients)
	assert.Equal(t, 1, tallyOf(t, f.tenant).keys)
}

func TestAnEditThatChangesNothingWritesNothing(t *testing.T) {
	f := newServiceFixture(t, appPool(t))
	created := f.create(t, "Acme", `,"sector":"energy","contacts":[{"name":"Ann","email":"a@acme.example"}]`)
	before := tallyOf(t, f.tenant)

	res, err := f.svc.Update(f.ctx(f.tenant), f.admin(), created.Client.ID, 1, body(t, `{"name":"Acme","sector":"energy","contacts":[{"name":"Ann","email":"a@acme.example"}]}`))

	require.NoError(t, err)
	assert.EqualValues(t, 1, res.Client.RecordVersion)
	assert.Equal(t, before, tallyOf(t, f.tenant))
	_, version, _ := rowOf(t, created.Client.ID)
	assert.EqualValues(t, 1, version)
}

func TestEveryFailingDependencyOfACreateLeavesNothingWritten(t *testing.T) {
	boom := errors.New("boom")
	down := errcode.New(errcode.EncryptionUnavailable, "")
	cases := []struct {
		name string
		set  func(f *serviceFixture)
		code string
	}{
		{"the key service cannot encrypt", func(f *serviceFixture) { f.crypto.encryptErr = down }, "ENCRYPTION_UNAVAILABLE"},
		{"the key service cannot hash", func(f *serviceFixture) { f.crypto.hashErr = down }, "ENCRYPTION_UNAVAILABLE"},
		{"the Catalog is down", func(f *serviceFixture) {
			f.depts.err = errcode.New(errcode.DepartmentsUnavailable, "")
		}, "DEPARTMENTS_UNAVAILABLE"},
		{"the contact lookup fails", func(f *serviceFixture) { f.faults.contacts = boom }, ""},
		{"the restore epoch cannot be read", func(f *serviceFixture) { f.faults.epoch = boom }, ""},
		{"the outbox fails", func(f *serviceFixture) { f.faults.outbox = boom }, ""},
		{"the audit entry fails", func(f *serviceFixture) { f.faults.audit = boom }, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newServiceFixture(t, appPool(t))
			c.set(f)

			_, err := f.svc.Create(f.ctx(f.tenant), f.member(f.sys.TenderBD), key("key-fault-1", "fp"),
				body(t, `{"name":"Acme","kind":"owner","contacts":[{"name":"Ann","email":"a@acme.example"}]}`))

			require.Error(t, err)
			if c.code != "" {
				assert.Equal(t, c.code, codeNameOf(t, err))
			} else {
				assert.ErrorIs(t, err, boom)
			}
			assert.Equal(t, tally{}, tallyOf(t, f.tenant))
		})
	}
}

func TestEveryFailingDependencyOfAnEditLeavesTheClientAsItWas(t *testing.T) {
	boom := errors.New("boom")
	cases := []struct {
		name string
		set  func(f *serviceFixture)
	}{
		{"the contact lookup fails", func(f *serviceFixture) { f.faults.contacts = boom }},
		{"the restore epoch cannot be read", func(f *serviceFixture) { f.faults.epoch = boom }},
		{"the outbox fails", func(f *serviceFixture) { f.faults.outbox = boom }},
		{"the audit entry fails", func(f *serviceFixture) { f.faults.audit = boom }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newServiceFixture(t, appPool(t))
			created := f.create(t, "Acme", `,"contacts":[{"name":"Ann","email":"a@acme.example"}]`)
			before := tallyOf(t, f.tenant)
			c.set(f)

			_, err := f.svc.Update(f.ctx(f.tenant), f.admin(), created.Client.ID, 1, body(t, `{"name":"Renamed","contacts":[{"name":"Bob","email":"b@acme.example"}]}`))

			assert.ErrorIs(t, err, boom)
			assert.Equal(t, before, tallyOf(t, f.tenant))
			name, version, _ := rowOf(t, created.Client.ID)
			assert.Equal(t, "Acme", name)
			assert.EqualValues(t, 1, version)
			assert.Len(t, hashesOf(t, f.tenant, created.Client.ID), 1)
		})
	}
}

func TestTheKeyServiceAndTheCatalogAreAskedOnlyWhereARequestNeedsThem(t *testing.T) {
	f := newServiceFixture(t, appPool(t))
	created := f.create(t, "Acme", `,"contacts":[{"name":"Ann","email":"a@acme.example"}]`)
	f.crypto.decryptErr = errcode.New(errcode.EncryptionUnavailable, "")

	_, err := f.svc.Get(f.ctx(f.tenant), f.admin(), created.Client.ID)
	assert.Equal(t, "ENCRYPTION_UNAVAILABLE", codeNameOf(t, err), "a reader of contacts needs the key service")
	res, err := f.svc.Get(f.ctx(f.tenant), f.member(f.sys.Procurement), created.Client.ID)
	require.NoError(t, err, "a caller who sees no contact does not")
	assert.Nil(t, res.Protected)
	_, err = f.svc.Update(f.ctx(f.tenant), f.admin(), created.Client.ID, 1, body(t, `{"name":"Renamed"}`))
	assert.Equal(t, "ENCRYPTION_UNAVAILABLE", codeNameOf(t, err), "a writer is shown the contacts, so an edit needs the key service")

	f.depts.err = errcode.New(errcode.DepartmentsUnavailable, "")
	_, err = f.svc.Get(f.ctx(f.tenant), f.member(f.sys.TenderBD), created.Client.ID)
	assert.Equal(t, "DEPARTMENTS_UNAVAILABLE", codeNameOf(t, err))
	f.crypto.decryptErr = nil
	_, err = f.svc.Get(f.ctx(f.tenant), f.admin(), created.Client.ID)
	assert.NoError(t, err, "a Tender Admin is decided by the role, with no Catalog call")
	page, err := f.svc.List(f.ctx(f.tenant), f.member(f.sys.TenderBD), client.ListQuery{Limit: 5})
	require.NoError(t, err, "a list needs neither")
	assert.Len(t, page.Items, 1)
}

func TestAnArchivedClientIsEditedAndStaysArchived(t *testing.T) {
	f := newServiceFixture(t, appPool(t))
	created := f.create(t, "Acme", "")
	archived, err := f.svc.Archive(f.ctx(f.tenant), f.admin(), created.Client.ID, 1)
	require.NoError(t, err)

	_, err = f.svc.Update(f.ctx(f.tenant), f.admin(), created.Client.ID, 2, body(t, `{"name":"Acme Holdings"}`))
	require.NoError(t, err, "LLD §2.1 item 9")

	got, err := f.svc.Get(f.ctx(f.tenant), f.admin(), created.Client.ID)
	require.NoError(t, err)
	assert.Equal(t, "Acme Holdings", got.Client.Name)
	require.NotNil(t, got.Client.ArchivedAt)
	assert.True(t, archived.Client.ArchivedAt.Equal(*got.Client.ArchivedAt))
}

func TestAClosedTenantRefusesEveryWrite(t *testing.T) {
	f := newServiceFixture(t, appPool(t))
	created := f.create(t, "Acme", "")
	archived := f.create(t, "Old Acme", "")
	_, err := f.svc.Archive(f.ctx(f.tenant), f.admin(), archived.Client.ID, 1)
	require.NoError(t, err)
	before := tallyOf(t, f.tenant)
	commitAs(t, "cr_app", f.tenant, func(tx pgx.Tx) { exec(t, tx, `INSERT INTO tenant_closure (tenant_id) VALUES ($1)`, f.tenant) })

	_, err = f.svc.Restore(f.ctx(f.tenant), f.admin(), archived.Client.ID, 2)
	assert.Equal(t, "TENANT_CLOSED", codeNameOf(t, err))
	_, err = f.svc.Create(f.ctx(f.tenant), f.admin(), key("key-closed-1", "fp"), body(t, `{"name":"Late","kind":"owner"}`))
	assert.Equal(t, "TENANT_CLOSED", codeNameOf(t, err))
	_, err = f.svc.Update(f.ctx(f.tenant), f.admin(), created.Client.ID, 1, body(t, `{"name":"Later"}`))
	assert.Equal(t, "TENANT_CLOSED", codeNameOf(t, err))
	_, err = f.svc.Archive(f.ctx(f.tenant), f.admin(), created.Client.ID, 1)
	assert.Equal(t, "TENANT_CLOSED", codeNameOf(t, err))

	assert.Equal(t, before, tallyOf(t, f.tenant))
	got, err := f.svc.Get(f.ctx(f.tenant), f.admin(), created.Client.ID)
	require.NoError(t, err, "a closed tenant is still read")
	assert.Equal(t, "Acme", got.Client.Name)
}

func TestARowOfAnotherTenantIsRefusedByTheDatabaseAndCounted(t *testing.T) {
	f := newServiceFixture(t, appPool(t))
	stranger := newID()

	_, err := f.svc.Create(f.ctx(stranger), f.admin(), nil, body(t, `{"name":"Acme","kind":"owner"}`))

	assert.Equal(t, "INTERNAL_ERROR", codeNameOf(t, err))
	assert.Equal(t, []string{"tenancy_violation"}, f.metrics.events)
	assert.Equal(t, tally{}, tallyOf(t, f.tenant))
	assert.Equal(t, tally{}, tallyOf(t, stranger))
}

func TestTwoEditorsOfOneClientAreOrderedByTheRowLockAndTheSecondIsToldToReadAgain(t *testing.T) {
	pool := longLockPool(t)
	f := newServiceFixture(t, pool)
	created := f.create(t, "Acme", "")
	id := created.Client.ID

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
		holdErr = postgres.NewTransactor(pool, port.NopMetrics{}).RunInTenantTx(context.Background(), f.tenant, func(ctx context.Context) error {
			if _, err := pgclient.NewStore(pool).Lock(ctx, f.tenant, id); err != nil {
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked

	results := make([]error, 2)
	for i, change := range []string{`{"name":"Alpha"}`, `{"region":"north"}`} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, results[i] = f.svc.Update(f.ctx(f.tenant), f.admin(), id, 1, body(t, change))
		}()
	}
	poll(t, "both edits blocked on the row lock", func() bool {
		var n int
		require.NoError(t, admin(t).QueryRow(context.Background(), `
			SELECT count(*) FROM pg_stat_activity
			WHERE datname = 'company_records' AND cardinality(pg_blocking_pids(pid)) > 0 AND query LIKE '%FOR UPDATE%'`).Scan(&n))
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
	_, version, _ := rowOf(t, id)
	assert.EqualValues(t, 2, version)
	assert.Equal(t, []int64{1, 2}, eventVersions(t, f.tenant), "one event for the edit that won")
}

func TestTwoCreatesOfOneNameLeaveOneClientAndTheLoserIsToldTheNameIsTaken(t *testing.T) {
	f := newServiceFixture(t, longLockPool(t))
	f.faults.pause = newPausedFirst(t)
	var wg sync.WaitGroup
	var firstErr, secondErr error
	var first clients.Result

	wg.Add(1)
	go func() {
		defer wg.Done()
		first, firstErr = f.svc.Create(f.ctx(f.tenant), f.admin(), key("key-race-a1", "fp-a"), body(t, `{"name":"Acme","kind":"owner"}`))
	}()
	<-f.faults.pause.reached
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, secondErr = f.svc.Create(f.ctx(f.tenant), f.admin(), key("key-race-b1", "fp-b"), body(t, `{"name":"acme","kind":"owner"}`))
	}()
	waitForBlockedBackend(t, "INSERT INTO client")
	f.faults.pause.let()
	wg.Wait()

	require.NoError(t, firstErr)
	assert.Equal(t, "CLIENT_NAME_TAKEN", codeNameOf(t, secondErr))
	n := tallyOf(t, f.tenant)
	assert.Equal(t, tally{clients: 1, events: 1, audits: 1, keys: 1}, n)
	name, _, _ := rowOf(t, first.Client.ID)
	assert.Equal(t, "Acme", name)
}

func TestAConcurrentRepeatOfOneKeyReplaysTheFirstRequest(t *testing.T) {
	f := newServiceFixture(t, longLockPool(t))
	f.faults.pause = newPausedFirst(t)
	k := key("key-race-same", "fp-same")
	var wg sync.WaitGroup
	var firstErr, repeatErr error
	var first, repeat clients.Result

	wg.Add(1)
	go func() {
		defer wg.Done()
		first, firstErr = f.svc.Create(f.ctx(f.tenant), f.admin(), k, body(t, `{"name":"Acme","kind":"owner"}`))
	}()
	<-f.faults.pause.reached
	wg.Add(1)
	go func() {
		defer wg.Done()
		repeat, repeatErr = f.svc.Create(f.ctx(f.tenant), f.admin(), k, body(t, `{"name":"Acme","kind":"owner"}`))
	}()
	waitForBlockedBackend(t, "INSERT INTO client")
	f.faults.pause.let()
	wg.Wait()

	require.NoError(t, firstErr)
	require.NoError(t, repeatErr)
	assert.False(t, first.Replayed)
	assert.True(t, repeat.Replayed)
	assert.Equal(t, first.Client.ID, repeat.Client.ID)
	assert.Equal(t, tally{clients: 1, events: 1, audits: 1, keys: 1}, tallyOf(t, f.tenant))
}

func TestTheListPagesByNameInsideTheTenant(t *testing.T) {
	f := newServiceFixture(t, appPool(t))
	for _, n := range []string{"beta", "Alpha", "gamma"} {
		f.create(t, n, "")
	}
	other := newID()
	_, err := f.svc.Create(f.ctx(other), f.of(other, f.admin()), nil, body(t, `{"name":"Aardvark","kind":"owner"}`))
	require.NoError(t, err)

	page, err := f.svc.List(f.ctx(f.tenant), f.admin(), client.ListQuery{Limit: 2})
	require.NoError(t, err)
	require.NotNil(t, page.Next)
	rest, err := f.svc.List(f.ctx(f.tenant), f.admin(), client.ListQuery{Limit: 2, After: page.Next})
	require.NoError(t, err)

	var names []string
	for _, c := range append(page.Items, rest.Items...) {
		names = append(names, c.Name)
	}
	assert.Equal(t, []string{"Alpha", "beta", "gamma"}, names)
	assert.Nil(t, rest.Next)
}
