package rehash

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/contact"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port/mocks"
)

var (
	tenantA = uuid.MustParse("00000000-0000-7000-8000-0000000000a1")
	tenantB = uuid.MustParse("00000000-0000-7000-8000-0000000000b2")
	tenantC = uuid.MustParse("00000000-0000-7000-8000-0000000000c3")
	errBoom = errors.New("errBoom")
)

// rid makes a recognisable id.
func rid(n byte) uuid.UUID { return uuid.UUID{15: n} }

func after(id uuid.UUID) *uuid.UUID { return &id }

type txMark struct{}

// inTx matches the context of a transaction the fake transactor opened, and outsideTx any other.
func inTx() gomock.Matcher {
	return gomock.Cond(func(ctx context.Context) bool { return ctx.Value(txMark{}) != nil })
}

func outsideTx() gomock.Matcher {
	return gomock.Cond(func(ctx context.Context) bool { return ctx.Value(txMark{}) == nil })
}

type fix struct {
	claims   *mocks.MockHashVersionClaimer
	stale    *mocks.MockStaleRecordStore
	contacts *mocks.MockContactLookup
	crypto   *mocks.MockEncrypter
	run      *mocks.MockTransactor
	svc      *Service
}

// newFix builds the service over mocks with pages of two records and two tenants and three passes. The transactor runs
// its function with a marker in the context, so a call can be required inside or outside a transaction.
func newFix(t *testing.T) *fix {
	t.Helper()
	ctrl := gomock.NewController(t)
	f := &fix{
		claims: mocks.NewMockHashVersionClaimer(ctrl), stale: mocks.NewMockStaleRecordStore(ctrl), contacts: mocks.NewMockContactLookup(ctrl),
		crypto: mocks.NewMockEncrypter(ctrl), run: mocks.NewMockTransactor(ctrl),
	}
	f.run.EXPECT().RunInTenantTx(outsideTx(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ uuid.UUID, fn func(context.Context) error) error {
			return fn(context.WithValue(ctx, txMark{}, true))
		}).AnyTimes()
	f.svc = New(Deps{
		Claims: f.claims, Stale: f.stale, Contacts: f.contacts, Crypto: f.crypto, Run: f.run, PageSize: 2, TenantPage: 2, Passes: 3,
	})
	return f
}

// claim answers the claim after the given tenant with the tenants.
func (f *fix) claim(from *uuid.UUID, tenants ...port.TenantHashVersions) *gomock.Call {
	return f.claims.EXPECT().ClaimKeyVersions(outsideTx(), from, 2).Return(tenants, nil)
}

func behind(id uuid.UUID) port.TenantHashVersions {
	return port.TenantHashVersions{TenantID: id, KeyVersions: []int{1, 2}}
}

func current(id uuid.UUID) port.TenantHashVersions {
	return port.TenantHashVersions{TenantID: id, KeyVersions: []int{2}}
}

// latest makes the tenant's key stand at version v.
func (f *fix) latest(tenant uuid.UUID, v int) *gomock.Call {
	return f.crypto.EXPECT().LatestKeyVersion(outsideTx(), tenant).Return(v, nil)
}

// page answers the read of one page of a kind's stale records.
func (f *fix) page(tenant uuid.UUID, kind string, from *uuid.UUID, records ...port.StaleRecord) *gomock.Call {
	return f.stale.EXPECT().StaleRecords(inTx(), tenant, kind, 2, from, 2).Return(records, nil)
}

func stale(kind string, id uuid.UUID, version int64) port.StaleRecord {
	return port.StaleRecord{Ref: port.RecordRef{Kind: kind, ID: id}, RecordVersion: version, Ciphertext: "ct-" + id.String()}
}

// protectedOf is the decrypted object of a record holding the given addresses.
func protectedOf(emails ...string) []byte {
	var p client.Protected
	for _, e := range emails {
		p.Contacts = append(p.Contacts, contact.Contact{Email: e})
	}
	raw, err := json.Marshal(p)
	if err != nil {
		panic(err)
	}
	return raw
}

