//go:build integration

package postgres_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/privacy"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/vendors"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

// hookedCrypto is the key service of the privacy service, which counts its encryptions and may stop at one.
type hookedCrypto struct {
	*testCrypto
	encrypts  atomic.Int32
	onEncrypt func(n int32)
}

func (c *hookedCrypto) Encrypt(ctx context.Context, tenantID uuid.UUID, table string, rowID uuid.UUID, plaintext []byte) (string, error) {
	n := c.encrypts.Add(1)
	if c.onEncrypt != nil {
		c.onEncrypt(n)
	}
	return c.testCrypto.Encrypt(ctx, tenantID, table, rowID, plaintext)
}

type privacyFixture struct {
	*serviceFixture
	vendors *vendors.Service
	privacy *privacy.Service
	keys    *hookedCrypto
}

func newPrivacyFixture(t *testing.T) *privacyFixture {
	t.Helper()
	pool := appPool(t)
	base := newServiceFixture(t, pool)
	enq, err := audittrail.NewEnqueuer(auditConfig(t), nopLog{})
	require.NoError(t, err)
	clock := fixedClock{at: time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)}
	runner := write.NewRunner(postgres.NewTransactor(pool, base.metrics), pgidem.NewStore(pool, clock), clock)
	f := &privacyFixture{serviceFixture: base, keys: &hookedCrypto{testCrypto: &testCrypto{}}}
	f.vendors = vendors.New(vendors.Deps{
		Run: runner, Store: pgvendor.NewStore(pool), Trades: pgtrade.NewStore(pool), Contacts: pgcontact.NewStore(),
		Epoch: pgstate.NewStore(pool), Outbox: postgres.NewOutbox(), Audit: audittrail.New(enq, 0), Crypto: base.crypto,
		Documents: &testDocuments{}, Departments: base.depts, Clock: clock,
	})
	f.privacy = privacy.New(privacy.Deps{
		Run: runner, Finder: pgcontact.NewFinder(pool), Clients: pgclient.NewStore(pool), Vendors: pgvendor.NewStore(pool),
		Contacts: faultyContacts{pgcontact.NewStore(), base.faults}, Epoch: faultyEpoch{pgstate.NewStore(pool), base.faults},
		Outbox: faultyOutbox{postgres.NewOutbox(), base.faults}, Audit: faultyAudit{audittrail.New(enq, 0), base.faults},
		Crypto: f.keys, Clock: clock, ClientPages: pgclient.NewStore(pool), VendorPages: pgvendor.NewStore(pool),
	})
	return f
}

func (f *privacyFixture) owner(tenant uuid.UUID) identity.Identity {
	return identity.Identity{TenantID: tenant, UserID: newID(), Roles: []string{identity.RoleTenantAdmin}}
}

func (f *privacyFixture) vendor(t *testing.T, tenant uuid.UUID, name, contacts string) uuid.UUID {
	t.Helper()
	proc := identity.Identity{TenantID: tenant, UserID: newID(), Departments: map[uuid.UUID]identity.Level{f.sys.Procurement: identity.LevelPreparator}}
	fields := vbody(t, `{"name":"`+name+`","contacts":`+contacts+`,"notes":"pays late"}`)
	res, err := f.vendors.Create(f.ctx(tenant), proc, *key("key-"+uuid.NewString(), "fp-"+name), fields)
	require.NoError(t, err)
	return res.Vendor.ID
}

func shaOf(version int, address string) string {
	return fmt.Sprintf("v%d:%x", version, sha256.Sum256([]byte(address)))
}

func (f *privacyFixture) request(email string) privacy.Request {
	return privacy.Request{Email: email, Basis: "data_subject_request", Reference: "DSR-2030-1"}
}

const (
	annBob  = `,"contacts":[{"name":"Ann","email":"Ann@Acme.example"},{"name":"Bob","email":"bob@acme.example"}]`
	bobOnly = `,"contacts":[{"name":"Bob","email":"bob@acme.example"}]`
	annOnly = `,"contacts":[{"name":"Ann","email":"ann@acme.example"}]`
)

