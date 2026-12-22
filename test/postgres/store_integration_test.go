//go:build integration

package postgres_test

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	pgidem "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/idempotency"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/idempotency"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

type storeFixture struct {
	tr     *postgres.Transactor
	store  *pgidem.Store
	tenant uuid.UUID
	now    time.Time
}

func newStoreFixture(t *testing.T) storeFixture {
	t.Helper()
	pool := appPool(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	return storeFixture{tr: postgres.NewTransactor(pool, port.NopMetrics{}), store: pgidem.NewStore(pool, fixedClock{at: now}), tenant: newID(), now: now}
}

func (f storeFixture) in(t *testing.T, fn func(ctx context.Context)) {
	t.Helper()
	require.NoError(t, f.tr.RunInTenantTx(context.Background(), f.tenant, func(ctx context.Context) error {
		fn(ctx)
		return nil
	}))
}

func TestEveryStoreCallReportsADatabaseFailure(t *testing.T) {
	f := newStoreFixture(t)
	key := "key-" + newID().String()
	until := f.now.Add(time.Minute)

	err := f.tr.RunInTenantTx(context.Background(), f.tenant, func(ctx context.Context) error {
		poison(t, ctx)
		_, errLock := f.store.Lock(ctx, f.tenant, key)
		_, errInsert := f.store.InsertCompleted(ctx, f.tenant, key, "fp", idempotency.Result{Status: http.StatusOK})
		errTake := f.store.TakeOver(ctx, f.tenant, key, until)
		errComplete := f.store.Complete(ctx, f.tenant, key, idempotency.Result{Status: http.StatusOK})
		errRelease := f.store.Release(ctx, f.tenant, key)
		_, errDelete := f.store.Delete(ctx, f.tenant, []string{key})
		for name, e := range map[string]error{"lock": errLock, "insert": errInsert, "take over": errTake, "complete": errComplete, "release": errRelease, "delete": errDelete} {
			assert.Error(t, e, name)
		}
		return assert.AnError
	})

	require.ErrorIs(t, err, assert.AnError)
}

func TestClaimExpiredReportsADatabaseFailure(t *testing.T) {
	f := newStoreFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := f.store.ClaimExpired(ctx, 10)

	assert.Error(t, err)
}

func TestACompletedKeyIsFoundAndReplays(t *testing.T) {
	f := newStoreFixture(t)
	key, result := "key-"+newID().String(), idempotency.Result{Status: http.StatusCreated, ID: newID()}

	f.in(t, func(ctx context.Context) {
		existing, err := f.store.InsertCompleted(ctx, f.tenant, key, "fp-1", result)
		require.NoError(t, err)
		assert.Nil(t, existing)
	})

	f.in(t, func(ctx context.Context) {
		rec, err := f.store.Find(ctx, f.tenant, key)
		require.NoError(t, err)
		require.NotNil(t, rec)
		assert.Equal(t, "fp-1", rec.Fingerprint)
		assert.Equal(t, &result, rec.Result)
		assert.Nil(t, rec.LeaseUntil)

		again, err := f.store.InsertCompleted(ctx, f.tenant, key, "fp-2", idempotency.Result{Status: http.StatusOK})
		require.NoError(t, err)
		assert.Equal(t, "fp-1", again.Fingerprint, "a second insert writes nothing and returns the first row")
		missing, err := f.store.Find(ctx, f.tenant, "key-"+newID().String())
		require.NoError(t, err)
		assert.Nil(t, missing)
	})
	var expires time.Time
	require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT expires_at FROM idempotency_key WHERE tenant_id = $1 AND idempotency_key = $2`, f.tenant, key).Scan(&expires))
	assert.True(t, expires.Equal(f.now.Add(idempotency.TTL)), "the key lives for the TTL from the store's clock")
}

func TestALeasedKeyIsTakenOverThenCompleted(t *testing.T) {
	f := newStoreFixture(t)
	key := "key-" + newID().String()
	lease := f.now.Add(idempotency.Lease)

	f.in(t, func(ctx context.Context) {
		existing, err := f.store.Lease(ctx, f.tenant, key, "fp", lease)
		require.NoError(t, err)
		assert.Nil(t, existing)
	})
	var expires time.Time
	require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT expires_at FROM idempotency_key WHERE tenant_id = $1 AND idempotency_key = $2`, f.tenant, key).Scan(&expires))
	assert.True(t, expires.Equal(f.now.Add(24*time.Hour)), "expires 24 h after the store's clock, got %s", expires)
	f.in(t, func(ctx context.Context) {
		rec, err := f.store.Lock(ctx, f.tenant, key)
		require.NoError(t, err)
		require.NotNil(t, rec)
		assert.Nil(t, rec.Result, "a leased row has no result")
		require.NotNil(t, rec.LeaseUntil)
		assert.True(t, rec.LeaseUntil.Equal(lease))

		later := lease.Add(time.Minute)
		require.NoError(t, f.store.TakeOver(ctx, f.tenant, key, later))
		rec, err = f.store.Find(ctx, f.tenant, key)
		require.NoError(t, err)
		assert.True(t, rec.LeaseUntil.Equal(later))

		again, err := f.store.Lease(ctx, f.tenant, key, "other", lease)
		require.NoError(t, err)
		assert.Equal(t, "fp", again.Fingerprint, "a second lease returns the row")
	})
	f.in(t, func(ctx context.Context) {
		require.NoError(t, f.store.Complete(ctx, f.tenant, key, idempotency.Result{Status: http.StatusNoContent}))
		rec, err := f.store.Find(ctx, f.tenant, key)
		require.NoError(t, err)
		assert.Equal(t, &idempotency.Result{Status: http.StatusNoContent}, rec.Result)
		assert.Nil(t, rec.LeaseUntil, "completing clears the lease")

		assert.ErrorIs(t, f.store.Complete(ctx, f.tenant, key, idempotency.Result{Status: http.StatusOK}), pgidem.ErrNotInFlight)
		assert.ErrorIs(t, f.store.TakeOver(ctx, f.tenant, key, lease), pgidem.ErrNotInFlight)
	})
}

