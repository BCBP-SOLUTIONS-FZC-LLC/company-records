//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/config"
)

func newID() uuid.UUID { return uuid.Must(uuid.NewV7()) }

// connect opens a connection as role. The connection closes with the test.
func connect(t *testing.T, role string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), roleDSN(role))
	require.NoError(t, err, role)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

// begin opens a transaction as role with app.tenant_id set to tenant, the way the pool's GUC provider does. The
// transaction rolls back with the test unless the test commits it first.
func begin(t *testing.T, role string, tenant uuid.UUID) pgx.Tx {
	t.Helper()
	tx, err := connect(t, role).Begin(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	if tenant != uuid.Nil {
		_, err = tx.Exec(context.Background(), `SELECT set_config('app.tenant_id', $1, true)`, tenant.String())
		require.NoError(t, err)
	}
	return tx
}

// beginDeletion is begin as cr_app, then the deletion role, as the deletion route runs.
func beginDeletion(t *testing.T, tenant uuid.UUID) pgx.Tx {
	t.Helper()
	tx := begin(t, "cr_app", tenant)
	_, err := tx.Exec(context.Background(), `SET LOCAL ROLE cr_tenant_delete`)
	require.NoError(t, err)
	return tx
}

// commitAs runs fn in a committed transaction of role for tenant.
func commitAs(t *testing.T, role string, tenant uuid.UUID, fn func(tx pgx.Tx)) {
	t.Helper()
	tx := begin(t, role, tenant)
	fn(tx)
	require.NoError(t, tx.Commit(context.Background()))
}

func exec(t *testing.T, tx pgx.Tx, sql string, args ...any) {
	t.Helper()
	_, err := tx.Exec(context.Background(), sql, args...)
	require.NoError(t, err, sql)
}

// tryExec runs a statement and returns its error. Inside a transaction a failed statement aborts it, so a test that
// expects a failure runs it last or in a transaction of its own.
func tryExec(tx pgx.Tx, sql string, args ...any) error {
	_, err := tx.Exec(context.Background(), sql, args...)
	return err
}

func sqlState(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}

func count(t *testing.T, tx pgx.Tx, sql string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, tx.QueryRow(context.Background(), sql, args...).Scan(&n), sql)
	return n
}

// poll waits, up to a bound far beyond any healthy run, for a condition of the database to hold. The bound is a
// backstop against a hang; a passing test never reaches it.
func poll(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		<-time.After(10 * time.Millisecond)
	}
	t.Fatalf("gave up waiting for %s", what)
}

// waitForBlockedBackend returns once a backend running a statement that contains marker waits on another's lock, which
// proves the interleaving a race test drives has happened.
func waitForBlockedBackend(t *testing.T, marker string) {
	t.Helper()
	poll(t, "a blocked backend running "+marker, func() bool {
		var n int
		require.NoError(t, admin(t).QueryRow(context.Background(), `
			SELECT count(*) FROM pg_stat_activity
			WHERE datname = 'company_records' AND cardinality(pg_blocking_pids(pid)) > 0 AND query LIKE '%' || $1 || '%'`, marker).Scan(&n))
		return n > 0
	})
}

// newDatabase creates an empty database of its own and returns an administrator DSN for it.
func newDatabase(t *testing.T) string {
	t.Helper()
	name := "rt_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err := admin(t).Exec(context.Background(), `CREATE DATABASE `+name)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = admin(t).Exec(context.Background(), `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
	})
	return strings.Replace(suite.adminDSN, "/company_records?", "/"+name+"?", 1)
}

// openPool opens a pool of the service as role, through the adapter's own Open and its role check.
func openPool(t *testing.T, role string, spec postgres.PoolSpec, db config.Database) (*pgcommon.Pool, error) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "dsn")
	require.NoError(t, os.WriteFile(file, []byte(roleDSN(role)), 0o600))
	spec.URLFile = config.SecretFile(file)
	if spec.MaxConns == 0 {
		spec.MaxConns = 5
	}
	pool, err := postgres.Open(context.Background(), spec, db, nopLog{})
	if err == nil {
		t.Cleanup(pool.Close)
	}
	return pool, err
}

var testDatabase = config.Database{StatementTimeout: 10 * time.Second, LockTimeout: 500 * time.Millisecond}

func appPool(t *testing.T) *pgcommon.Pool {
	t.Helper()
	pool, err := openPool(t, postgres.RoleApp, postgres.PoolSpec{Name: "app", Role: postgres.RoleApp, TenantScoped: true}, testDatabase)
	require.NoError(t, err)
	return pool
}

type fixedClock struct{ at time.Time }

func (c fixedClock) Now() time.Time { return c.at }

// world is one tenant's rows, one per table.
type world struct {
	tenant, client, vendor, trade, item, version, other uuid.UUID
	key                                                 string
}

func newWorld(tenant uuid.UUID) world {
	return world{tenant: tenant, client: newID(), vendor: newID(), trade: newID(), item: newID(), version: newID(), other: newID(),
		key: "key-" + newID().String()}
}

// inserts holds the statement that creates each table's row of the world, in an order foreign keys allow.
func (w world) inserts() []struct {
	table, sql string
	args       []any
} {
	return []struct {
		table, sql string
		args       []any
	}{
		{"client", `INSERT INTO client (id, tenant_id, name, kind) VALUES ($1, $2, 'Acme', 'owner')`, []any{w.client, w.tenant}},
		{"vendor", `INSERT INTO vendor (id, tenant_id, name) VALUES ($1, $2, 'Bolt')`, []any{w.vendor, w.tenant}},
		{"trade", `INSERT INTO trade (id, tenant_id, name) VALUES ($1, $2, 'Civil')`, []any{w.trade, w.tenant}},
		{"vendor_trade", `INSERT INTO vendor_trade (tenant_id, vendor_id, trade_id) VALUES ($1, $2, $3)`, []any{w.tenant, w.vendor, w.trade}},
		{"contact_lookup", `INSERT INTO contact_lookup (tenant_id, email_hmac, record_kind, client_id) VALUES ($1, 'v1:abc', 'client', $2)`, []any{w.tenant, w.client}},
		{"library_item", `INSERT INTO library_item (id, tenant_id, kind, owning_department_id, client_id) VALUES ($1, $2, 'standing_qualification', $3, $4)`,
			[]any{w.item, w.tenant, w.other, w.client}},
		{"library_item_version", `INSERT INTO library_item_version (id, tenant_id, item_id, version_no, title, valid_until, recorded_by_subject_id)
			VALUES ($1, $2, $3, 1, 'Qualification', current_date + 30, $4)`, []any{w.version, w.tenant, w.item, w.other}},
		{"idempotency_key", `INSERT INTO idempotency_key (tenant_id, idempotency_key, fingerprint, response_status, expires_at)
			VALUES ($1, $2, 'f', 201, now() + interval '1 day')`, []any{w.tenant, w.key}},
		{"pending_audit_entries", `INSERT INTO pending_audit_entries (tenant_id, idempotency_key, entry) VALUES ($1, $2, '{}')`, []any{w.tenant, w.key}},
	}
}

// seed commits the world's rows as cr_app.
func seed(t *testing.T, tenant uuid.UUID) world {
	t.Helper()
	w := newWorld(tenant)
	commitAs(t, "cr_app", tenant, func(tx pgx.Tx) {
		for _, in := range w.inserts() {
			exec(t, tx, in.sql, in.args...)
		}
	})
	return w
}