// opens makes the record decrypt, outside any transaction, to an object holding the addresses.
func (f *fix) opens(tenant uuid.UUID, r port.StaleRecord, emails ...string) *gomock.Call {
	table := r.Ref.Kind
	return f.crypto.EXPECT().Decrypt(outsideTx(), tenant, []port.Protected{{Table: table, RowID: r.Ref.ID, Ciphertext: r.Ciphertext}}).
		Return([][]byte{protectedOf(emails...)}, nil)
}

// hashes makes the address hash under version 2 to digest, outside any transaction.
func (f *fix) hashes(tenant uuid.UUID, email, digest string) *gomock.Call {
	return f.crypto.EXPECT().Hash(outsideTx(), tenant, 2, email).Return(digest, nil)
}

// locks makes the record's row lock answer the version, inside a transaction.
func (f *fix) locks(tenant uuid.UUID, r port.StaleRecord, version int64) *gomock.Call {
	return f.stale.EXPECT().LockVersion(inTx(), tenant, r.Ref).Return(version, true, nil)
}

// replaces makes the record's hashes replaced, inside a transaction.
func (f *fix) replaces(tenant uuid.UUID, r port.StaleRecord, digests ...string) *gomock.Call {
	return f.contacts.EXPECT().Replace(inTx(), tenant, r.Ref.Kind, r.Ref.ID, digests).Return(nil)
}

// rehash makes a stale record decrypt, hash each address and, at its version, replace its hashes.
func (f *fix) rehash(tenant uuid.UUID, r port.StaleRecord, emails, digests []string) {
	f.opens(tenant, r, emails...)
	for i, e := range emails {
		f.hashes(tenant, e, digests[i])
	}
	f.locks(tenant, r, r.RecordVersion)
	f.replaces(tenant, r, digests...)
}

func TestNewTakesTheSizesOfTheDesignWhenNoneIsGiven(t *testing.T) {
	s := New(Deps{})

	assert.Equal(t, 100, s.d.PageSize)
	assert.Equal(t, 200, s.d.TenantPage)
	assert.Equal(t, 3, s.d.Passes)

	s = New(Deps{PageSize: 2, TenantPage: 3, Passes: 4})

	assert.Equal(t, 2, s.d.PageSize)
	assert.Equal(t, 3, s.d.TenantPage)
	assert.Equal(t, 4, s.d.Passes)
}

func TestRunLeavesATenantAtTheLatestVersionAlone(t *testing.T) {
	f := newFix(t)
	f.claim(nil, current(tenantA))
	f.latest(tenantA, 2)

	res, err := f.svc.Run(context.Background())

	require.NoError(t, err)
	assert.Equal(t, Result{Current: 1}, res)
}

func TestRunRehashesTheRecordsOfATenantBehindAndCountsThem(t *testing.T) {
	f := newFix(t)
	c1, c2, c3, v1 := stale(port.KindClient, rid(1), 4), stale(port.KindClient, rid(2), 7), stale(port.KindClient, rid(3), 1), stale(port.KindVendor, rid(9), 2)
	f.claim(nil, behind(tenantA))
	f.latest(tenantA, 2)
	f.page(tenantA, port.KindClient, nil, c1, c2)
	f.page(tenantA, port.KindClient, after(c2.Ref.ID), c3)
	f.page(tenantA, port.KindVendor, nil, v1)
	f.rehash(tenantA, c1, []string{"ann@example.com", "bob@example.com"}, []string{"v2:ann", "v2:bob"})
	f.rehash(tenantA, c2, []string{"cy@example.com"}, []string{"v2:cy"})
	f.rehash(tenantA, c3, []string{"di@example.com"}, []string{"v2:di"})
	f.rehash(tenantA, v1, []string{"ed@example.com"}, []string{"v2:ed"})

	res, err := f.svc.Run(context.Background())

	require.NoError(t, err)
	assert.Equal(t, Result{Rehashed: 4, Current: 1}, res)
}

