package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pgidem "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/idempotency"
)

type fakeKeys struct {
	claimed  []pgidem.Expired
	claimErr error
	deleteAt map[uuid.UUID]error
	deleted  map[uuid.UUID][]string
	batch    int32
}

func (f *fakeKeys) ClaimExpired(_ context.Context, batch int32) ([]pgidem.Expired, error) {
	f.batch = batch
	return f.claimed, f.claimErr
}

func (f *fakeKeys) Delete(_ context.Context, tenant uuid.UUID, keys []string) (int64, error) {
	if err := f.deleteAt[tenant]; err != nil {
		return 0, err
	}
	if f.deleted == nil {
		f.deleted = map[uuid.UUID][]string{}
	}
	f.deleted[tenant] = keys
	return int64(len(keys)), nil
}

type fakeTx struct{ tenants []uuid.UUID }

func (f *fakeTx) RunInTenantTx(ctx context.Context, tenant uuid.UUID, fn func(context.Context) error) error {
	f.tenants = append(f.tenants, tenant)
	return fn(ctx)
}

func TestPruneIdempotencyDeletesEachTenantsKeysInItsOwnTransaction(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	keys := &fakeKeys{claimed: []pgidem.Expired{{TenantID: a, Keys: []string{"k1", "k2"}}, {TenantID: b, Keys: []string{"k3"}}}}
	tx := &fakeTx{}

	items, err := pruneIdempotency(context.Background(), keys, tx)

	require.NoError(t, err)
	assert.Equal(t, map[string]int{"deleted": 3}, items)
	assert.Equal(t, []uuid.UUID{a, b}, tx.tenants)
	assert.Equal(t, []string{"k3"}, keys.deleted[b])
	assert.EqualValues(t, 5000, keys.batch, "one run claims 5,000 keys")
}

// retriedTx runs its function twice, as a transaction that met a deadlock is.
type retriedTx struct{}

func (retriedTx) RunInTenantTx(ctx context.Context, _ uuid.UUID, fn func(context.Context) error) error {
	if err := fn(ctx); err != nil {
		return err
	}
	return fn(ctx)
}

func TestPruneIdempotencyCountsARetriedDeleteOnce(t *testing.T) {
	keys := &fakeKeys{claimed: []pgidem.Expired{{TenantID: uuid.New(), Keys: []string{"k1", "k2"}}}}

	items, err := pruneIdempotency(context.Background(), keys, retriedTx{})

	require.NoError(t, err)
	assert.Equal(t, map[string]int{"deleted": 2}, items)
}

func TestPruneIdempotencyReportsAFailedClaimAndAFailedDelete(t *testing.T) {
	_, err := pruneIdempotency(context.Background(), &fakeKeys{claimErr: errors.New("down")}, &fakeTx{})
	assert.ErrorContains(t, err, "claim expired keys")

	a := uuid.New()
	keys := &fakeKeys{claimed: []pgidem.Expired{{TenantID: a, Keys: []string{"k1"}}}, deleteAt: map[uuid.UUID]error{a: errors.New("locked")}}
	items, err := pruneIdempotency(context.Background(), keys, &fakeTx{})
	assert.ErrorContains(t, err, a.String())
	assert.Equal(t, 0, items["deleted"])
}

func TestPruneOutboxRepeatsUntilABatchComesBackShort(t *testing.T) {
	results := []int64{outboxBatch, outboxBatch, 7}
	var afters []time.Duration
	prune := func(_ context.Context, after time.Duration, limit int) (int64, error) {
		afters = append(afters, after)
		assert.Equal(t, outboxBatch, limit)
		n := results[0]
		results = results[1:]
		return n, nil
	}

	items, err := pruneOutbox(context.Background(), prune, 8*24*time.Hour)

	require.NoError(t, err)
	assert.Equal(t, map[string]int{"deleted": 2*outboxBatch + 7}, items)
	assert.Equal(t, []time.Duration{8 * 24 * time.Hour, 8 * 24 * time.Hour, 8 * 24 * time.Hour}, afters)
}

func TestPruneOutboxReportsAFailureAndStopsWhenCancelled(t *testing.T) {
	failing := func(context.Context, time.Duration, int) (int64, error) { return 3, errors.New("down") }
	items, err := pruneOutbox(context.Background(), failing, time.Hour)
	assert.ErrorContains(t, err, "prune published events")
	assert.Equal(t, 3, items["deleted"])

	ctx, cancel := context.WithCancel(context.Background())
	full := func(context.Context, time.Duration, int) (int64, error) { cancel(); return outboxBatch, nil }
	_, err = pruneOutbox(ctx, full, time.Hour)
	assert.ErrorIs(t, err, context.Canceled)
}
