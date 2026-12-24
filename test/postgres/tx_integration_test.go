//go:build integration

package postgres_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

type securityEvents struct {
	port.NopMetrics
	mu     sync.Mutex
	events []string
}

func (m *securityEvents) SecurityEvent(e string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, e)
}

func codeOf(t *testing.T, err error) errcode.Code {
	t.Helper()
	e, ok := errcode.As(err)
	require.True(t, ok, "%v is not a coded error", err)
	return e.Code
}

func TestTenantTransactionSetsTheTenantAndCommits(t *testing.T) {
	tr := postgres.NewTransactor(appPool(t), port.NopMetrics{})
	tenant, id := newID(), newID()

	err := tr.RunInTenantTx(context.Background(), tenant, func(ctx context.Context) error {
		tx, ok := postgres.TxFrom(ctx)
		require.True(t, ok)
		_, err := tx.Exec(ctx, `INSERT INTO client (id, tenant_id, name, kind) VALUES ($1, $2, 'Acme', 'owner')`, id, tenant)
		return err
	})
	require.NoError(t, err)

	assert.Equal(t, 1, count(t, begin(t, "cr_app", tenant), `SELECT count(*) FROM client WHERE id = $1`, id))
	assert.Zero(t, count(t, begin(t, "cr_app", newID()), `SELECT count(*) FROM client WHERE id = $1`, id))
}

func TestAFailedTransactionRollsBack(t *testing.T) {
	tr := postgres.NewTransactor(appPool(t), port.NopMetrics{})
	tenant, id := newID(), newID()
	boom := assert.AnError

	err := tr.RunInTenantTx(context.Background(), tenant, func(ctx context.Context) error {
		tx, _ := postgres.TxFrom(ctx)
		_, _ = tx.Exec(ctx, `INSERT INTO client (id, tenant_id, name, kind) VALUES ($1, $2, 'Acme', 'owner')`, id, tenant)
		return boom
	})

	require.ErrorIs(t, err, boom)
	assert.Zero(t, count(t, begin(t, "cr_app", tenant), `SELECT count(*) FROM client WHERE id = $1`, id))
}

func TestARowOfAnotherTenantAnswersInternalErrorAndCountsASecurityEvent(t *testing.T) {
	metrics := &securityEvents{}
	tr := postgres.NewTransactor(appPool(t), metrics)
	tenant, other := newID(), newID()

	err := tr.RunInTenantTx(context.Background(), tenant, func(ctx context.Context) error {
		tx, _ := postgres.TxFrom(ctx)
		_, err := tx.Exec(ctx, `INSERT INTO trade (id, tenant_id, name) VALUES ($1, $2, 'Foreign')`, newID(), other)
		return err
	})

	assert.Equal(t, errcode.InternalError, codeOf(t, err))
	assert.Equal(t, []string{"tenancy_violation"}, metrics.events)
}

func TestAWriteOfAClosedTenantAnswersTenantClosed(t *testing.T) {
	tr := postgres.NewTransactor(appPool(t), port.NopMetrics{})
	tenant := newID()
	commitAs(t, "cr_app", tenant, func(tx pgx.Tx) { exec(t, tx, `INSERT INTO tenant_closure (tenant_id) VALUES ($1)`, tenant) })

	err := tr.RunInTenantTx(context.Background(), tenant, func(ctx context.Context) error {
		tx, _ := postgres.TxFrom(ctx)
		_, err := tx.Exec(ctx, `INSERT INTO trade (id, tenant_id, name) VALUES ($1, $2, 'Late')`, newID(), tenant)
		return err
	})

	assert.Equal(t, errcode.TenantClosed, codeOf(t, err))
}

func TestAWriteBehindTheClosureLockAnswersServiceUnavailable(t *testing.T) {
	tr := postgres.NewTransactor(appPool(t), port.NopMetrics{})
	tenant := newID()
	closing := begin(t, "cr_app", tenant)
	exec(t, closing, `SELECT pg_advisory_xact_lock(tenant_lock_key($1))`, tenant)

	err := tr.RunInTenantTx(context.Background(), tenant, func(ctx context.Context) error {
		tx, _ := postgres.TxFrom(ctx)
		_, err := tx.Exec(ctx, `INSERT INTO trade (id, tenant_id, name) VALUES ($1, $2, 'Waits')`, newID(), tenant)
		return err
	})

	assert.Equal(t, errcode.ServiceUnavailable, codeOf(t, err), "the pool's lock timeout ends the wait")
}