// entryTexts are the audit entries of a tenant as stored.
func entryTexts(t *testing.T, tenant uuid.UUID) []string {
	t.Helper()
	rows, err := admin(t).Query(context.Background(), `SELECT entry::text FROM pending_audit_entries WHERE tenant_id = $1`, tenant)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		out = append(out, s)
	}
	require.NoError(t, rows.Err())
	return out
}

func entriesOf(t *testing.T, tenant uuid.UUID, entryType string) []string {
	t.Helper()
	var out []string
	for _, e := range entryTexts(t, tenant) {
		if strings.Contains(e, `"`+audittrail.EntryTypePrefix+entryType+`"`) {
			out = append(out, e)
		}
	}
	return out
}

func (f *privacyFixture) contactsOf(t *testing.T, tenant, id uuid.UUID) []string {
	t.Helper()
	res, err := f.svc.Get(f.ctx(tenant), identity.Identity{TenantID: tenant, UserID: newID(), Roles: []string{identity.RoleTenderAdmin}}, id)
	require.NoError(t, err)
	require.NotNil(t, res.Protected)
	var out []string
	for _, c := range res.Protected.Contacts {
		out = append(out, c.Name)
	}
	return out
}

func TestAnErasureRemovesTheContactFromEveryRecordOfTheTenantAndOnlyFromThisTenant(t *testing.T) {
	f := newPrivacyFixture(t)
	withAnn := f.create(t, "Acme", annBob).Client.ID
	onlyBob := f.create(t, "Bolt", bobOnly).Client.ID
	vend := f.vendor(t, f.tenant, "Beta", `[{"name":"Ann","email":"ann@acme.example"}]`)
	stranger := newID()
	theirs, err := f.svc.Create(f.ctx(stranger), f.of(stranger, f.admin()), nil, body(t, `{"name":"Acme","kind":"owner"`+annOnly+`}`))
	require.NoError(t, err)
	_, eventsBefore := outboxRows(t, f.tenant.String())

	got, err := f.privacy.Erase(f.ctx(f.tenant), f.owner(f.tenant), f.request("  Ann@ACME.example "))

	require.NoError(t, err)
	assert.Equal(t, []privacy.Ref{{Kind: port.KindClient, ID: withAnn}, {Kind: port.KindVendor, ID: vend}}, got)
	_, version, _ := rowOf(t, withAnn)
	assert.EqualValues(t, 2, version)
	assert.Equal(t, []string{"Bob"}, f.contactsOf(t, f.tenant, withAnn))
	assert.Equal(t, []string{shaOf(1, "bob@acme.example")}, hashesOf(t, f.tenant, withAnn))
	_, vendorVersion, _, _ := vendorRowOf(t, vend)
	assert.EqualValues(t, 2, vendorVersion)
	assert.Empty(t, hashesOf(t, f.tenant, vend))
	gotVendor, err := f.vendors.Get(f.ctx(f.tenant), f.owner(f.tenant), vend)
	require.NoError(t, err)
	assert.Empty(t, gotVendor.Protected.Contacts)
	assert.Equal(t, "pays late", *gotVendor.Protected.Notes, "the rest of the record is kept")
	_, bobVersion, _ := rowOf(t, onlyBob)
	assert.EqualValues(t, 1, bobVersion, "a record the person is not in is not touched")
	_, theirVersion, _ := rowOf(t, theirs.Client.ID)
	assert.EqualValues(t, 1, theirVersion, "another tenant's record is not touched")
	assert.Equal(t, []string{shaOf(1, "ann@acme.example")}, hashesOf(t, stranger, theirs.Client.ID))

	_, events := outboxRows(t, f.tenant.String())
	require.Len(t, events, len(eventsBefore)+2, "one change event per record")
	for _, e := range events {
		assert.NotContains(t, strings.ToLower(e), "acme.example")
	}
	require.Len(t, entriesOf(t, f.tenant, "privacy.contact_erasure"), 1)
	assert.Len(t, entriesOf(t, f.tenant, "client.contact_erased"), 1)
	assert.Len(t, entriesOf(t, f.tenant, "vendor.contact_erased"), 1)
	request := entriesOf(t, f.tenant, "privacy.contact_erasure")[0]
	assert.Contains(t, request, shaOf(1, "ann@acme.example"), "the entry carries the keyed hash for a restore replay")
	assert.Contains(t, request, "DSR-2030-1")
	for _, e := range entryTexts(t, f.tenant) {
		assert.NotContains(t, strings.ToLower(e), "acme.example", "no entry holds the address")
	}
}

