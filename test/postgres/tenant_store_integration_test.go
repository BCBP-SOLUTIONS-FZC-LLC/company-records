//go:build integration

package postgres_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	pgtenant "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/tenant"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

type tenantStoreFixture struct {
	tr    *postgres.Transactor
	store *pgtenant.Store
}

func newTenantStoreFixture(t *testing.T, lockWait time.Duration) tenantStoreFixture {
	t.Helper()
	pool := longLockPool(t)
	return tenantStoreFixture{tr: postgres.NewTransactor(pool, port.NopMetrics{}), store: pgtenant.NewStore(lockWait)}
}

func (f tenantStoreFixture) close(tenant uuid.UUID, at time.Time) (fresh bool, err error) {
	err = f.tr.RunInTenantTx(context.Background(), tenant, func(ctx context.Context) (err error) {
		fresh, err = f.store.Close(ctx, tenant, at)
		return err
	})
	return fresh, err
}

func (f tenantStoreFixture) batch(tenant uuid.UUID, table string, limit int) (n int, err error) {
	err = f.tr.RunAsDeletion(context.Background(), tenant, func(ctx context.Context) (err error) {
		n, err = f.store.DeleteBatch(ctx, tenant, table, limit)
		return err
	})
	return n, err
}

// tenantOutbox adds an unpublished event, a published event and a dead letter of the tenant, as the library would.
func tenantOutbox(t *testing.T, tenant uuid.UUID) (unpublished, published, dead uuid.UUID) {
	t.Helper()
	unpublished, published, dead = newID(), newID(), newID()
	a := admin(t)
	_, err := a.Exec(context.Background(), `INSERT INTO outbox_events (id, event_type, payload, tenant_id) VALUES ($1, 'x', '{}', $2)`, unpublished, tenant.String())
	require.NoError(t, err)
	_, err = a.Exec(context.Background(), `INSERT INTO outbox_events (id, event_type, payload, tenant_id, published_at) VALUES ($1, 'x', '{}', $2, now())`, published, tenant.String())
	require.NoError(t, err)
	_, err = a.Exec(context.Background(), `INSERT INTO outbox_dead_letters (id, event_type, payload, tenant_id, attempts, created_at) VALUES ($1, 'x', '{}', $2, 3, now())`, dead, tenant.String())
	require.NoError(t, err)
	return unpublished, published, dead
}

func adminCount(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, admin(t).QueryRow(context.Background(), sql, args...).Scan(&n), sql)
	return n
}

