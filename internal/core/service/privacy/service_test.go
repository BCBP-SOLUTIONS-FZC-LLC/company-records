package privacy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/contact"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/vendor"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port/mocks"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

var (
	tenant  = uuid.MustParse("00000000-0000-7000-8000-0000000000a1")
	actor   = uuid.MustParse("00000000-0000-7000-8000-0000000000a2")
	rowID   = uuid.MustParse("00000000-0000-7000-8000-0000000000b1")
	reqID   = uuid.MustParse("00000000-0000-7000-8000-0000000000c1")
	tradeID = uuid.MustParse("00000000-0000-7000-8000-0000000000e1")

	now   = time.Date(2030, 5, 6, 7, 8, 9, 123456789, time.UTC)
	stamp = now.Truncate(time.Microsecond)
	older = time.Date(2029, 1, 2, 3, 4, 5, 0, time.UTC)

	tenantAdmin = identity.Identity{TenantID: tenant, UserID: actor, Roles: []string{identity.RoleTenantAdmin}}
	tenantOwner = identity.Identity{TenantID: tenant, UserID: actor, Roles: []string{identity.RoleTenantOwner}}
	tenderAdmin = identity.Identity{TenantID: tenant, UserID: actor, Roles: []string{identity.RoleTenderAdmin}}

	ann = contact.Contact{Name: "Ann", Email: "Ann@Acme.example", Phone: "123"}
	bob = contact.Contact{Name: "Bob", Email: "bob@acme.example"}

	asked = Request{Email: "  ann@ACME.example ", Basis: "data_subject_request", Reference: "DSR-2030-1"}
)

const annAddress = "ann@acme.example"

type fixedClock struct{}

func (fixedClock) Now() time.Time { return now }

// fakeCrypto seals under the table and row id it is given and opens only under the same. Every call is recorded in
// the order of the fixture.
type fakeCrypto struct {
	order                                       *[]string
	encryptErr, decryptErr, hashErr, versionErr error
	// damaged is what a decrypt of a row's object answers.
	damaged map[uuid.UUID]error
}

func (c *fakeCrypto) Encrypt(_ context.Context, tenantID uuid.UUID, table string, id uuid.UUID, plaintext []byte) (string, error) {
	*c.order = append(*c.order, "encrypt")
	if c.encryptErr != nil {
		return "", c.encryptErr
	}
	return fmt.Sprintf("ct|%s|%s|%s", table, id, plaintext), nil
}

func (c *fakeCrypto) Decrypt(_ context.Context, tenantID uuid.UUID, items []port.Protected) ([][]byte, error) {
	*c.order = append(*c.order, "decrypt")
	if c.decryptErr != nil {
		return nil, c.decryptErr
	}
	if err := c.damaged[items[0].RowID]; err != nil {
		return nil, err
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
	return hashOf(keyVersion, value), nil
}

func (c *fakeCrypto) LatestKeyVersion(context.Context, uuid.UUID) (int, error) {
	*c.order = append(*c.order, "key-version")
	return 3, c.versionErr
}

type fix struct {
	t        *testing.T
	order    []string
	tx       *mocks.MockTransactor
	finder   *mocks.MockContactFinder
	clients  *mocks.MockClientStore
	vendors  *mocks.MockVendorStore
	contacts *mocks.MockContactLookup
	epoch    *mocks.MockRestoreEpoch
	outbox   *mocks.MockOutbox
	audit    *mocks.MockAuditTrail
	crypto   *fakeCrypto
	svc      *Service
	events   []port.Event
	entries  []port.AuditEntry
	cpages   *mocks.MockClientPager
	vpages   *mocks.MockVendorPager

	// What the next calls answer: the epoch read in order, the outbox, and the audit trail by action.
	epochErrs []error
	outboxErr error
	auditErrs map[string]error
}

func newFix(t *testing.T) *fix {
	t.Helper()
	ctrl := gomock.NewController(t)
	f := &fix{
		t: t, tx: mocks.NewMockTransactor(ctrl), finder: mocks.NewMockContactFinder(ctrl), clients: mocks.NewMockClientStore(ctrl),
		vendors: mocks.NewMockVendorStore(ctrl), contacts: mocks.NewMockContactLookup(ctrl), epoch: mocks.NewMockRestoreEpoch(ctrl),
		outbox: mocks.NewMockOutbox(ctrl), audit: mocks.NewMockAuditTrail(ctrl), auditErrs: map[string]error{},
	}
	f.crypto = &fakeCrypto{order: &f.order}
	f.cpages, f.vpages = mocks.NewMockClientPager(ctrl), mocks.NewMockVendorPager(ctrl)
	f.svc = New(Deps{
		Run: write.NewRunner(f.tx, mocks.NewMockIdempotencyStore(ctrl), fixedClock{}), Finder: f.finder, Clients: f.clients,
		Vendors: f.vendors, Contacts: f.contacts, Epoch: f.epoch, Outbox: f.outbox, Audit: f.audit, Crypto: f.crypto, Clock: fixedClock{},
		ClientPages: f.cpages, VendorPages: f.vpages,
	})
	f.svc.newID = func() uuid.UUID { return reqID }
	f.tx.EXPECT().RunInTx(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
		f.mark("begin")
		defer f.mark("end")
		return fn(ctx)
	}).AnyTimes()
	f.tx.EXPECT().ForTenant(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, id uuid.UUID) context.Context {
		return context.WithValue(ctx, scopedKey{}, id)
	}).AnyTimes()
	f.epoch.EXPECT().Current(gomock.Any()).DoAndReturn(func(context.Context) (int64, error) {
		if len(f.epochErrs) == 0 {
			return 7, nil
		}
		err := f.epochErrs[0]
		f.epochErrs = f.epochErrs[1:]
		return 7, err
	}).AnyTimes()
	f.outbox.EXPECT().Enqueue(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, evs ...port.Event) error {
		f.mark("event")
		if f.outboxErr != nil {
			return f.outboxErr
		}
		f.events = append(f.events, evs...)
		return nil
	}).AnyTimes()
	f.audit.EXPECT().Record(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, e port.AuditEntry) error {
		f.mark("audit:" + e.Action)
		if err := f.auditErrs[e.Action]; err != nil {
			return err
		}
		f.entries = append(f.entries, e)
		return nil
	}).AnyTimes()
	return f
}

func (f *fix) mark(step string) { f.order = append(f.order, step) }

// versions makes the lookup hold hashes under these key versions.
func (f *fix) versions(v ...int) {
	f.finder.EXPECT().KeyVersions(gomock.Any(), tenant).Return(v, nil).MinTimes(1).MaxTimes(2)
}