func TestAnErasureFindsAContactHashedUnderAnOlderKeyVersion(t *testing.T) {
	f := newPrivacyFixture(t)
	id := f.create(t, "Acme", annBob).Client.ID
	_, err := admin(t).Exec(context.Background(), `UPDATE contact_lookup SET email_hmac = 'v0:' || substr(email_hmac, 4) WHERE client_id = $1`, id)
	require.NoError(t, err)

	got, err := f.privacy.Erase(f.ctx(f.tenant), f.owner(f.tenant), f.request("ann@acme.example"))

	require.NoError(t, err)
	assert.Equal(t, []privacy.Ref{{Kind: port.KindClient, ID: id}}, got)
	assert.Equal(t, []string{"Bob"}, f.contactsOf(t, f.tenant, id))
	assert.Equal(t, []string{shaOf(1, "bob@acme.example")}, hashesOf(t, f.tenant, id), "the remaining hashes are under the latest version")
}

func TestAnErasureOfAnAddressNoRecordHoldsWritesOnlyTheRequestEntry(t *testing.T) {
	f := newPrivacyFixture(t)
	f.create(t, "Acme", bobOnly)
	before := tallyOf(t, f.tenant)

	got, err := f.privacy.Erase(f.ctx(f.tenant), f.owner(f.tenant), f.request("nobody@acme.example"))

	require.NoError(t, err)
	assert.Empty(t, got)
	after := tallyOf(t, f.tenant)
	assert.Equal(t, before.events, after.events)
	assert.Equal(t, before.audits+1, after.audits)
}

func TestAnErasureOnAnEmptyLookupRecordsAHashThatAReplayRemovesARestoredContactBy(t *testing.T) {
	f := newPrivacyFixture(t)

	got, err := f.privacy.Erase(f.ctx(f.tenant), f.owner(f.tenant), f.request("Ann@Acme.example"))

	require.NoError(t, err)
	assert.Empty(t, got)
	hash := shaOf(1, "ann@acme.example")
	entries := entriesOf(t, f.tenant, "privacy.contact_erasure")
	require.Len(t, entries, 1)
	require.Contains(t, entries[0], hash)

	// A restore brings back a record that held the address before the request.
	restored := f.create(t, "Acme", annBob).Client.ID
	changed, err := f.privacy.Reapply(f.ctx(f.tenant), f.tenant, []string{hash})

	require.NoError(t, err)
	assert.Equal(t, 1, changed)
	assert.Equal(t, []string{"Bob"}, f.contactsOf(t, f.tenant, restored))
}

func TestAnAccessRequestReadsTheMatchingContactsAndWritesOnlyItsEntry(t *testing.T) {
	f := newPrivacyFixture(t)
	c := f.create(t, "Acme", annBob).Client.ID
	f.create(t, "Bolt", bobOnly)
	vend := f.vendor(t, f.tenant, "Beta", `[{"name":"Ann Vendor","email":"ANN@acme.example","phone":"555"}]`)
	before := tallyOf(t, f.tenant)

	got, err := f.privacy.Access(f.ctx(f.tenant), f.owner(f.tenant), f.request("ann@acme.example"))

	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, privacy.Ref{Kind: port.KindClient, ID: c}, got[0].Ref)
	assert.Equal(t, "Acme", got[0].Name)
	assert.Equal(t, "Ann", got[0].Contact.Name)
	assert.Equal(t, privacy.Ref{Kind: port.KindVendor, ID: vend}, got[1].Ref)
	assert.Equal(t, "Ann Vendor", got[1].Contact.Name)
	assert.Equal(t, "555", got[1].Contact.Phone)
	after := tallyOf(t, f.tenant)
	assert.Equal(t, before.events, after.events)
	assert.Equal(t, before.audits+1, after.audits)
	assert.Len(t, entriesOf(t, f.tenant, "privacy.contact_access"), 1)
	_, version, _ := rowOf(t, c)
	assert.EqualValues(t, 1, version)
	for _, e := range entriesOf(t, f.tenant, "privacy.contact_access") {
		assert.NotContains(t, strings.ToLower(e), "acme.example")
	}
}