func TestReleaseDeletesALeasedRowOnly(t *testing.T) {
	f := newStoreFixture(t)
	leased, done := "key-"+newID().String(), "key-"+newID().String()

	f.in(t, func(ctx context.Context) {
		_, err := f.store.Lease(ctx, f.tenant, leased, "fp", f.now.Add(idempotency.Lease))
		require.NoError(t, err)
		_, err = f.store.InsertCompleted(ctx, f.tenant, done, "fp", idempotency.Result{Status: 200})
		require.NoError(t, err)
	})
	f.in(t, func(ctx context.Context) {
		require.NoError(t, f.store.Release(ctx, f.tenant, leased))
		require.NoError(t, f.store.Release(ctx, f.tenant, done))
		rec, err := f.store.Find(ctx, f.tenant, leased)
		require.NoError(t, err)
		assert.Nil(t, rec)
		rec, err = f.store.Find(ctx, f.tenant, done)
		require.NoError(t, err)
		assert.NotNil(t, rec, "a completed row is not released")
	})
}

func TestARepeatWaitsForTheTransactionThatInsertsTheKey(t *testing.T) {
	f := newStoreFixture(t)
	key := "key-" + newID().String()
	first := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unblock)

	var wg sync.WaitGroup
	wg.Add(1)
	var firstErr error
	go func() {
		defer wg.Done()
		firstErr = f.tr.RunInTenantTx(context.Background(), f.tenant, func(ctx context.Context) error {
			if _, err := f.store.InsertCompleted(ctx, f.tenant, key, "fp", idempotency.Result{Status: 201, ID: newID()}); err != nil {
				return err
			}
			close(first)
			<-release
			return nil
		})
	}()
	<-first

	var existing *idempotency.Record
	var secondErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		secondErr = f.tr.RunInTenantTx(context.Background(), f.tenant, func(ctx context.Context) error {
			var err error
			existing, err = f.store.InsertCompleted(ctx, f.tenant, key, "fp", idempotency.Result{Status: 201})
			return err
		})
	}()
	waitForBlockedBackend(t, "idempotency_key")
	unblock()
	wg.Wait()

	require.NoError(t, firstErr)
	require.NoError(t, secondErr)
	require.NotNil(t, existing, "the repeat waited on the primary key, then read the committed row")
	assert.Equal(t, 201, existing.Result.Status)
}

func TestAKeyPastItsExpiryCountsAsAbsentAndIsTakenOver(t *testing.T) {
	f := newStoreFixture(t)
	yesterday := pgidem.NewStore(appPool(t), fixedClock{at: f.now.Add(-idempotency.TTL - time.Second)})
	completed, leased := "key-"+newID().String(), "key-"+newID().String()
	f.in(t, func(ctx context.Context) {
		_, err := yesterday.InsertCompleted(ctx, f.tenant, completed, "old", idempotency.Result{Status: 201, ID: newID()})
		require.NoError(t, err)
		_, err = yesterday.InsertCompleted(ctx, f.tenant, leased, "old", idempotency.Result{Status: 201, ID: newID()})
		require.NoError(t, err)
	})

	f.in(t, func(ctx context.Context) {
		rec, err := f.store.Find(ctx, f.tenant, completed)
		require.NoError(t, err)
		assert.Nil(t, rec, "the prune has not removed it, and it no longer replays")

		id := newID()
		existing, err := f.store.InsertCompleted(ctx, f.tenant, completed, "new", idempotency.Result{Status: 200, ID: id})
		require.NoError(t, err)
		assert.Nil(t, existing)
		rec, err = f.store.Find(ctx, f.tenant, completed)
		require.NoError(t, err)
		require.NotNil(t, rec)
		assert.Equal(t, "new", rec.Fingerprint)
		assert.Equal(t, &idempotency.Result{Status: 200, ID: id}, rec.Result)

		lease := f.now.Add(idempotency.Lease)
		existing, err = f.store.Lease(ctx, f.tenant, leased, "new", lease)
		require.NoError(t, err)
		assert.Nil(t, existing)
		rec, err = f.store.Find(ctx, f.tenant, leased)
		require.NoError(t, err)
		require.NotNil(t, rec)
		assert.Equal(t, "new", rec.Fingerprint)
		assert.Nil(t, rec.Result, "nothing of the old row stays")
		require.NotNil(t, rec.LeaseUntil)
		assert.True(t, lease.Equal(*rec.LeaseUntil))
	})
}