// found makes the lookup name these records for the hashes of the address under each version.
func (f *fix) found(hashes []string, refs ...port.RecordRef) {
	f.finder.EXPECT().Find(gomock.Any(), tenant, hashes).Return(refs, nil)
}

func (f *fix) updatedClient(got *client.Client) {
	f.clients.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, c client.Client) error {
		f.mark("update")
		*got = c
		return nil
	})
}

func (f *fix) replaced(kind string, id uuid.UUID, hashes []string) {
	f.contacts.EXPECT().Replace(gomock.Any(), tenant, kind, id, hashes).
		DoAndReturn(func(context.Context, uuid.UUID, string, uuid.UUID, []string) error { f.mark("replace"); return nil })
}

func clientSealed(p client.Protected) string {
	raw, _ := json.Marshal(p)
	return fmt.Sprintf("ct|%s|%s|%s", client.Table, rowID, raw)
}

func vendorSealed(p vendor.Protected) string {
	raw, _ := json.Marshal(p)
	return fmt.Sprintf("ct|%s|%s|%s", vendor.Table, rowID, raw)
}

func clientRow(contacts ...contact.Contact) client.Client {
	return client.Client{
		ID: rowID, TenantID: tenant, Name: "Acme", Kind: client.KindOwner, RecordVersion: 4, CreatedAt: older, UpdatedAt: older,
		Ciphertext: clientSealed(client.Protected{Contacts: contacts, CorrespondenceAddresses: []string{"1 High Street"}}),
	}
}

func vendorRow(contacts ...contact.Contact) vendor.Vendor {
	notes := "pays late"
	return vendor.Vendor{
		ID: rowID, TenantID: tenant, Name: "Beta", Trades: []vendor.TradeRef{{ID: tradeID, Name: "Piling"}}, RecordVersion: 2,
		CreatedAt: older, UpdatedAt: older, Ciphertext: vendorSealed(vendor.Protected{Contacts: contacts, Notes: &notes}),
	}
}

func codeOf(t *testing.T, err error) string {
	t.Helper()
	e, ok := errcode.As(err)
	require.True(t, ok, "%v is not a catalogue error", err)
	return e.Code.Name()
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return string(raw)
}

// keyCallsInTransactions lists the key service calls made between a begin and its end.
func keyCallsInTransactions(order []string) []string {
	var out []string
	inside := false
	for _, step := range order {
		switch step {
		case "begin":
			inside = true
		case "end":
			inside = false
		case "encrypt", "decrypt", "hash", "key-version":
			if inside {
				out = append(out, step)
			}
		}
	}
	return out
}

// hashOf is the keyed hash the fake key service gives an address. It does not hold the address, as a real one does not.
func hashOf(version int, address string) string {
	return fmt.Sprintf("v%d:%s", version, strings.NewReplacer("@", "~at~", ".", "~dot~").Replace(address))
}

var hashesOfAnn = []string{hashOf(2, annAddress), hashOf(3, annAddress)}

func TestEraseRefusesACallerWhoIsNotATenantAdminBeforeAnythingIsRead(t *testing.T) {
	for name, id := range map[string]identity.Identity{
		"a Tender Admin": tenderAdmin, "a user with no role": {TenantID: tenant, UserID: actor},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFix(t)

			_, err := f.svc.Erase(context.Background(), id, asked)

			assert.Equal(t, "ROLE_INSUFFICIENT", codeOf(t, err))
			assert.Empty(t, f.order)
			assert.Empty(t, f.entries)
		})
	}
}

func TestAccessRefusesACallerWhoIsNotATenantAdminBeforeAnythingIsRead(t *testing.T) {
	f := newFix(t)

	_, err := f.svc.Access(context.Background(), tenderAdmin, asked)

	assert.Equal(t, "ROLE_INSUFFICIENT", codeOf(t, err))
	assert.Empty(t, f.order)
	assert.Empty(t, f.entries)
}

func TestEraseRemovesTheContactFromTheClientAndKeepsTheRestOfTheRecord(t *testing.T) {
	f := newFix(t)
	f.versions(2, 3)
	f.found(hashesOfAnn, port.RecordRef{Kind: port.KindClient, ID: rowID})
	row := clientRow(ann, bob)
	f.clients.EXPECT().Get(gomock.Any(), tenant, rowID).Return(row, nil)
	f.clients.EXPECT().Lock(gomock.Any(), tenant, rowID).DoAndReturn(func(context.Context, uuid.UUID, uuid.UUID) (client.Client, error) {
		f.mark("lock")
		return row, nil
	})
	var written client.Client
	f.updatedClient(&written)
	f.replaced(port.KindClient, rowID, []string{hashOf(3, "bob@acme.example")})

	got, err := f.svc.Erase(context.Background(), tenantOwner, asked)

	require.NoError(t, err)
	assert.Equal(t, []Ref{{Kind: port.KindClient, ID: rowID}}, got)
	assert.Equal(t, []string{
		"key-version", "hash", "hash",
		"begin", "audit:privacy.contact_erasure", "end",
		"decrypt", "encrypt", "key-version", "hash",
		"begin", "lock", "update", "replace", "event", "audit:client.contact_erased", "end",
	}, f.order, "the request is on the audit trail before any record changes, and the key service is not called in a transaction")
	assert.Empty(t, keyCallsInTransactions(f.order))

	want := row
	want.Ciphertext = clientSealed(client.Protected{Contacts: []contact.Contact{bob}, CorrespondenceAddresses: []string{"1 High Street"}})
	want.RecordVersion, want.UpdatedAt = 5, stamp
	assert.Equal(t, want, written)

	require.Len(t, f.events, 1)
	assert.Equal(t, client.EventChanged, f.events[0].Type)
	assert.Equal(t, rowID.String(), f.events[0].Subject)
	require.Len(t, f.entries, 2)
	assert.Equal(t, port.AuditEntry{
		TenantID: tenant, Action: "client.contact_erased", ActorID: actor, TargetKind: client.Table, TargetID: rowID.String(),
		KeyParts: []string{rowID.String(), "7", "5"}, OccurredAt: stamp,
		Metadata: map[string]any{"record_version": int64(5), "fields": []string{"contacts"}, "hashes": map[string]string{}},
	}, f.entries[1])
}