func TestACallerWhoIsNotATenantAdminChangesAndReadsNothing(t *testing.T) {
	f := newPrivacyFixture(t)
	f.create(t, "Acme", annBob)
	before := tallyOf(t, f.tenant)

	_, err := f.privacy.Erase(f.ctx(f.tenant), f.admin(), f.request("ann@acme.example"))
	assert.Equal(t, "ROLE_INSUFFICIENT", codeNameOf(t, err))
	_, err = f.privacy.Access(f.ctx(f.tenant), f.admin(), f.request("ann@acme.example"))
	assert.Equal(t, "ROLE_INSUFFICIENT", codeNameOf(t, err))

	assert.Equal(t, before, tallyOf(t, f.tenant))
}

func TestARecordWriteThatFailsLeavesTheRecordAsItWasAndTheRequestEntryOnTheTrail(t *testing.T) {
	f := newPrivacyFixture(t)
	id := f.create(t, "Acme", annBob).Client.ID
	before := tallyOf(t, f.tenant)
	f.faults.contacts = errors.New("lookup write failed")

	_, err := f.privacy.Erase(f.ctx(f.tenant), f.owner(f.tenant), f.request("ann@acme.example"))

	require.Error(t, err)
	_, version, _ := rowOf(t, id)
	assert.EqualValues(t, 1, version)
	assert.Equal(t, []string{"Ann", "Bob"}, f.contactsOf(t, f.tenant, id))
	assert.Len(t, hashesOf(t, f.tenant, id), 2)
	after := tallyOf(t, f.tenant)
	assert.Equal(t, before.events, after.events)
	assert.Equal(t, before.audits+1, after.audits, "the request entry stays, the record's own is rolled back")
}

func TestAFailedRecordWriteKeepsThatRecordAndLeavesTheOnesAlreadyErasedAndTheRequestEntry(t *testing.T) {
	cases := map[string]func(f *faults, err error){
		"the lookup write": func(f *faults, err error) { f.contacts = err },
		"the event":        func(f *faults, err error) { f.outbox = err },
		"the record entry": func(f *faults, err error) { f.audit = err },
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			f := newPrivacyFixture(t)
			first := f.create(t, "Acme", annBob).Client.ID
			second := f.vendor(t, f.tenant, "Beta", `[{"name":"Ann","email":"ann@acme.example"}]`)
			_, _, sealedBefore, _ := vendorRowOf(t, second)
			before := tallyOf(t, f.tenant)
			boom := errors.New("boom")
			set(f.faults, boom)
			f.faults.only = second.String()

			got, err := f.privacy.Erase(f.ctx(f.tenant), f.owner(f.tenant), f.request("ann@acme.example"))

			require.ErrorIs(t, err, boom)
			assert.Empty(t, got)
			_, firstVersion, _ := rowOf(t, first)
			assert.EqualValues(t, 2, firstVersion, "the record erased before the failure stays erased")
			assert.Equal(t, []string{"Bob"}, f.contactsOf(t, f.tenant, first))
			_, version, sealedAfter, _ := vendorRowOf(t, second)
			assert.EqualValues(t, 1, version)
			assert.Equal(t, sealedBefore, sealedAfter)
			assert.Equal(t, []string{shaOf(1, "ann@acme.example")}, hashesOf(t, f.tenant, second))
			after := tallyOf(t, f.tenant)
			assert.Equal(t, before.events+1, after.events, "only the first record's event")
			assert.Equal(t, before.audits+2, after.audits, "the request entry and the first record's entry")
			assert.Len(t, entriesOf(t, f.tenant, "privacy.contact_erasure"), 1)
			assert.Len(t, entriesOf(t, f.tenant, "client.contact_erased"), 1)
			assert.Empty(t, entriesOf(t, f.tenant, "vendor.contact_erased"))
		})
	}
}