func TestADeadlockReRunsTheWholeTransaction(t *testing.T) {
	tr := postgres.NewTransactor(longLockPool(t), port.NopMetrics{})
	tenant, first, second := newID(), newID(), newID()
	commitAs(t, "cr_app", tenant, func(tx pgx.Tx) {
		for _, id := range []uuid.UUID{first, second} {
			exec(t, tx, `INSERT INTO client (id, tenant_id, name, kind) VALUES ($1, $2, $3, 'owner')`, id, tenant, id.String())
		}
	})
	ctx, cancel := context.WithTimeout(postgres.WithTenant(context.Background(), tenant), time.Minute)
	defer cancel()
	var runs atomic.Int32
	held := []chan struct{}{make(chan struct{}), make(chan struct{})}
	done := []chan struct{}{make(chan struct{}), make(chan struct{})}
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i, order := range [][]uuid.UUID{{first, second}, {second, first}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer close(done[i])
			attempt := 0
			errs[i] = tr.RunInTx(ctx, func(ctx context.Context) error {
				attempt++
				runs.Add(1)
				if attempt > 1 {
					// Started at once, the second run could take its row before the other wakes and deadlock again.
					select {
					case <-done[1-i]:
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				tx, _ := postgres.TxFrom(ctx)
				if _, err := tx.Exec(ctx, `SELECT 1 FROM client WHERE id = $1 FOR UPDATE`, order[0]); err != nil {
					return err
				}
				if attempt == 1 {
					close(held[i])
					select {
					case <-held[1-i]:
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				_, err := tx.Exec(ctx, `SELECT 1 FROM client WHERE id = $1 FOR UPDATE`, order[1])
				return err
			})
		}()
	}
	wg.Wait()

	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	assert.EqualValues(t, 3, runs.Load(), "the database ends one of the two, and it runs again from the start")
}

func TestADeadlockThatPersistsAnswersServiceUnavailableAfterFiveRuns(t *testing.T) {
	tr := postgres.NewTransactor(appPool(t), port.NopMetrics{})
	runs := 0

	err := tr.RunInTx(postgres.WithTenant(context.Background(), newID()), func(ctx context.Context) error {
		runs++
		tx, _ := postgres.TxFrom(ctx)
		_, err := tx.Exec(ctx, `DO $$ BEGIN RAISE EXCEPTION 'deadlock' USING ERRCODE = '40P01'; END $$`)
		return err
	})

	assert.Equal(t, errcode.ServiceUnavailable, codeOf(t, err))
	assert.Equal(t, 5, runs)
}

func TestDeletionRunsUnderTheDeletionRoleOnly(t *testing.T) {
	tr := postgres.NewTransactor(appPool(t), port.NopMetrics{})
	w := seed(t, newID())

	var role string
	err := tr.RunAsDeletion(context.Background(), w.tenant, func(ctx context.Context) error {
		tx, _ := postgres.TxFrom(ctx)
		if err := tx.QueryRow(ctx, `SELECT current_user`).Scan(&role); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM vendor_trade`)
		return err
	})
	require.NoError(t, err)
	assert.Equal(t, postgres.RoleDeletion, role)
	assert.Zero(t, count(t, begin(t, "cr_app", w.tenant), `SELECT count(*) FROM vendor_trade`))

	err = tr.RunInTenantTx(context.Background(), w.tenant, func(ctx context.Context) error {
		tx, _ := postgres.TxFrom(ctx)
		require.NoError(t, tx.QueryRow(ctx, `SELECT current_user`).Scan(&role))
		_, err := tx.Exec(ctx, `DELETE FROM client`)
		return err
	})
	assert.Equal(t, postgres.RoleApp, role, "an ordinary transaction stays cr_app")
	assert.Error(t, err, "and holds no delete privilege on a client")
}

// poison aborts the transaction of ctx, so every later statement in it fails with a database error.
func poison(t *testing.T, ctx context.Context) {
	t.Helper()
	tx, ok := postgres.TxFrom(ctx)
	require.True(t, ok)
	_, err := tx.Exec(ctx, `SELECT 1/0`)
	require.Error(t, err)
}

func TestATransactionWithoutATenantCommits(t *testing.T) {
	tr := postgres.NewTransactor(appPool(t), port.NopMetrics{})
	ran := false

	err := tr.RunInTx(context.Background(), func(ctx context.Context) error {
		_, ok := postgres.TxFrom(ctx)
		ran = ok
		return nil
	})

	require.NoError(t, err)
	assert.True(t, ran)
}

func TestAReadThatTimesOutOutsideATransactionAnswersServiceUnavailable(t *testing.T) {
	err := postgres.Exec(context.Background(), appPool(t), func(db postgres.DBTX) error {
		_, err := db.Exec(context.Background(), `DO $$ BEGIN RAISE EXCEPTION 'timeout' USING ERRCODE = '57014'; END $$`)
		return err
	})

	assert.Equal(t, errcode.ServiceUnavailable, codeOf(t, err), "LLD §7.3")
}

func TestASnapshotReadsOneRepeatableStateOfTheTenantAndRefusesWrites(t *testing.T) {
	tr := postgres.NewTransactor(appPool(t), port.NopMetrics{})
	tenant := newID()
	commitAs(t, "cr_app", tenant, func(tx pgx.Tx) {
		exec(t, tx, `INSERT INTO trade (id, tenant_id, name) VALUES ($1, $2, 'First')`, newID(), tenant)
	})
	var level, readOnly, scoped string
	var before, after int
	var write error

	err := tr.RunInSnapshot(context.Background(), tenant, func(ctx context.Context) error {
		tx, ok := postgres.TxFrom(ctx)
		require.True(t, ok)
		require.NoError(t, tx.QueryRow(ctx, `SELECT current_setting('transaction_isolation'), current_setting('transaction_read_only'), current_setting('app.tenant_id')`).Scan(&level, &readOnly, &scoped))
		require.NoError(t, tx.QueryRow(ctx, `SELECT count(*) FROM trade`).Scan(&before))
		commitAs(t, "cr_app", tenant, func(other pgx.Tx) {
			exec(t, other, `INSERT INTO trade (id, tenant_id, name) VALUES ($1, $2, 'Second')`, newID(), tenant)
		})
		require.NoError(t, tx.QueryRow(ctx, `SELECT count(*) FROM trade`).Scan(&after))
		_, write = tx.Exec(ctx, `INSERT INTO trade (id, tenant_id, name) VALUES ($1, $2, 'Third')`, newID(), tenant)
		return write
	})

	assert.Equal(t, "25006", sqlState(err), "a snapshot writes nothing")
	assert.Equal(t, "repeatable read", level)
	assert.Equal(t, "on", readOnly)
	assert.Equal(t, tenant.String(), scoped)
	assert.Equal(t, 1, before)
	assert.Equal(t, 1, after, "a change committed during the read stays out of it")
	assert.Equal(t, 2, count(t, begin(t, "cr_app", tenant), `SELECT count(*) FROM trade`), "the write that committed outside it is there")
}

func TestASnapshotThatFailsAnswersItsErrorAndATimeoutAnswersServiceUnavailable(t *testing.T) {
	tr := postgres.NewTransactor(appPool(t), port.NopMetrics{})

	err := tr.RunInSnapshot(context.Background(), newID(), func(context.Context) error { return assert.AnError })
	require.ErrorIs(t, err, assert.AnError)

	err = tr.RunInSnapshot(context.Background(), newID(), func(ctx context.Context) error {
		tx, _ := postgres.TxFrom(ctx)
		_, err := tx.Exec(ctx, `DO $$ BEGIN RAISE EXCEPTION 'timeout' USING ERRCODE = '57014'; END $$`)
		return err
	})
	assert.Equal(t, errcode.ServiceUnavailable, codeOf(t, err))
}

func TestExecUsesTheTransactionOfTheContextOrAPooledConnection(t *testing.T) {
	pool := appPool(t)
	tr := postgres.NewTransactor(pool, port.NopMetrics{})
	tenant := newID()
	read := func(db postgres.DBTX) error {
		var one int
		return db.QueryRow(context.Background(), `SELECT 1`).Scan(&one)
	}

	require.NoError(t, postgres.Exec(context.Background(), pool, read))
	require.NoError(t, tr.RunInTenantTx(context.Background(), tenant, func(ctx context.Context) error { return postgres.Exec(ctx, pool, read) }))
}