func TestEraseRemovesTheContactFromTheVendorAndKeepsItsTradesAndNotes(t *testing.T) {
	f := newFix(t)
	f.versions(2, 3)
	f.found(hashesOfAnn, port.RecordRef{Kind: port.KindVendor, ID: rowID})
	row := vendorRow(ann)
	f.vendors.EXPECT().Get(gomock.Any(), tenant, rowID).Return(row, nil)
	f.vendors.EXPECT().Lock(gomock.Any(), tenant, rowID).Return(row, nil)
	var written vendor.Vendor
	f.vendors.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, v vendor.Vendor) error {
		written = v
		return nil
	})
	f.replaced(port.KindVendor, rowID, []string{})

	got, err := f.svc.Erase(context.Background(), tenantAdmin, asked)

	require.NoError(t, err)
	assert.Equal(t, []Ref{{Kind: port.KindVendor, ID: rowID}}, got)
	want := row
	want.Ciphertext = vendorSealed(vendor.Protected{Contacts: []contact.Contact{}, Notes: row0Notes()})
	want.RecordVersion, want.UpdatedAt = 3, stamp
	assert.Equal(t, want, written)
	require.Len(t, f.events, 1)
	assert.Equal(t, vendor.EventChanged, f.events[0].Type)
	require.Len(t, f.entries, 2)
	assert.Equal(t, "vendor.contact_erased", f.entries[1].Action)
	assert.Equal(t, vendor.Table, f.entries[1].TargetKind)
}

func row0Notes() *string { n := "pays late"; return &n }

func TestEraseDropsTheObjectWhenTheLastContactOfAClientWithNothingElseGoes(t *testing.T) {
	f := newFix(t)
	f.versions(3)
	f.found([]string{hashOf(3, annAddress)}, port.RecordRef{Kind: port.KindClient, ID: rowID})
	row := clientRow(ann)
	row.Ciphertext = clientSealed(client.Protected{Contacts: []contact.Contact{ann}})
	f.clients.EXPECT().Get(gomock.Any(), tenant, rowID).Return(row, nil)
	f.clients.EXPECT().Lock(gomock.Any(), tenant, rowID).Return(row, nil)
	var written client.Client
	f.updatedClient(&written)
	f.replaced(port.KindClient, rowID, []string{})

	_, err := f.svc.Erase(context.Background(), tenantAdmin, asked)

	require.NoError(t, err)
	assert.Empty(t, written.Ciphertext)
	assert.NotContains(t, f.order, "encrypt")
}

func TestEraseHashesTheAddressUnderEveryKeyVersionTheLookupHolds(t *testing.T) {
	f := newFix(t)
	f.versions(1, 12)
	f.found([]string{hashOf(1, annAddress), hashOf(3, annAddress), hashOf(12, annAddress)})

	got, err := f.svc.Erase(context.Background(), tenantAdmin, asked)

	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Equal(t, []string{"key-version", "hash", "hash", "hash", "begin", "audit:privacy.contact_erasure", "end"}, f.order)
}

func TestEraseOnAnEmptyLookupStillRecordsTheHashUnderTheLatestKeyVersion(t *testing.T) {
	f := newFix(t)
	f.versions()

	got, err := f.svc.Erase(context.Background(), tenantAdmin, asked)

	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Equal(t, []string{"key-version", "hash", "begin", "audit:privacy.contact_erasure", "end"}, f.order)
	require.Len(t, f.entries, 1)
	assert.JSONEq(t, `{"basis":"data_subject_request","reference":"DSR-2030-1","records":[],"contact_hashes":["`+hashOf(3, "ann@acme.example")+`"],
		"request_id":"00000000-0000-7000-8000-0000000000c1","part":1,"parts":1}`, asJSON(t, f.entries[0].Metadata))
}

func TestEraseWritesOneRequestEntryWithTheBasisTheReferenceTheRecordsAndTheHashesAndNoAddress(t *testing.T) {
	f := newFix(t)
	f.versions(2, 3)
	f.found(hashesOfAnn, port.RecordRef{Kind: port.KindClient, ID: rowID}, port.RecordRef{Kind: port.KindVendor, ID: rowID})
	f.clients.EXPECT().Get(gomock.Any(), tenant, rowID).Return(clientRow(bob), nil)
	f.vendors.EXPECT().Get(gomock.Any(), tenant, rowID).Return(vendorRow(bob), nil)

	_, err := f.svc.Erase(context.Background(), tenantAdmin, asked)

	require.NoError(t, err)
	require.Len(t, f.entries, 1)
	e := f.entries[0]
	assert.Equal(t, port.AuditEntry{
		TenantID: tenant, Action: "privacy.contact_erasure", ActorID: actor, TargetKind: "tenant", TargetID: tenant.String(),
		KeyParts: []string{reqID.String(), "7", "1"}, OccurredAt: stamp, Metadata: e.Metadata,
	}, e)
	assert.JSONEq(t, fmt.Sprintf(`{"basis":"data_subject_request","reference":"DSR-2030-1",
		"records":[{"record_kind":"client","record_id":%q},{"record_kind":"vendor","record_id":%q}],
		"contact_hashes":[%q,%q],"request_id":%q,"part":1,"parts":1}`, rowID, rowID, hashesOfAnn[0], hashesOfAnn[1], reqID), asJSON(t, e.Metadata))
	assert.NotContains(t, strings.ToLower(asJSON(t, e)), annAddress)
}

func TestARequestEntryOfManyRecordsIsSplitIntoPartsThatEachStayUnderTheMetadataLimit(t *testing.T) {
	f := newFix(t)
	f.versions(1, 2, 3)
	refs := make([]port.RecordRef, 120)
	for i := range refs {
		refs[i] = port.RecordRef{Kind: port.KindVendor, ID: uuid.UUID{1, byte(i)}}
	}
	hashes := []string{hashOf(1, annAddress), hashOf(2, annAddress), hashOf(3, annAddress)}
	f.found(hashes, refs...)
	f.vendors.EXPECT().Get(gomock.Any(), tenant, gomock.Any()).DoAndReturn(func(context.Context, uuid.UUID, uuid.UUID) (vendor.Vendor, error) {
		f.mark("read")
		return vendor.Vendor{}, nil
	}).Times(len(refs))
	long := asked
	long.Reference = strings.Repeat("<", 100)

	_, err := f.svc.Erase(context.Background(), tenantAdmin, long)

	require.NoError(t, err)
	require.Len(t, f.entries, 3)
	assert.Equal(t, []string{"key-version", "hash", "hash", "hash", "begin", "audit:privacy.contact_erasure", "audit:privacy.contact_erasure",
		"audit:privacy.contact_erasure", "end", "read"}, f.order[:10], "every part is written, in one transaction, before a record is read")
	var listed []string
	for i, e := range f.entries {
		assert.Equal(t, []string{reqID.String(), "7", strconv.Itoa(i + 1)}, e.KeyParts)
		var got struct {
			Records []struct {
				ID string `json:"record_id"`
			} `json:"records"`
			Hashes []string `json:"contact_hashes"`
			Part   int      `json:"part"`
			Parts  int      `json:"parts"`
		}
		raw := asJSON(t, e.Metadata)
		require.NoError(t, json.Unmarshal([]byte(raw), &got))
		assert.Less(t, len(raw), 8192, "the audit library's limit")
		assert.Equal(t, hashes, got.Hashes, "every part carries the hashes a restore replay needs")
		assert.Equal(t, []int{i + 1, 3}, []int{got.Part, got.Parts})
		for _, r := range got.Records {
			listed = append(listed, r.ID)
		}
	}
	require.Len(t, listed, len(refs))
	for i, ref := range refs {
		assert.Equal(t, ref.ID.String(), listed[i])
	}
}