func TestARecordThatChangesBetweenItsReadAndItsLockIsReadAgainAndErased(t *testing.T) {
	f := newPrivacyFixture(t)
	id := f.create(t, "Acme", annBob).Client.ID
	reached, release := make(chan struct{}), make(chan struct{})
	f.keys.onEncrypt = func(n int32) {
		if n != 1 {
			return
		}
		close(reached)
		select {
		case <-release:
		case <-time.After(time.Minute):
		}
	}
	type outcome struct {
		got []privacy.Ref
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		got, err := f.privacy.Erase(f.ctx(f.tenant), f.owner(f.tenant), f.request("ann@acme.example"))
		done <- outcome{got, err}
	}()
	select {
	case <-reached:
	case <-time.After(time.Minute):
		t.Fatal("the erasure never reached its encryption")
	}

	_, err := f.svc.Update(f.ctx(f.tenant), f.admin(), id, 1, body(t, `{"name":"Acme Renamed"}`))
	require.NoError(t, err)
	close(release)

	var out outcome
	select {
	case out = <-done:
	case <-time.After(time.Minute):
		t.Fatal("the erasure never finished")
	}
	require.NoError(t, out.err)
	assert.Equal(t, []privacy.Ref{{Kind: port.KindClient, ID: id}}, out.got)
	name, version, _ := rowOf(t, id)
	assert.Equal(t, "Acme Renamed", name, "the other write is kept")
	assert.EqualValues(t, 3, version)
	assert.Equal(t, []string{"Bob"}, f.contactsOf(t, f.tenant, id))
	assert.EqualValues(t, 2, f.keys.encrypts.Load(), "the record was sealed again after the other write")
}

func TestAReappliedErasureRemovesTheContactByItsStoredHashAndWritesNoRequestEntry(t *testing.T) {
	f := newPrivacyFixture(t)
	withAnn := f.create(t, "Acme", annBob).Client.ID
	onlyBob := f.create(t, "Bolt", bobOnly).Client.ID
	vend := f.vendor(t, f.tenant, "Beta", `[{"name":"Ann","email":"ann@acme.example"}]`)
	before := tallyOf(t, f.tenant)
	_, eventsBefore := outboxRows(t, f.tenant.String())

	changed, err := f.privacy.Reapply(f.ctx(f.tenant), f.tenant, []string{shaOf(1, "ann@acme.example")})

	require.NoError(t, err)
	assert.Equal(t, 2, changed)
	assert.Equal(t, []string{"Bob"}, f.contactsOf(t, f.tenant, withAnn))
	_, version, _ := rowOf(t, withAnn)
	assert.EqualValues(t, 2, version)
	_, vendorVersion, _, _ := vendorRowOf(t, vend)
	assert.EqualValues(t, 2, vendorVersion)
	_, bobVersion, _ := rowOf(t, onlyBob)
	assert.EqualValues(t, 1, bobVersion, "a record the hash is not in is not touched")
	_, events := outboxRows(t, f.tenant.String())
	assert.Len(t, events, len(eventsBefore)+2, "one change event per record")
	assert.Len(t, entriesOf(t, f.tenant, "client.contact_erased"), 1)
	assert.Len(t, entriesOf(t, f.tenant, "vendor.contact_erased"), 1)
	assert.Empty(t, entriesOf(t, f.tenant, "privacy.contact_erasure"), "the request entry is Audit Log's already (LLD §9.1 step 5)")
	assert.Equal(t, before.audits+2, tallyOf(t, f.tenant).audits)
}

func TestAReappliedErasureFromAJobContextFindsTheTenantsRecords(t *testing.T) {
	f := newPrivacyFixture(t)
	withAnn := f.create(t, "Acme", annBob).Client.ID

	changed, err := f.privacy.Reapply(context.Background(), f.tenant, []string{shaOf(1, "ann@acme.example")})

	require.NoError(t, err)
	assert.Equal(t, 1, changed, "the restore repair's context carries no request identity (LLD §9.1 step 5)")
	assert.Equal(t, []string{"Bob"}, f.contactsOf(t, f.tenant, withAnn))
}