func TestRunHashesTheNormalisedAddressesAndReplacesTheHashesOutsideAndInsideATransaction(t *testing.T) {
	f := newFix(t)
	r := stale(port.KindClient, rid(1), 4)
	f.claim(nil, behind(tenantA))
	f.latest(tenantA, 2)
	f.page(tenantA, port.KindClient, nil, r)
	f.page(tenantA, port.KindVendor, nil)
	f.opens(tenantA, r, "  Ann@Example.COM ")
	f.hashes(tenantA, "ann@example.com", "v2:ann")
	f.locks(tenantA, r, 4)
	f.replaces(tenantA, r, "v2:ann")

	res, err := f.svc.Run(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 1, res.Rehashed)
}

func TestRunReplacesTheHashesOfARecordWithNoSealedObjectByNone(t *testing.T) {
	f := newFix(t)
	r := port.StaleRecord{Ref: port.RecordRef{Kind: port.KindVendor, ID: rid(1)}, RecordVersion: 3}
	f.claim(nil, behind(tenantA))
	f.latest(tenantA, 2)
	f.page(tenantA, port.KindClient, nil)
	f.page(tenantA, port.KindVendor, nil, r)
	f.crypto.EXPECT().Decrypt(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
	f.locks(tenantA, r, 3)
	f.replaces(tenantA, r, []string{}...)

	res, err := f.svc.Run(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 1, res.Rehashed)
}

func TestRunClaimsTenantsAPageAtATimeUntilOneComesShort(t *testing.T) {
	f := newFix(t)
	gomock.InOrder(
		f.claim(nil, current(tenantA), behind(tenantB)),
		f.claim(after(tenantB), current(tenantC)),
	)
	f.latest(tenantA, 2)
	f.latest(tenantB, 2)
	f.latest(tenantC, 2)
	f.page(tenantB, port.KindClient, nil)
	f.page(tenantB, port.KindVendor, nil)

	res, err := f.svc.Run(context.Background())

	require.NoError(t, err)
	assert.Equal(t, Result{Current: 3}, res, "a tenant brought to the latest version is current")
}

func TestRunReadsARecordAgainWhenItsVersionChangedBeforeItsLock(t *testing.T) {
	f := newFix(t)
	first, second := stale(port.KindClient, rid(1), 4), stale(port.KindClient, rid(1), 5)
	f.claim(nil, behind(tenantA))
	f.latest(tenantA, 2)
	gomock.InOrder(
		f.page(tenantA, port.KindClient, nil, first),
		f.page(tenantA, port.KindVendor, nil),
		f.page(tenantA, port.KindClient, nil, second),
		f.page(tenantA, port.KindVendor, nil),
	)
	f.opens(tenantA, first, "ann@example.com").Times(1)
	f.opens(tenantA, second, "ann@example.com").Times(1)
	f.hashes(tenantA, "ann@example.com", "v2:ann").Times(2)
	f.locks(tenantA, first, 5)
	f.locks(tenantA, second, 5)
	f.replaces(tenantA, second, "v2:ann").Times(1)

	res, err := f.svc.Run(context.Background())

	require.NoError(t, err)
	assert.Equal(t, Result{Rehashed: 1, Current: 1}, res)
}

func TestRunCountsATenantBehindWhenARecordStillChangesAfterTheLastPass(t *testing.T) {
	f := newFix(t)
	f.claim(nil, behind(tenantA))
	f.latest(tenantA, 2)
	for version := int64(4); version < 7; version++ {
		r := stale(port.KindClient, rid(1), version)
		f.page(tenantA, port.KindClient, nil, r)
		f.page(tenantA, port.KindVendor, nil)
		f.opens(tenantA, r, "ann@example.com")
		f.locks(tenantA, r, version+1)
	}
	f.hashes(tenantA, "ann@example.com", "v2:ann").Times(3)

	res, err := f.svc.Run(context.Background())

	require.NoError(t, err)
	assert.Equal(t, Result{Behind: 1}, res, "an edit under way is no failure of the run")
}

func TestRunSkipsARecordThatIsGoneAtItsLock(t *testing.T) {
	f := newFix(t)
	r := stale(port.KindClient, rid(1), 4)
	f.claim(nil, behind(tenantA))
	f.latest(tenantA, 2)
	f.page(tenantA, port.KindClient, nil, r)
	f.page(tenantA, port.KindVendor, nil)
	f.opens(tenantA, r, "ann@example.com")
	f.hashes(tenantA, "ann@example.com", "v2:ann")
	f.stale.EXPECT().LockVersion(inTx(), tenantA, r.Ref).Return(int64(0), false, nil)

	res, err := f.svc.Run(context.Background())

	require.NoError(t, err)
	assert.Equal(t, Result{Current: 1}, res)
}

func TestRunSkipsATenantClosedWhileItRunsAndGoesOnToTheNext(t *testing.T) {
	f := newFix(t)
	r := stale(port.KindClient, rid(1), 4)
	f.claim(nil, behind(tenantA), current(tenantB))
	f.claim(after(tenantB))
	f.latest(tenantA, 2)
	f.latest(tenantB, 2)
	f.page(tenantA, port.KindClient, nil, r)
	f.opens(tenantA, r, "ann@example.com")
	f.hashes(tenantA, "ann@example.com", "v2:ann")
	f.locks(tenantA, r, 4)
	f.contacts.EXPECT().Replace(inTx(), tenantA, r.Ref.Kind, r.Ref.ID, []string{"v2:ann"}).Return(errcode.New(errcode.TenantClosed, ""))

	res, err := f.svc.Run(context.Background())

	require.NoError(t, err)
	assert.Equal(t, Result{Closed: 1, Current: 1}, res, "no further page of the closed tenant is read")
}

func TestRunCountsATenantWhoseStepFailedAsBehindAndGoesOnToTheNext(t *testing.T) {
	r := stale(port.KindClient, rid(1), 4)
	steps := []struct {
		name  string
		setup func(f *fix)
	}{
		{"the latest key version", func(f *fix) {
			f.crypto.EXPECT().LatestKeyVersion(outsideTx(), tenantA).Return(0, errBoom)
		}},
		{"the read of a page", func(f *fix) {
			f.latest(tenantA, 2)
			f.stale.EXPECT().StaleRecords(inTx(), tenantA, port.KindClient, 2, nil, 2).Return(nil, errBoom)
		}},
		{"the decryption", func(f *fix) {
			f.latest(tenantA, 2)
			f.page(tenantA, port.KindClient, nil, r)
			f.crypto.EXPECT().Decrypt(outsideTx(), tenantA, gomock.Any()).Return(nil, errBoom)
		}},
		{"the object of a record that is not an object", func(f *fix) {
			f.latest(tenantA, 2)
			f.page(tenantA, port.KindClient, nil, r)
			f.crypto.EXPECT().Decrypt(outsideTx(), tenantA, gomock.Any()).Return([][]byte{[]byte("[")}, nil)
		}},
		{"the hash", func(f *fix) {
			f.latest(tenantA, 2)
			f.page(tenantA, port.KindClient, nil, r)
			f.opens(tenantA, r, "ann@example.com")
			f.crypto.EXPECT().Hash(outsideTx(), tenantA, 2, "ann@example.com").Return("", errBoom)
		}},
		{"the lock", func(f *fix) {
			f.latest(tenantA, 2)
			f.page(tenantA, port.KindClient, nil, r)
			f.opens(tenantA, r, "ann@example.com")
			f.hashes(tenantA, "ann@example.com", "v2:ann")
			f.stale.EXPECT().LockVersion(inTx(), tenantA, r.Ref).Return(int64(0), false, errBoom)
		}},
		{"the replacement", func(f *fix) {
			f.latest(tenantA, 2)
			f.page(tenantA, port.KindClient, nil, r)
			f.opens(tenantA, r, "ann@example.com")
			f.hashes(tenantA, "ann@example.com", "v2:ann")
			f.locks(tenantA, r, 4)
			f.contacts.EXPECT().Replace(inTx(), tenantA, r.Ref.Kind, r.Ref.ID, []string{"v2:ann"}).Return(errBoom)
		}},
	}
	for _, tc := range steps {
		t.Run(tc.name, func(t *testing.T) {
			f := newFix(t)
			f.claim(nil, behind(tenantA), current(tenantB))
			f.claim(after(tenantB))
			f.latest(tenantB, 2)
			tc.setup(f)

			res, err := f.svc.Run(context.Background())

			require.NoError(t, err)
			assert.Equal(t, 1, res.Behind)
			assert.Equal(t, 1, res.Current)
			require.Len(t, res.Failures, 1)
			assert.Equal(t, tenantA, res.Failures[0].TenantID)
			assert.Error(t, res.Failures[0].Err)
			assert.Error(t, res.Err())
		})
	}
}

func TestRunPassesOverADamagedRecordAndCountsTheTenantAsBehind(t *testing.T) {
	f := newFix(t)
	bad, good, vend := stale(port.KindClient, rid(1), 4), stale(port.KindClient, rid(2), 4), stale(port.KindVendor, rid(3), 4)
	f.claim(nil, behind(tenantA))
	f.latest(tenantA, 2)
	f.page(tenantA, port.KindClient, nil, bad, good)
	f.page(tenantA, port.KindClient, after(rid(2)))
	f.page(tenantA, port.KindVendor, nil, vend)
	f.crypto.EXPECT().Decrypt(outsideTx(), tenantA, []port.Protected{{Table: port.KindClient, RowID: bad.Ref.ID, Ciphertext: bad.Ciphertext}}).
		Return(nil, errcode.Wrap(errcode.EncryptionUnavailable, "", port.ErrDamagedValue))
	f.rehash(tenantA, good, []string{"bob@example.com"}, []string{"v2:bob"})
	f.rehash(tenantA, vend, []string{"ann@example.com"}, []string{"v2:ann"})

	res, err := f.svc.Run(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 2, res.Rehashed)
	assert.Equal(t, 1, res.Behind)
	require.Len(t, res.Failures, 1)
	assert.ErrorIs(t, res.Failures[0].Err, port.ErrDamagedValue)
}

func TestRunAnswersAFailedClaim(t *testing.T) {
	f := newFix(t)
	f.claims.EXPECT().ClaimKeyVersions(outsideTx(), nil, 2).Return(nil, errBoom)

	_, err := f.svc.Run(context.Background())

	assert.ErrorIs(t, err, errBoom)
}

func TestRunStopsBetweenTenantsWhenItsContextIsCancelled(t *testing.T) {
	f := newFix(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.claim(nil, current(tenantA), current(tenantB))
	f.crypto.EXPECT().LatestKeyVersion(outsideTx(), tenantA).DoAndReturn(func(context.Context, uuid.UUID) (int, error) {
		cancel()
		return 2, nil
	})

	res, err := f.svc.Run(ctx)

	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 1, res.Current)
}

func TestRunStopsBetweenPagesWhenItsContextIsCancelled(t *testing.T) {
	f := newFix(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.claim(nil, behind(tenantA))
	f.latest(tenantA, 2)
	f.stale.EXPECT().StaleRecords(inTx(), tenantA, port.KindClient, 2, nil, 2).DoAndReturn(
		func(context.Context, uuid.UUID, string, int, *uuid.UUID, int) ([]port.StaleRecord, error) {
			cancel()
			return nil, nil
		})

	_, err := f.svc.Run(ctx)

	assert.ErrorIs(t, err, context.Canceled)
}

func TestResultErrNamesEachFailedTenant(t *testing.T) {
	assert.NoError(t, Result{}.Err())

	err := Result{Failures: []Failure{{TenantID: tenantA, Err: errBoom}, {TenantID: tenantB, Err: errors.New("other")}}}.Err()

	require.Error(t, err)
	assert.ErrorIs(t, err, errBoom)
	assert.Contains(t, err.Error(), tenantA.String())
	assert.Contains(t, err.Error(), tenantB.String())
	assert.Contains(t, err.Error(), "other")
}