func TestEraseLeavesARecordAloneWhoseObjectHoldsNoContactOfTheAddress(t *testing.T) {
	f := newFix(t)
	f.versions(2, 3)
	f.found(hashesOfAnn, port.RecordRef{Kind: port.KindClient, ID: rowID})
	f.clients.EXPECT().Get(gomock.Any(), tenant, rowID).Return(clientRow(bob), nil)

	got, err := f.svc.Erase(context.Background(), tenantAdmin, asked)

	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Empty(t, f.events)
	assert.Len(t, f.entries, 1, "only the request entry")
}

func TestEraseReadsTheRecordAgainWhenItChangedAfterItWasRead(t *testing.T) {
	f := newFix(t)
	f.versions(2, 3)
	f.found(hashesOfAnn, port.RecordRef{Kind: port.KindClient, ID: rowID})
	behind, current := clientRow(ann, bob), clientRow(ann, bob)
	current.RecordVersion = 5
	gomock.InOrder(
		f.clients.EXPECT().Get(gomock.Any(), tenant, rowID).Return(behind, nil),
		f.clients.EXPECT().Get(gomock.Any(), tenant, rowID).Return(current, nil),
	)
	gomock.InOrder(
		f.clients.EXPECT().Lock(gomock.Any(), tenant, rowID).Return(current, nil),
		f.clients.EXPECT().Lock(gomock.Any(), tenant, rowID).Return(current, nil),
	)
	var written client.Client
	f.updatedClient(&written)
	f.replaced(port.KindClient, rowID, []string{hashOf(3, "bob@acme.example")})

	got, err := f.svc.Erase(context.Background(), tenantAdmin, asked)

	require.NoError(t, err)
	assert.Len(t, got, 1)
	assert.EqualValues(t, 6, written.RecordVersion)
	assert.Len(t, f.events, 1, "the first attempt rolled back before it wrote an event")
}

func TestEraseAnswersAConflictWhenTheRecordKeepsChangingUnderIt(t *testing.T) {
	f := newFix(t)
	f.versions(2, 3)
	f.found(hashesOfAnn, port.RecordRef{Kind: port.KindClient, ID: rowID})
	f.clients.EXPECT().Get(gomock.Any(), tenant, rowID).Return(clientRow(ann, bob), nil).Times(attempts)
	moved := clientRow(ann, bob)
	moved.RecordVersion = 9
	f.clients.EXPECT().Lock(gomock.Any(), tenant, rowID).Return(moved, nil).Times(attempts)

	_, err := f.svc.Erase(context.Background(), tenantAdmin, asked)

	assert.Equal(t, "OPTIMISTIC_LOCK_CONFLICT", codeOf(t, err))
	assert.Empty(t, f.events)
}

func TestEraseNeverLeavesTheAddressInAnEventOrAnEntry(t *testing.T) {
	f := newFix(t)
	f.versions(2, 3)
	f.found(hashesOfAnn, port.RecordRef{Kind: port.KindClient, ID: rowID})
	row := clientRow(ann, bob)
	f.clients.EXPECT().Get(gomock.Any(), tenant, rowID).Return(row, nil)
	f.clients.EXPECT().Lock(gomock.Any(), tenant, rowID).Return(row, nil)
	var written client.Client
	f.updatedClient(&written)
	f.replaced(port.KindClient, rowID, []string{hashOf(3, "bob@acme.example")})

	_, err := f.svc.Erase(context.Background(), tenantAdmin, asked)

	require.NoError(t, err)
	for _, v := range []any{f.events, f.entries} {
		raw := asJSON(t, v)
		assert.NotContains(t, strings.ToLower(raw), annAddress)
		assert.NotContains(t, raw, `"Ann"`)
		assert.NotContains(t, raw, `"phone"`)
	}
}

func TestEraseStopsWhenAKeyServiceCallFails(t *testing.T) {
	boom := errors.New("key service down")
	f := newFix(t)
	f.versions(2, 3)
	f.crypto.hashErr = boom

	_, err := f.svc.Erase(context.Background(), tenantAdmin, asked)

	assert.ErrorIs(t, err, boom)
	assert.Empty(t, f.entries, "nothing is written before the hashes are known")
}

func TestEraseStopsWhenTheLookupCannotBeRead(t *testing.T) {
	boom := errors.New("database down")
	for name, arrange := range map[string]func(f *fix){
		"key versions": func(f *fix) { f.finder.EXPECT().KeyVersions(gomock.Any(), tenant).Return(nil, boom) },
		"records": func(f *fix) {
			f.versions(2, 3)
			f.finder.EXPECT().Find(gomock.Any(), tenant, hashesOfAnn).Return(nil, boom)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFix(t)
			arrange(f)

			_, err := f.svc.Erase(context.Background(), tenantAdmin, asked)

			assert.ErrorIs(t, err, boom)
			assert.Empty(t, f.entries)
		})
	}
}

func TestEraseChangesNoRecordWhenTheRequestEntryCannotBeWritten(t *testing.T) {
	boom := errors.New("audit down")
	f := newFix(t)
	f.auditErrs[ActionErasure] = boom
	f.versions(2, 3)
	f.found(hashesOfAnn, port.RecordRef{Kind: port.KindClient, ID: rowID})

	_, err := f.svc.Erase(context.Background(), tenantAdmin, asked)

	assert.ErrorIs(t, err, boom)
	assert.Empty(t, f.events)
}

func TestEraseWritesNothingWhenTheEpochOfTheRequestCannotBeRead(t *testing.T) {
	boom := errors.New("epoch down")
	f := newFix(t)
	f.epochErrs = []error{boom}
	f.versions(2, 3)
	f.found(hashesOfAnn, port.RecordRef{Kind: port.KindClient, ID: rowID})

	_, err := f.svc.Erase(context.Background(), tenantAdmin, asked)

	assert.ErrorIs(t, err, boom)
	assert.Empty(t, f.entries)
}