func TestAKeyDeletedWhileARepeatReadsItIsInsertedByTheRepeat(t *testing.T) {
	f := newStoreFixture(t)
	key := "key-" + newID().String()
	f.in(t, func(ctx context.Context) {
		_, err := f.store.Lease(ctx, f.tenant, key, "fp", f.now.Add(idempotency.Lease))
		require.NoError(t, err)
	})
	// The holder locks the row first, so the repeat finds it there and then waits to read it; then the row goes.
	holder := begin(t, "cr_app", f.tenant)
	exec(t, holder, `SELECT 1 FROM idempotency_key WHERE idempotency_key = $1 FOR UPDATE`, key)

	var existing, stored *idempotency.Record
	var repeatErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		repeatErr = f.tr.RunInTenantTx(context.Background(), f.tenant, func(ctx context.Context) error {
			var err error
			if existing, err = f.store.Lease(ctx, f.tenant, key, "fp", f.now.Add(idempotency.Lease)); err != nil {
				return err
			}
			stored, err = f.store.Find(ctx, f.tenant, key)
			return err
		})
	}()
	waitForBlockedBackend(t, "idempotency_key")
	exec(t, holder, `DELETE FROM idempotency_key WHERE idempotency_key = $1`, key)
	require.NoError(t, holder.Commit(context.Background()))
	wg.Wait()

	require.NoError(t, repeatErr)
	assert.Nil(t, existing)
	assert.NotNil(t, stored, "a repeat that is told it holds the key has a row for it")
}

func TestExpiredKeysAreClaimedAndDeletedPerTenant(t *testing.T) {
	jobPool, err := openPool(t, postgres.RoleJob, postgres.PoolSpec{Name: "job", Role: postgres.RoleJob, TenantScoped: true}, testDatabase)
	require.NoError(t, err)
	tr := postgres.NewTransactor(jobPool, port.NopMetrics{})
	store := pgidem.NewStore(jobPool, fixedClock{at: time.Now()})
	a, b := newID(), newID()
	for _, tenant := range []uuid.UUID{a, b} {
		commitAs(t, "cr_app", tenant, func(tx pgx.Tx) {
			exec(t, tx, `INSERT INTO idempotency_key (tenant_id, idempotency_key, fingerprint, response_status, expires_at)
				VALUES ($1::uuid, 'old-1-' || $1::text, 'f', 200, now() - interval '2 hours'), ($1::uuid, 'old-2-' || $1::text, 'f', 200, now() - interval '1 hour'),
				       ($1::uuid, 'new-1-' || $1::text, 'f', 200, now() + interval '1 hour')`, tenant)
		})
	}

	claimed, err := store.ClaimExpired(context.Background(), 100000)
	require.NoError(t, err)
	byTenant := map[uuid.UUID][]string{}
	for _, c := range claimed {
		byTenant[c.TenantID] = c.Keys
	}
	assert.ElementsMatch(t, []string{"old-1-" + a.String(), "old-2-" + a.String()}, byTenant[a])

	for _, tenant := range []uuid.UUID{a, b} {
		var deleted int64
		require.NoError(t, tr.RunInTenantTx(context.Background(), tenant, func(ctx context.Context) error {
			var err error
			deleted, err = store.Delete(ctx, tenant, byTenant[tenant])
			return err
		}))
		assert.EqualValues(t, 2, deleted, "only the expired keys of the tenant go")
		assert.Equal(t, 1, count(t, begin(t, "cr_app", tenant), `SELECT count(*) FROM idempotency_key`))
	}
}

func TestStoreMethodsNeedATransaction(t *testing.T) {
	f := newStoreFixture(t)
	ctx := context.Background()

	_, err := f.store.Find(ctx, f.tenant, "k")
	assert.ErrorIs(t, err, postgres.ErrNoTx)
	_, err = f.store.Lock(ctx, f.tenant, "k")
	assert.ErrorIs(t, err, postgres.ErrNoTx)
	_, err = f.store.Lease(ctx, f.tenant, "k", "f", f.now)
	assert.ErrorIs(t, err, postgres.ErrNoTx)
	_, err = f.store.InsertCompleted(ctx, f.tenant, "k", "f", idempotency.Result{})
	assert.ErrorIs(t, err, postgres.ErrNoTx)
	assert.ErrorIs(t, f.store.TakeOver(ctx, f.tenant, "k", f.now), postgres.ErrNoTx)
	assert.ErrorIs(t, f.store.Complete(ctx, f.tenant, "k", idempotency.Result{}), postgres.ErrNoTx)
	assert.ErrorIs(t, f.store.Release(ctx, f.tenant, "k"), postgres.ErrNoTx)
	_, err = f.store.Delete(ctx, f.tenant, nil)
	assert.ErrorIs(t, err, postgres.ErrNoTx)
}
