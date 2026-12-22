//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/db/migrations"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
)

func TestMigrateNamesTheServiceStepThatFailed(t *testing.T) {
	broken := fstest.MapFS{"000001_broken.up.sql": {Data: []byte(`SELECT * FROM no_such_table;`)}, "000001_broken.down.sql": {Data: []byte(`SELECT 1;`)}}

	err := postgres.Migrate(context.Background(), newDatabase(t), broken, nopLog{})

	require.ErrorContains(t, err, "service migrations")
}

// migratorDatabase makes a database set up as the platform does it (LLD §6.1): the role that migrates is no superuser,
// cannot create roles, owns the schema and may hand objects to cr_system. It answers that role's DSN. The service's
// roles and the membership of cr_app in cr_tenant_delete are cluster-wide and already there.
func migratorDatabase(t *testing.T) string {
	t.Helper()
	role := "mig_" + strings.ReplaceAll(newID().String(), "-", "")
	run := func(conn *pgx.Conn, sql string) {
		_, err := conn.Exec(context.Background(), sql)
		require.NoError(t, err, sql)
	}
	run(admin(t), fmt.Sprintf(`CREATE ROLE %s NOSUPERUSER NOBYPASSRLS NOCREATEROLE LOGIN PASSWORD '%s'`, role, rolePassword))
	// Registered before the database, so the role is dropped after the database that holds its objects.
	t.Cleanup(func() { _, _ = admin(t).Exec(context.Background(), `DROP ROLE IF EXISTS `+role) })
	run(admin(t), `GRANT cr_system TO `+role+` WITH INHERIT FALSE, SET TRUE`)

	dsn := newDatabase(t)
	setup, err := pgx.Connect(context.Background(), dsn)
	require.NoError(t, err)
	defer func() { require.NoError(t, setup.Close(context.Background())) }()
	run(setup, `ALTER SCHEMA public OWNER TO `+role)

	u, err := url.Parse(dsn)
	require.NoError(t, err)
	u.User = url.UserPassword(role, rolePassword)
	return u.String()
}

func TestTheMigrationsApplyUnderARoleThatIsNoSuperuser(t *testing.T) {
	dsn := migratorDatabase(t)

	require.NoError(t, postgres.Migrate(context.Background(), dsn, migrations.FS, nopLog{}))

	conn, err := pgx.Connect(context.Background(), dsn)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close(context.Background())) }()
	ask := func(sql string) (got bool) {
		require.NoError(t, conn.QueryRow(context.Background(), sql).Scan(&got), sql)
		return got
	}
	for fn, caller := range map[string]string{
		"claim_expired_idempotency_keys(int)": "cr_job", "claim_hash_key_versions(uuid,int)": "cr_job", "claim_tenants(uuid,int)": "cr_app",
	} {
		assert.True(t, ask(`SELECT pg_get_userbyid(proowner) = 'cr_system' FROM pg_proc WHERE oid = '`+fn+`'::regprocedure`), fn)
		assert.True(t, ask(`SELECT has_function_privilege('`+caller+`', '`+fn+`', 'EXECUTE')`), "%s runs %s", caller, fn)
		assert.False(t, ask(`SELECT has_function_privilege('cr_relay', '`+fn+`', 'EXECUTE')`), "nobody else runs %s", fn)
	}
	assert.False(t, ask(`SELECT has_schema_privilege('cr_system', 'public', 'CREATE')`), "cr_system holds CREATE only for the handover")
}

func TestMigrateTwiceChangesNothing(t *testing.T) {
	dsn := newDatabase(t)

	require.NoError(t, postgres.Migrate(context.Background(), dsn, migrations.FS, nopLog{}))
	require.NoError(t, postgres.Migrate(context.Background(), dsn, migrations.FS, nopLog{}))
}