// erasable makes the store of a kind hold a record of Ann and Bob. lock and update answer what they are given.
func (f *fix) erasable(kind string) (lock, update func(error), action string) {
	switch kind {
	case port.KindClient:
		row := clientRow(ann, bob)
		f.clients.EXPECT().Get(gomock.Any(), tenant, rowID).Return(row, nil)
		return func(err error) { f.clients.EXPECT().Lock(gomock.Any(), tenant, rowID).Return(row, err) },
			func(err error) { f.clients.EXPECT().Update(gomock.Any(), gomock.Any()).Return(err) }, "client.contact_erased"
	default:
		row := vendorRow(ann, bob)
		f.vendors.EXPECT().Get(gomock.Any(), tenant, rowID).Return(row, nil)
		return func(err error) { f.vendors.EXPECT().Lock(gomock.Any(), tenant, rowID).Return(row, err) },
			func(err error) { f.vendors.EXPECT().Update(gomock.Any(), gomock.Any()).Return(err) }, "vendor.contact_erased"
	}
}

func TestEraseReportsEachStepOfTheRecordWriteThatFails(t *testing.T) {
	boom := errors.New("step failed")
	steps := []string{"lock", "update", "replace", "epoch", "event", "audit"}
	for _, kind := range []string{port.KindClient, port.KindVendor} {
		for failAt, failing := range steps {
			t.Run(kind+" "+failing, func(t *testing.T) {
				f := newFix(t)
				f.versions(2, 3)
				f.found(hashesOfAnn, port.RecordRef{Kind: kind, ID: rowID})
				lock, update, action := f.erasable(kind)
				failIf := func(i int) error {
					if i == failAt {
						return boom
					}
					return nil
				}
				lock(failIf(0))
				if failAt >= 1 {
					update(failIf(1))
				}
				if failAt >= 2 {
					f.contacts.EXPECT().Replace(gomock.Any(), tenant, kind, rowID, []string{hashOf(3, "bob@acme.example")}).Return(failIf(2))
				}
				if failAt == 3 {
					f.epochErrs = []error{nil, boom}
				}
				if failAt == 4 {
					f.outboxErr = boom
				}
				if failAt == 5 {
					f.auditErrs[action] = boom
				}

				got, err := f.svc.Erase(context.Background(), tenantAdmin, asked)

				assert.ErrorIs(t, err, boom)
				assert.Empty(t, got)
			})
		}
	}
}

func TestEraseReportsARecordThatCannotBeReadOpenedOrSealed(t *testing.T) {
	boom := errors.New("down")
	for _, kind := range []string{port.KindClient, port.KindVendor} {
		for _, failing := range []string{"get", "decrypt", "encrypt"} {
			t.Run(kind+" "+failing, func(t *testing.T) {
				f := newFix(t)
				f.versions(2, 3)
				f.found(hashesOfAnn, port.RecordRef{Kind: kind, ID: rowID})
				switch {
				case kind == port.KindClient && failing == "get":
					f.clients.EXPECT().Get(gomock.Any(), tenant, rowID).Return(client.Client{}, boom)
				case kind == port.KindVendor && failing == "get":
					f.vendors.EXPECT().Get(gomock.Any(), tenant, rowID).Return(vendor.Vendor{}, boom)
				case kind == port.KindClient:
					f.clients.EXPECT().Get(gomock.Any(), tenant, rowID).Return(clientRow(ann, bob), nil)
				default:
					f.vendors.EXPECT().Get(gomock.Any(), tenant, rowID).Return(vendorRow(ann, bob), nil)
				}
				switch failing {
				case "decrypt":
					f.crypto.decryptErr = boom
				case "encrypt":
					f.crypto.encryptErr = boom
				}

				_, err := f.svc.Erase(context.Background(), tenantAdmin, asked)

				assert.ErrorIs(t, err, boom)
				assert.Empty(t, f.events)
			})
		}
	}
}

func TestAKeyServiceFailureOnALaterRecordKeepsTheEarlierOneErasedAndLeavesTheRestUnread(t *testing.T) {
	f := newFix(t)
	second, third := uuid.MustParse("00000000-0000-7000-8000-0000000000b2"), uuid.MustParse("00000000-0000-7000-8000-0000000000b3")
	f.versions(2, 3)
	f.found(hashesOfAnn, port.RecordRef{Kind: port.KindClient, ID: rowID}, port.RecordRef{Kind: port.KindVendor, ID: second},
		port.RecordRef{Kind: port.KindClient, ID: third})
	lock, update, _ := f.erasable(port.KindClient)
	lock(nil)
	update(nil)
	f.replaced(port.KindClient, rowID, []string{hashOf(3, "bob@acme.example")})
	// The second record cannot be opened: the key service fails from its read on. No read of the third is expected.
	f.vendors.EXPECT().Get(gomock.Any(), tenant, second).DoAndReturn(func(context.Context, uuid.UUID, uuid.UUID) (vendor.Vendor, error) {
		f.crypto.decryptErr = errcode.New(errcode.EncryptionUnavailable, "")
		row := vendorRow(ann, bob)
		row.ID = second
		return row, nil
	})

	got, err := f.svc.Erase(context.Background(), tenantAdmin, asked)

	assert.Equal(t, "ENCRYPTION_UNAVAILABLE", codeOf(t, err))
	assert.Empty(t, got)
	require.Len(t, f.events, 1, "the first record's event is not taken back")
	assert.Equal(t, rowID.String(), f.events[0].Subject)
	require.Len(t, f.entries, 2)
	assert.Equal(t, ActionErasure, f.entries[0].Action)
	assert.Equal(t, "client.contact_erased", f.entries[1].Action)
}

func TestEraseReadsAVendorAgainWhenItChangedAfterItWasRead(t *testing.T) {
	f := newFix(t)
	f.versions(2, 3)
	f.found(hashesOfAnn, port.RecordRef{Kind: port.KindVendor, ID: rowID})
	row := vendorRow(ann, bob)
	moved := row
	moved.RecordVersion = 3
	f.vendors.EXPECT().Get(gomock.Any(), tenant, rowID).Return(row, nil)
	f.vendors.EXPECT().Get(gomock.Any(), tenant, rowID).Return(moved, nil)
	f.vendors.EXPECT().Lock(gomock.Any(), tenant, rowID).Return(moved, nil).Times(2)
	var written vendor.Vendor
	f.vendors.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, v vendor.Vendor) error {
		written = v
		return nil
	})
	f.replaced(port.KindVendor, rowID, []string{hashOf(3, "bob@acme.example")})

	got, err := f.svc.Erase(context.Background(), tenantAdmin, asked)

	require.NoError(t, err)
	assert.Len(t, got, 1)
	assert.EqualValues(t, 4, written.RecordVersion)
}

