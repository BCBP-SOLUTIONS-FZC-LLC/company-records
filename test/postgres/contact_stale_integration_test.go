//go:build integration

package postgres_test

import (
	"bytes"
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	pgcontact "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/contact"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

type staleFixture struct {
	tr     *postgres.Transactor
	store  *pgcontact.StaleStore
	tenant uuid.UUID
}

func newStaleFixture(t *testing.T) staleFixture {
	t.Helper()
	return staleFixture{tr: postgres.NewTransactor(rehashJobPool(t), port.NopMetrics{}), store: pgcontact.NewStaleStore(), tenant: newID()}
}

func (f staleFixture) in(t *testing.T, fn func(ctx context.Context) error) error {
	t.Helper()
	return f.tr.RunInTenantTx(context.Background(), f.tenant, fn)
}

func (f staleFixture) read(t *testing.T, kind string, version int, after *uuid.UUID, limit int) []port.StaleRecord {
	t.Helper()
	var got []port.StaleRecord
	require.NoError(t, f.in(t, func(ctx context.Context) error {
		var err error
		got, err = f.store.StaleRecords(ctx, f.tenant, kind, version, after, limit)
		return err
	}))
	return got
}

func TestStaleRecordsAreThoseHoldingAHashOfAnotherKeyVersionInIdOrderWithTheirVersionAndObject(t *testing.T) {
	f := newStaleFixture(t)
	c1 := rehashRecord(t, f.tenant, port.KindClient, 4, `{"contacts":[]}`, "v1:a")
	c2 := rehashRecord(t, f.tenant, port.KindClient, 1, "", "v2:b")
	c3 := rehashRecord(t, f.tenant, port.KindClient, 9, "", "v2:c", "v1:d")
	rehashRecord(t, f.tenant, port.KindClient, 1, "")
	v1 := rehashRecord(t, f.tenant, port.KindVendor, 2, `{"contacts":[]}`, "v3:e")
	elsewhere := newID()
	rehashRecord(t, elsewhere, port.KindClient, 1, "", "v1:f")
	client := func(id uuid.UUID, version int64, object string) port.StaleRecord {
		return port.StaleRecord{Ref: port.RecordRef{Kind: port.KindClient, ID: id}, RecordVersion: version, Ciphertext: object}
	}

	atTwo := f.read(t, port.KindClient, 2, nil, 10)
	atOne := f.read(t, port.KindClient, 1, nil, 10)
	vendors := f.read(t, port.KindVendor, 2, nil, 10)

	assert.Equal(t, staleByID(client(c1, 4, `{"contacts":[]}`), client(c3, 9, "")), atTwo,
		"a record with only current hashes or none is left out, and a record with no object has no ciphertext")
	assert.Equal(t, staleByID(client(c2, 1, ""), client(c3, 9, "")), atOne, "the version asked for is the one kept")
	assert.Equal(t, []port.StaleRecord{{Ref: port.RecordRef{Kind: port.KindVendor, ID: v1}, RecordVersion: 2, Ciphertext: `{"contacts":[]}`}}, vendors)
}

// staleByID orders records by id, the order the store reads them in.
func staleByID(records ...port.StaleRecord) []port.StaleRecord {
	slices.SortFunc(records, func(a, b port.StaleRecord) int { return bytes.Compare(a.Ref.ID[:], b.Ref.ID[:]) })
	return records
}

func TestStaleRecordsPageByIdAfterTheLastRecordRead(t *testing.T) {
	f := newStaleFixture(t)
	ids := sortedIDs(
		rehashRecord(t, f.tenant, port.KindVendor, 1, "", "v1:a"),
		rehashRecord(t, f.tenant, port.KindVendor, 1, "", "v1:b"),
		rehashRecord(t, f.tenant, port.KindVendor, 1, "", "v1:c"),
	)

	first := f.read(t, port.KindVendor, 2, nil, 2)
	require.Len(t, first, 2)
	second := f.read(t, port.KindVendor, 2, &first[1].Ref.ID, 2)
	require.Len(t, second, 1)
	third := f.read(t, port.KindVendor, 2, &second[0].Ref.ID, 2)

	assert.Equal(t, ids, []uuid.UUID{first[0].Ref.ID, first[1].Ref.ID, second[0].Ref.ID})
	assert.Empty(t, third)
}

func TestARecordWithManyStaleHashesIsReadOnce(t *testing.T) {
	f := newStaleFixture(t)
	id := rehashRecord(t, f.tenant, port.KindClient, 1, "", "v1:a", "v1:b", "v3:c")

	got := f.read(t, port.KindClient, 2, nil, 10)

	require.Len(t, got, 1)
	assert.Equal(t, id, got[0].Ref.ID)
}

func TestLockVersionGivesTheVersionAndHoldsTheRowUntilTheTransactionEnds(t *testing.T) {
	f := newStaleFixture(t)
	c := rehashRecord(t, f.tenant, port.KindClient, 7, "", "v1:a")
	v := rehashRecord(t, f.tenant, port.KindVendor, 3, "", "v1:b")

	for _, tc := range []struct {
		ref     port.RecordRef
		table   string
		version int64
	}{
		{port.RecordRef{Kind: port.KindClient, ID: c}, "client", 7},
		{port.RecordRef{Kind: port.KindVendor, ID: v}, "vendor", 3},
	} {
		require.NoError(t, f.in(t, func(ctx context.Context) error {
			version, found, err := f.store.LockVersion(ctx, f.tenant, tc.ref)
			require.NoError(t, err)
			assert.True(t, found)
			assert.Equal(t, tc.version, version)

			other := begin(t, "cr_app", f.tenant)
			err = tryExec(other, `SELECT 1 FROM `+tc.table+` WHERE id = $1 FOR UPDATE NOWAIT`, tc.ref.ID)
			assert.Equal(t, "55P03", sqlState(err), "a second writer finds the row locked")
			return nil
		}))
	}
}

func TestLockVersionOfAMissingRecordOrAnotherTenantsFindsNothing(t *testing.T) {
	f := newStaleFixture(t)
	elsewhere := newID()
	theirs := rehashRecord(t, elsewhere, port.KindClient, 1, "", "v1:a")

	for _, ref := range []port.RecordRef{
		{Kind: port.KindClient, ID: newID()},
		{Kind: port.KindVendor, ID: newID()},
		{Kind: port.KindClient, ID: theirs},
	} {
		require.NoError(t, f.in(t, func(ctx context.Context) error {
			version, found, err := f.store.LockVersion(ctx, f.tenant, ref)
			require.NoError(t, err)
			assert.False(t, found)
			assert.Zero(t, version)
			return nil
		}))
	}
}

func TestTheStaleStoreNeedsATransactionAndAKnownKind(t *testing.T) {
	f := newStaleFixture(t)

	_, err := f.store.StaleRecords(context.Background(), f.tenant, port.KindClient, 2, nil, 1)
	assert.ErrorIs(t, err, postgres.ErrNoTx)
	_, _, err = f.store.LockVersion(context.Background(), f.tenant, port.RecordRef{Kind: port.KindClient, ID: newID()})
	assert.ErrorIs(t, err, postgres.ErrNoTx)

	require.NoError(t, f.in(t, func(ctx context.Context) error {
		_, err := f.store.StaleRecords(ctx, f.tenant, "library", 2, nil, 1)
		assert.Error(t, err)
		_, _, err = f.store.LockVersion(ctx, f.tenant, port.RecordRef{Kind: "library", ID: newID()})
		assert.Error(t, err)
		return nil
	}))
}

func TestEveryStaleStoreCallReportsADatabaseFailure(t *testing.T) {
	f := newStaleFixture(t)

	err := f.in(t, func(ctx context.Context) error {
		poison(t, ctx)
		for _, kind := range []string{port.KindClient, port.KindVendor} {
			_, err := f.store.StaleRecords(ctx, f.tenant, kind, 2, nil, 1)
			assert.Error(t, err, kind)
			_, _, err = f.store.LockVersion(ctx, f.tenant, port.RecordRef{Kind: kind, ID: newID()})
			assert.Error(t, err, kind)
		}
		return assert.AnError
	})

	require.ErrorIs(t, err, assert.AnError)
}