func TestAReappliedErasureOfARecordAlreadyErasedChangesNothing(t *testing.T) {
	f := newPrivacyFixture(t)
	id := f.create(t, "Acme", annBob).Client.ID
	hashes := []string{shaOf(1, "ann@acme.example")}
	_, err := f.privacy.Reapply(f.ctx(f.tenant), f.tenant, hashes)
	require.NoError(t, err)
	before := tallyOf(t, f.tenant)

	changed, err := f.privacy.Reapply(f.ctx(f.tenant), f.tenant, hashes)

	require.NoError(t, err)
	assert.Zero(t, changed)
	assert.Equal(t, before, tallyOf(t, f.tenant))
	_, version, _ := rowOf(t, id)
	assert.EqualValues(t, 2, version)
}

func TestAReappliedErasureOfAnotherTenantsHashChangesNothing(t *testing.T) {
	f := newPrivacyFixture(t)
	id := f.create(t, "Acme", annBob).Client.ID
	stranger := newID()

	changed, err := f.privacy.Reapply(f.ctx(stranger), stranger, []string{shaOf(1, "ann@acme.example")})

	require.NoError(t, err)
	assert.Zero(t, changed)
	_, version, _ := rowOf(t, id)
	assert.EqualValues(t, 1, version)
}

func TestAReappliedErasureReachesContactsRestoredUnderAnOlderKeyVersionThanItRecorded(t *testing.T) {
	f := newPrivacyFixture(t)
	withAnn := f.create(t, "Acme", annBob).Client.ID
	onlyBob := f.create(t, "Bolt", bobOnly).Client.ID
	vend := f.vendor(t, f.tenant, "Beta", `[{"name":"Ann","email":"ann@acme.example"}]`)

	// The restored rows hold version 1; the erasure recorded after the restore point hashed at version 2.
	changed, err := f.privacy.Reapply(f.ctx(f.tenant), f.tenant, []string{shaOf(2, "ann@acme.example")})

	require.NoError(t, err)
	assert.Equal(t, 2, changed)
	assert.Equal(t, []string{"Bob"}, f.contactsOf(t, f.tenant, withAnn))
	assert.Empty(t, hashesOf(t, f.tenant, vend))
	_, bobVersion, _ := rowOf(t, onlyBob)
	assert.EqualValues(t, 1, bobVersion)
}

func TestAReappliedErasureReachesEveryRecordWhenOnlySomeWereRehashedAtTheRestorePoint(t *testing.T) {
	f := newPrivacyFixture(t)
	behind := f.create(t, "Acme", annBob).Client.ID
	rehashed := f.create(t, "Bolt", annOnly).Client.ID
	_, err := admin(t).Exec(context.Background(), `UPDATE contact_lookup SET email_hmac = $2 WHERE client_id = $1`,
		rehashed, shaOf(2, "ann@acme.example"))
	require.NoError(t, err)

	changed, err := f.privacy.Reapply(f.ctx(f.tenant), f.tenant, []string{shaOf(2, "ann@acme.example")})

	require.NoError(t, err)
	assert.Equal(t, 2, changed)
	assert.Equal(t, []string{"Bob"}, f.contactsOf(t, f.tenant, behind))
	assert.Empty(t, f.contactsOf(t, f.tenant, rehashed))
}

func TestAClosedTenantRefusesAnErasureAndChangesNoRecord(t *testing.T) {
	f := newPrivacyFixture(t)
	id := f.create(t, "Acme", annBob).Client.ID
	before := tallyOf(t, f.tenant)
	commitAs(t, "cr_app", f.tenant, func(tx pgx.Tx) { exec(t, tx, `INSERT INTO tenant_closure (tenant_id) VALUES ($1)`, f.tenant) })

	_, err := f.privacy.Erase(f.ctx(f.tenant), f.owner(f.tenant), f.request("ann@acme.example"))

	assert.Equal(t, "TENANT_CLOSED", codeNameOf(t, err))
	after := tallyOf(t, f.tenant)
	assert.Equal(t, before.events, after.events)
	assert.Equal(t, before.lookups, after.lookups)
	assert.Equal(t, before.audits+1, after.audits, "the refused request is on the trail, no record entry is")
	_, version, _ := rowOf(t, id)
	assert.EqualValues(t, 1, version)
}