func TestEraseOfARecordOfAnUnknownKindIsAnInternalFault(t *testing.T) {
	f := newFix(t)
	f.versions(2, 3)
	f.found(hashesOfAnn, port.RecordRef{Kind: "tender", ID: rowID})

	_, err := f.svc.Erase(context.Background(), tenantAdmin, asked)

	assert.Equal(t, "INTERNAL_ERROR", codeOf(t, err))
}

func TestReapplyRemovesTheContactOfTheStoredHashesAsTheSystemAndWritesNoRequestEntry(t *testing.T) {
	f := newFix(t)
	f.versions(2, 3)
	f.found(hashesOfAnn, port.RecordRef{Kind: port.KindClient, ID: rowID})
	row := clientRow(ann, bob)
	f.clients.EXPECT().Get(gomock.Any(), tenant, rowID).Return(row, nil)
	f.clients.EXPECT().Lock(gomock.Any(), tenant, rowID).Return(row, nil)
	var written client.Client
	f.updatedClient(&written)
	f.replaced(port.KindClient, rowID, []string{hashOf(3, "bob@acme.example")})

	n, err := f.svc.Reapply(context.Background(), tenant, hashesOfAnn)

	require.NoError(t, err)
	assert.Equal(t, 1, n)
	want := row
	want.Ciphertext = clientSealed(client.Protected{Contacts: []contact.Contact{bob}, CorrespondenceAddresses: []string{"1 High Street"}})
	want.RecordVersion, want.UpdatedAt = 5, stamp
	assert.Equal(t, want, written)
	require.Len(t, f.events, 1)
	assert.Equal(t, client.EventChanged, f.events[0].Type)
	require.Len(t, f.entries, 1, "only the record's own entry: the request entry is not written again")
	assert.Equal(t, port.AuditEntry{
		TenantID: tenant, Action: "client.contact_erased", System: true, TargetKind: client.Table, TargetID: rowID.String(),
		KeyParts: []string{rowID.String(), "7", "5"}, OccurredAt: stamp,
		Metadata: map[string]any{"record_version": int64(5), "fields": []string{"contacts"}, "hashes": map[string]string{}},
	}, f.entries[0])
	assert.Empty(t, keyCallsInTransactions(f.order))
}

func TestReapplyRemovesTheContactFromAVendorToo(t *testing.T) {
	f := newFix(t)
	f.versions(3)
	f.found(hashesOfAnn, port.RecordRef{Kind: port.KindVendor, ID: rowID})
	row := vendorRow(ann)
	f.vendors.EXPECT().Get(gomock.Any(), tenant, rowID).Return(row, nil)
	f.vendors.EXPECT().Lock(gomock.Any(), tenant, rowID).Return(row, nil)
	f.vendors.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
	f.replaced(port.KindVendor, rowID, []string{})

	n, err := f.svc.Reapply(context.Background(), tenant, hashesOfAnn)

	require.NoError(t, err)
	assert.Equal(t, 1, n)
	require.Len(t, f.entries, 1)
	assert.Equal(t, "vendor.contact_erased", f.entries[0].Action)
	assert.True(t, f.entries[0].System)
}

func TestReapplyMatchesTheContactByTheKeyVersionOfEachStoredHash(t *testing.T) {
	f := newFix(t)
	only := []string{hashOf(2, annAddress)}
	f.versions(2)
	f.found(only, port.RecordRef{Kind: port.KindClient, ID: rowID})
	row := clientRow(ann, bob)
	f.clients.EXPECT().Get(gomock.Any(), tenant, rowID).Return(row, nil)
	f.clients.EXPECT().Lock(gomock.Any(), tenant, rowID).Return(row, nil)
	f.clients.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
	f.replaced(port.KindClient, rowID, []string{hashOf(3, "bob@acme.example")})

	n, err := f.svc.Reapply(context.Background(), tenant, only)

	require.NoError(t, err)
	assert.Equal(t, 1, n)
}

func TestReapplyOfARecordThatNoLongerHoldsTheContactChangesNothing(t *testing.T) {
	f := newFix(t)
	f.versions(2)
	f.found(hashesOfAnn, port.RecordRef{Kind: port.KindClient, ID: rowID})
	f.clients.EXPECT().Get(gomock.Any(), tenant, rowID).Return(clientRow(bob), nil)

	n, err := f.svc.Reapply(context.Background(), tenant, hashesOfAnn)

	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Empty(t, f.events)
	assert.Empty(t, f.entries)
}

func TestReapplyOfAHashNoRecordHoldsChangesNothing(t *testing.T) {
	f := newFix(t)
	f.versions()
	f.found(hashesOfAnn)

	n, err := f.svc.Reapply(context.Background(), tenant, hashesOfAnn)

	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Empty(t, f.order)
}

func TestReapplyComparesEveryRecordWhenTheLookupHoldsAVersionWithoutARecordedHash(t *testing.T) {
	f := newFix(t)
	f.svc.page = 1
	f.versions(1, 2)
	other := uuid.MustParse("00000000-0000-7000-8000-0000000000b2")
	gomock.InOrder(
		f.cpages.EXPECT().ListAfter(gomock.Any(), tenant, nil, 1).Return([]client.Client{{ID: rowID}}, nil),
		f.cpages.EXPECT().ListAfter(gomock.Any(), tenant, &rowID, 1).Return(nil, nil),
		f.vpages.EXPECT().ListAfter(gomock.Any(), tenant, nil, 1).Return([]vendor.Vendor{{ID: other}}, nil),
		f.vpages.EXPECT().ListAfter(gomock.Any(), tenant, &other, 1).Return(nil, nil),
	)
	row := clientRow(ann, bob)
	f.clients.EXPECT().Get(gomock.Any(), tenant, rowID).Return(row, nil)
	f.clients.EXPECT().Lock(gomock.Any(), tenant, rowID).Return(row, nil)
	f.clients.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
	f.replaced(port.KindClient, rowID, []string{hashOf(3, "bob@acme.example")})
	f.vendors.EXPECT().Get(gomock.Any(), tenant, other).Return(vendor.Vendor{ID: other, TenantID: tenant}, nil)

	n, err := f.svc.Reapply(context.Background(), tenant, []string{hashOf(2, annAddress)})

	require.NoError(t, err)
	assert.Equal(t, 1, n)
}

var threeRows = []uuid.UUID{rowID, uuid.MustParse("00000000-0000-7000-8000-0000000000d2"), uuid.MustParse("00000000-0000-7000-8000-0000000000d3")}