func TestTheClosureIsRecordedOnceAtTheGivenInstantAndRefusesLaterWrites(t *testing.T) {
	f := newTenantStoreFixture(t, 30*time.Second)
	tenant, other := newID(), newID()
	at := time.Date(2030, 5, 6, 7, 8, 9, 123456000, time.UTC)

	fresh, err := f.close(tenant, at)
	require.NoError(t, err)
	again, err := f.close(tenant, at.Add(time.Hour))
	require.NoError(t, err)

	assert.True(t, fresh)
	assert.False(t, again, "a repeat finds the row")
	var closedAt time.Time
	require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT closed_at FROM tenant_closure WHERE tenant_id = $1`, tenant).Scan(&closedAt))
	assert.True(t, at.Equal(closedAt), "the first instant stands")
	assert.Zero(t, adminCount(t, `SELECT count(*) FROM tenant_closure WHERE tenant_id = $1`, other))

	err = f.tr.RunInTenantTx(context.Background(), tenant, func(ctx context.Context) error {
		tx, _ := postgres.TxFrom(ctx)
		_, err := tx.Exec(ctx, `INSERT INTO trade (id, tenant_id, name) VALUES ($1, $2, 'Late')`, newID(), tenant)
		return err
	})
	assert.Equal(t, errcode.TenantClosed, codeOf(t, err))
}

func TestTheClosureWaitsForARunningWriteAndThenTakesTheRow(t *testing.T) {
	f := newTenantStoreFixture(t, time.Minute)
	tenant := newID()
	writing := begin(t, "cr_app", tenant)
	exec(t, writing, `INSERT INTO trade (id, tenant_id, name) VALUES ($1, $2, 'Running')`, newID(), tenant)

	var wg sync.WaitGroup
	var fresh bool
	var err error
	wg.Go(func() { fresh, err = f.close(tenant, time.Now()) })
	waitForBlockedBackend(t, "pg_advisory_xact_lock")
	require.NoError(t, writing.Commit(context.Background()))
	wg.Wait()

	require.NoError(t, err)
	assert.True(t, fresh)
	assert.Equal(t, 1, adminCount(t, `SELECT count(*) FROM trade WHERE tenant_id = $1`, tenant), "the write that was running finished first")
}

func TestTheClosureGivesUpWhenARunningWriteHoldsTheLockPastTheWait(t *testing.T) {
	f := newTenantStoreFixture(t, 200*time.Millisecond)
	tenant := newID()
	writing := begin(t, "cr_app", tenant)
	exec(t, writing, `INSERT INTO trade (id, tenant_id, name) VALUES ($1, $2, 'Running')`, newID(), tenant)

	_, err := f.close(tenant, time.Now())

	assert.Equal(t, errcode.ServiceUnavailable, codeOf(t, err))
	assert.Zero(t, adminCount(t, `SELECT count(*) FROM tenant_closure WHERE tenant_id = $1`, tenant), "no closure row is left")
}

func TestEachBatchDeletesRowsOfOneTableAndTenantInTheOrderOfTheDesign(t *testing.T) {
	f := newTenantStoreFixture(t, 30*time.Second)
	mine, theirs := seed(t, newID()), seed(t, newID())
	unpublished, published, dead := tenantOutbox(t, mine.tenant)
	theirUnpublished, _, theirDead := tenantOutbox(t, theirs.tenant)

	for _, table := range port.DeletionOrder() {
		n, err := f.batch(mine.tenant, table, 10)
		require.NoError(t, err, table)
		assert.Equal(t, 1, n, table)
	}

	for _, table := range []string{"client", "vendor", "trade", "vendor_trade", "contact_lookup", "library_item", "library_item_version", "idempotency_key"} {
		assert.Zero(t, adminCount(t, `SELECT count(*) FROM `+table+` WHERE tenant_id = $1`, mine.tenant), table)
		assert.Equal(t, 1, adminCount(t, `SELECT count(*) FROM `+table+` WHERE tenant_id = $1`, theirs.tenant), table+" of another tenant")
	}
	assert.Zero(t, adminCount(t, `SELECT count(*) FROM outbox_events WHERE id = $1`, unpublished), "an unpublished event goes")
	assert.Equal(t, 1, adminCount(t, `SELECT count(*) FROM outbox_events WHERE id = $1`, published), "a published event stays")
	assert.Zero(t, adminCount(t, `SELECT count(*) FROM outbox_dead_letters WHERE id = $1`, dead))
	assert.Equal(t, 1, adminCount(t, `SELECT count(*) FROM outbox_events WHERE id = $1`, theirUnpublished))
	assert.Equal(t, 1, adminCount(t, `SELECT count(*) FROM outbox_dead_letters WHERE id = $1`, theirDead))
	assert.Equal(t, 1, adminCount(t, `SELECT count(*) FROM pending_audit_entries WHERE tenant_id = $1`, mine.tenant), "the audit buffer is not deleted")
}

func TestABatchTakesAtMostTheLimitAndTheNextTakesTheRest(t *testing.T) {
	f := newTenantStoreFixture(t, 30*time.Second)
	tenant := newID()
	commitAs(t, "cr_app", tenant, func(tx pgx.Tx) {
		for range 5 {
			exec(t, tx, `INSERT INTO trade (id, tenant_id, name) VALUES ($1, $2, $3)`, newID(), tenant, "T"+newID().String())
		}
	})

	var got []int
	for range 3 {
		n, err := f.batch(tenant, port.TableTrades, 2)
		require.NoError(t, err)
		got = append(got, n)
	}

	assert.Equal(t, []int{2, 2, 1}, got)
	n, err := f.batch(tenant, port.TableTrades, 2)
	require.NoError(t, err)
	assert.Zero(t, n, "a table with nothing left deletes nothing")
}

// orderedEvent adds an unpublished event of an ordering key; a waiting one is due at infinity, as the library leaves it.
func orderedEvent(t *testing.T, tenant uuid.UUID, key string, sequence int, waiting bool) uuid.UUID {
	t.Helper()
	id := newID()
	_, err := admin(t).Exec(context.Background(), `INSERT INTO outbox_events (id, event_type, payload, tenant_id, ordering_key, ordering_seq, scheduled_at)
		VALUES ($1, 'x', '{}', $2, $3, $4, CASE WHEN $5 THEN 'infinity'::timestamptz ELSE now() END)`, id, tenant.String(), key, sequence, waiting)
	require.NoError(t, err)
	return id
}

func TestTheOutboxPurgeTakesEveryUnpublishedEventOfTheTenantAndTheDeadLettersGoInBatches(t *testing.T) {
	f := newTenantStoreFixture(t, 30*time.Second)
	tenant, other := newID(), newID()
	for range 3 {
		tenantOutbox(t, tenant)
	}
	key := newID().String()
	orderedEvent(t, tenant, key, 1, false)
	orderedEvent(t, tenant, key, 2, true)
	theirs, theirPublished, _ := tenantOutbox(t, other)
	// Nothing of its key is ahead of it, so a promotion that reached past the tenant's keys would make it due.
	theirWaiting := orderedEvent(t, other, newID().String(), 1, true)

	all, err := f.batch(tenant, port.TableOutboxEvents, 2)
	require.NoError(t, err)
	again, err := f.batch(tenant, port.TableOutboxEvents, 2)
	require.NoError(t, err)
	dead, err := f.batch(tenant, port.TableDeadLetters, 2)
	require.NoError(t, err)
	rest, err := f.batch(tenant, port.TableDeadLetters, 2)
	require.NoError(t, err)

	assert.Equal(t, []int{5, 0, 2, 1}, []int{all, again, dead, rest})
	assert.Zero(t, adminCount(t, `SELECT count(*) FROM outbox_events WHERE tenant_id = $1 AND published_at IS NULL`, tenant.String()))
	assert.Equal(t, 3, adminCount(t, `SELECT count(*) FROM outbox_events WHERE tenant_id = $1 AND published_at IS NOT NULL`, tenant.String()))
	assert.Equal(t, 2, adminCount(t, `SELECT count(*) FROM outbox_events WHERE id = ANY($1)`, []uuid.UUID{theirs, theirPublished}))
	assert.Equal(t, 1, adminCount(t, `SELECT count(*) FROM outbox_events WHERE id = $1 AND scheduled_at = 'infinity'`, theirWaiting))
}

func TestTheClosureFailsWhenTheDatabaseRefusesAStepOfIt(t *testing.T) {
	f := newTenantStoreFixture(t, 30*time.Second)
	tenant := newID()

	errCanceled := f.tr.RunInTenantTx(context.Background(), tenant, func(ctx context.Context) error {
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		_, err := f.store.Close(cancelled, tenant, time.Now())
		return err
	})
	errRole := f.tr.RunAsDeletion(context.Background(), tenant, func(ctx context.Context) error {
		_, err := f.store.Close(ctx, tenant, time.Now())
		return err
	})

	assert.ErrorContains(t, errCanceled, "set the lock wait")
	assert.ErrorContains(t, errRole, "record the closure", "the deletion role inserts no closure")
	assert.Zero(t, adminCount(t, `SELECT count(*) FROM tenant_closure WHERE tenant_id = $1`, tenant))
}

func TestABatchOfAnUnknownTableOrOutsideTheDeletionRoleOrATransactionFails(t *testing.T) {
	f := newTenantStoreFixture(t, 30*time.Second)
	w := seed(t, newID())

	_, errTable := f.batch(w.tenant, "pending_audit_entries", 10)
	errRole := f.tr.RunInTenantTx(context.Background(), w.tenant, func(ctx context.Context) error {
		_, err := f.store.DeleteBatch(ctx, w.tenant, port.TableClients, 10)
		return err
	})
	_, errTx := f.store.DeleteBatch(context.Background(), w.tenant, port.TableClients, 10)
	_, errClose := f.store.Close(context.Background(), w.tenant, time.Now())

	assert.ErrorContains(t, errTable, "pending_audit_entries")
	assert.Error(t, errRole, "the application role deletes no client")
	assert.ErrorIs(t, errTx, postgres.ErrNoTx)
	assert.ErrorIs(t, errClose, postgres.ErrNoTx)
	assert.Equal(t, 1, adminCount(t, `SELECT count(*) FROM client WHERE tenant_id = $1`, w.tenant))
}
