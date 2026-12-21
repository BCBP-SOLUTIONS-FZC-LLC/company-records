//go:build e2e

package e2e_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func adminConn(t *testing.T) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), e2eSuite.adminDSN)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

func seedClient(t *testing.T, conn *pgx.Conn, tenant uuid.UUID) {
	t.Helper()
	_, err := conn.Exec(t.Context(), `INSERT INTO client (id, tenant_id, name, kind) VALUES ($1, $2, 'Acme', 'owner')`, uuid.New(), tenant)
	require.NoError(t, err)
}

func rowsOf(t *testing.T, conn *pgx.Conn, table string, tenant uuid.UUID) int {
	t.Helper()
	var n int
	require.NoError(t, conn.QueryRow(t.Context(), `SELECT count(*) FROM `+table+` WHERE tenant_id = $1`, tenant).Scan(&n))
	return n
}

func TestRestoreRepairDeletesAgainTheTenantsThatLeftAfterTheRestorePoint(t *testing.T) {
	conn := adminConn(t)
	listed, held, staying := uuid.New(), uuid.New(), uuid.New()
	for _, tenant := range []uuid.UUID{listed, held, staying} {
		seedClient(t, conn, tenant)
	}
	e2eSuite.peers.listDeparted(listed.String())
	e2eSuite.peers.holdEntries(held.String(), map[string]any{
		"id": uuid.NewString(), "occurred_at": time.Now().UTC().Format(time.RFC3339Nano),
		"entry_type": "company_records.tenant.records_deleted", "metadata": map[string]any{},
	})
	env := baseEnv()
	env["RESTORE_POINT"] = "2020-01-01T00:00:00Z"

	code, out := runBinary(t.Context(), "jobs", env, []string{"restore-repair"})

	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "job finished")
	for _, tenant := range []uuid.UUID{listed, held} {
		assert.Zero(t, rowsOf(t, conn, "client", tenant), "the departed tenant's rows are deleted again")
		assert.Equal(t, 1, rowsOf(t, conn, "tenant_closure", tenant), "and its closure is recorded")
	}
	assert.Equal(t, 1, rowsOf(t, conn, "client", staying), "a tenant that did not leave is left alone")
	assert.Zero(t, rowsOf(t, conn, "tenant_closure", staying))
}

func TestRestoreRepairRefusesToRunWithoutARestorePoint(t *testing.T) {
	code, out := runBinary(t.Context(), "jobs", baseEnv(), []string{"restore-repair"})

	assert.Equal(t, 1, code, out)
	assert.Contains(t, out, "RESTORE_POINT")
}