// threeClients makes the store hold three clients with the contact, and gives the ids of those written.
func (f *fix) threeClients() *[]uuid.UUID {
	written := &[]uuid.UUID{}
	rows := map[uuid.UUID]client.Client{}
	for _, id := range threeRows {
		row := clientRow(ann, bob)
		raw, _ := json.Marshal(client.Protected{Contacts: []contact.Contact{ann, bob}})
		row.ID, row.Ciphertext = id, fmt.Sprintf("ct|%s|%s|%s", client.Table, id, raw)
		rows[id] = row
	}
	get := func(_ context.Context, _ uuid.UUID, id uuid.UUID) (client.Client, error) { return rows[id], nil }
	f.clients.EXPECT().Get(gomock.Any(), tenant, gomock.Any()).DoAndReturn(get).AnyTimes()
	f.clients.EXPECT().Lock(gomock.Any(), tenant, gomock.Any()).DoAndReturn(get).AnyTimes()
	f.clients.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, c client.Client) error {
		*written = append(*written, c.ID)
		return nil
	}).AnyTimes()
	f.contacts.EXPECT().Replace(gomock.Any(), tenant, port.KindClient, gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	return written
}

func TestARecordWithADamagedValueIsPassedOverAndReportedAtTheEnd(t *testing.T) {
	refs := []port.RecordRef{{Kind: port.KindClient, ID: threeRows[0]}, {Kind: port.KindClient, ID: threeRows[1]}, {Kind: port.KindClient, ID: threeRows[2]}}
	damaged := errcode.Wrap(errcode.EncryptionUnavailable, "", port.ErrDamagedValue)
	down := errcode.New(errcode.EncryptionUnavailable, "")
	runs := map[string]func(f *fix) error{
		"an erasure": func(f *fix) error {
			f.versions(2, 3)
			f.found(hashesOfAnn, refs...)
			_, err := f.svc.Erase(context.Background(), tenantAdmin, asked)
			return err
		},
		"a replay by the lookup": func(f *fix) error {
			f.versions(2, 3)
			f.found(hashesOfAnn, refs...)
			n, err := f.svc.Reapply(context.Background(), tenant, hashesOfAnn)
			assert.Equal(t, len(f.events), n, "what was erased is counted with the error")
			return err
		},
		"a replay over every record": func(f *fix) error {
			f.versions(1)
			f.cpages.EXPECT().ListAfter(gomock.Any(), tenant, nil, replayPage).
				Return([]client.Client{{ID: threeRows[0]}, {ID: threeRows[1]}, {ID: threeRows[2]}}, nil)
			f.vpages.EXPECT().ListAfter(gomock.Any(), tenant, nil, replayPage).Return(nil, nil).MaxTimes(1)
			_, err := f.svc.Reapply(context.Background(), tenant, hashesOfAnn)
			return err
		},
	}
	for name, run := range runs {
		t.Run(name, func(t *testing.T) {
			f := newFix(t)
			written := f.threeClients()
			f.crypto.damaged = map[uuid.UUID]error{threeRows[1]: damaged}

			err := run(f)

			assert.ErrorIs(t, err, port.ErrDamagedValue)
			assert.Equal(t, "ENCRYPTION_UNAVAILABLE", codeOf(t, err))
			assert.Equal(t, []uuid.UUID{threeRows[0], threeRows[2]}, *written)
		})
		t.Run(name+" with the key store down", func(t *testing.T) {
			f := newFix(t)
			written := f.threeClients()
			f.crypto.damaged = map[uuid.UUID]error{threeRows[0]: down}

			err := run(f)

			assert.ErrorIs(t, err, down)
			assert.Empty(t, *written, "the run stops at the first record")
		})
	}
}

func TestEraseOnAnEmptyLookupWritesNoEntryWhenTheKeyStoreIsDown(t *testing.T) {
	down := errcode.New(errcode.EncryptionUnavailable, "")
	for name, arrange := range map[string]func(c *fakeCrypto){
		"the latest key version": func(c *fakeCrypto) { c.versionErr = down },
		"the hash":               func(c *fakeCrypto) { c.hashErr = down },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFix(t)
			f.versions()
			arrange(f.crypto)

			_, err := f.svc.Erase(context.Background(), tenantAdmin, asked)

			assert.ErrorIs(t, err, down)
			assert.Empty(t, f.entries)
		})
	}
}

func TestReapplyStopsWhenTheRegisterCannotBeRead(t *testing.T) {
	boom := errors.New("down")
	for name, arrange := range map[string]func(*fix){
		"clients": func(f *fix) { f.cpages.EXPECT().ListAfter(gomock.Any(), tenant, nil, replayPage).Return(nil, boom) },
		"vendors": func(f *fix) {
			f.cpages.EXPECT().ListAfter(gomock.Any(), tenant, nil, replayPage).Return(nil, nil)
			f.vpages.EXPECT().ListAfter(gomock.Any(), tenant, nil, replayPage).Return(nil, boom)
		},
		"a record": func(f *fix) {
			f.cpages.EXPECT().ListAfter(gomock.Any(), tenant, nil, replayPage).Return([]client.Client{{ID: rowID}}, nil)
			f.clients.EXPECT().Get(gomock.Any(), tenant, rowID).Return(client.Client{}, boom)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFix(t)
			f.versions(1)
			arrange(f)

			n, err := f.svc.Reapply(context.Background(), tenant, hashesOfAnn)

			assert.ErrorIs(t, err, boom)
			assert.Zero(t, n)
		})
	}
}

type scopedKey struct{}

func TestReapplyReadsTheRecordsUnderTheTenantItIsGiven(t *testing.T) {
	f := newFix(t)
	f.versions(2)
	f.finder.EXPECT().Find(gomock.Any(), tenant, hashesOfAnn).DoAndReturn(func(ctx context.Context, _ uuid.UUID, _ []string) ([]port.RecordRef, error) {
		assert.Equal(t, tenant, ctx.Value(scopedKey{}), "a job's context has no identity to scope the read (LLD §9.1 step 5)")
		return nil, nil
	})

	_, err := f.svc.Reapply(context.Background(), tenant, hashesOfAnn)

	require.NoError(t, err)
}

func TestReapplyOfNoHashReadsNothing(t *testing.T) {
	f := newFix(t)

	n, err := f.svc.Reapply(context.Background(), tenant, nil)

	require.NoError(t, err)
	assert.Zero(t, n)
}

func TestReapplyRefusesAHashWithoutAKeyVersionBeforeItReadsAnything(t *testing.T) {
	for _, bad := range []string{"digest", "v:digest", "vx:digest", "v2digest"} {
		t.Run(bad, func(t *testing.T) {
			f := newFix(t)

			_, err := f.svc.Reapply(context.Background(), tenant, []string{bad})

			require.Error(t, err)
			assert.Contains(t, err.Error(), "key version")
			assert.Empty(t, f.order)
		})
	}
}

func TestReapplyStopsWhenALookupOrAKeyServiceCallFails(t *testing.T) {
	boom := errors.New("down")
	for name, arrange := range map[string]func(*fix){
		"versions": func(f *fix) { f.finder.EXPECT().KeyVersions(gomock.Any(), tenant).Return(nil, boom) },
		"lookup": func(f *fix) {
			f.versions(2)
			f.finder.EXPECT().Find(gomock.Any(), tenant, hashesOfAnn).Return(nil, boom)
		},
		"hash": func(f *fix) {
			f.versions(2)
			f.found(hashesOfAnn, port.RecordRef{Kind: port.KindClient, ID: rowID})
			f.clients.EXPECT().Get(gomock.Any(), tenant, rowID).Return(clientRow(ann), nil)
			f.crypto.hashErr = boom
		},
		"record": func(f *fix) {
			f.versions(2)
			f.found(hashesOfAnn, port.RecordRef{Kind: port.KindVendor, ID: rowID})
			f.vendors.EXPECT().Get(gomock.Any(), tenant, rowID).Return(vendor.Vendor{}, boom)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFix(t)
			arrange(f)

			n, err := f.svc.Reapply(context.Background(), tenant, hashesOfAnn)

			assert.ErrorIs(t, err, boom)
			assert.Zero(t, n)
			assert.Empty(t, f.events)
		})
	}
}

func TestNewGivesRequestIdsThatAreTimeOrdered(t *testing.T) {
	id := New(Deps{}).newID()

	assert.Equal(t, uuid.Version(7), id.Version())
}

func TestAccessGivesTheContactOfEachMatchingRecordWithItsNameAfterTheRequestEntry(t *testing.T) {
	f := newFix(t)
	f.versions(2, 3)
	f.found(hashesOfAnn, port.RecordRef{Kind: port.KindClient, ID: rowID}, port.RecordRef{Kind: port.KindVendor, ID: rowID})
	f.clients.EXPECT().Get(gomock.Any(), tenant, rowID).Return(clientRow(bob, ann), nil)
	f.vendors.EXPECT().Get(gomock.Any(), tenant, rowID).Return(vendorRow(ann), nil)

	got, err := f.svc.Access(context.Background(), tenantAdmin, asked)

	require.NoError(t, err)
	assert.Equal(t, []Found{
		{Ref: Ref{Kind: port.KindClient, ID: rowID}, Name: "Acme", Contact: ann},
		{Ref: Ref{Kind: port.KindVendor, ID: rowID}, Name: "Beta", Contact: ann},
	}, got)
	assert.Equal(t, []string{"key-version", "hash", "hash", "begin", "audit:privacy.contact_access", "end", "decrypt", "decrypt"}, f.order,
		"the request is on the audit trail before any contact is read")
	require.Len(t, f.entries, 1)
	assert.Equal(t, "privacy.contact_access", f.entries[0].Action)
	assert.JSONEq(t, fmt.Sprintf(`{"basis":"data_subject_request","reference":"DSR-2030-1",
		"records":[{"record_kind":"client","record_id":%q},{"record_kind":"vendor","record_id":%q}],
		"request_id":%q,"part":1,"parts":1}`, rowID, rowID, reqID), asJSON(t, f.entries[0].Metadata))
	assert.NotContains(t, strings.ToLower(asJSON(t, f.entries[0])), annAddress)
}

func TestAccessSkipsARecordWhoseObjectHoldsNoContactOfTheAddress(t *testing.T) {
	f := newFix(t)
	f.versions(2, 3)
	f.found(hashesOfAnn, port.RecordRef{Kind: port.KindClient, ID: rowID})
	f.clients.EXPECT().Get(gomock.Any(), tenant, rowID).Return(clientRow(bob), nil)

	got, err := f.svc.Access(context.Background(), tenantAdmin, asked)

	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestAccessReadsNothingWhenTheRequestEntryCannotBeWritten(t *testing.T) {
	boom := errors.New("audit down")
	f := newFix(t)
	f.auditErrs[ActionAccess] = boom
	f.versions(2, 3)
	f.found(hashesOfAnn, port.RecordRef{Kind: port.KindClient, ID: rowID})

	_, err := f.svc.Access(context.Background(), tenantAdmin, asked)

	assert.ErrorIs(t, err, boom)
	assert.NotContains(t, f.order, "decrypt")
}

func TestAccessReportsARecordThatCannotBeRead(t *testing.T) {
	boom := errors.New("down")
	for _, kind := range []string{port.KindClient, port.KindVendor} {
		t.Run(kind, func(t *testing.T) {
			f := newFix(t)
			f.versions(2, 3)
			f.found(hashesOfAnn, port.RecordRef{Kind: kind, ID: rowID})
			if kind == port.KindClient {
				f.clients.EXPECT().Get(gomock.Any(), tenant, rowID).Return(client.Client{}, boom)
			} else {
				f.vendors.EXPECT().Get(gomock.Any(), tenant, rowID).Return(vendor.Vendor{}, boom)
			}

			_, err := f.svc.Access(context.Background(), tenantAdmin, asked)

			assert.ErrorIs(t, err, boom)
		})
	}
}

func TestAccessReportsAKeyServiceFailureOfEitherKind(t *testing.T) {
	boom := errors.New("key service down")
	for _, kind := range []string{port.KindClient, port.KindVendor} {
		t.Run(kind, func(t *testing.T) {
			f := newFix(t)
			f.versions(2, 3)
			f.found(hashesOfAnn, port.RecordRef{Kind: kind, ID: rowID})
			if kind == port.KindClient {
				f.clients.EXPECT().Get(gomock.Any(), tenant, rowID).Return(clientRow(ann), nil)
			} else {
				f.vendors.EXPECT().Get(gomock.Any(), tenant, rowID).Return(vendorRow(ann), nil)
			}
			f.crypto.decryptErr = boom

			_, err := f.svc.Access(context.Background(), tenantAdmin, asked)

			assert.ErrorIs(t, err, boom)
		})
	}
}

func TestARequestForAnUnknownKindOfRecordIsAnInternalFault(t *testing.T) {
	f := newFix(t)
	f.versions(2, 3)
	f.found(hashesOfAnn, port.RecordRef{Kind: "tender", ID: rowID})

	_, err := f.svc.Access(context.Background(), tenantAdmin, asked)

	assert.Equal(t, "INTERNAL_ERROR", codeOf(t, err))
}
