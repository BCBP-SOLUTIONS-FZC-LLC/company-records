//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/db/migrations"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
)

func TestSchemaVersionReadsTheAppliedMigration(t *testing.T) {
	version, dirty, err := postgres.SchemaVersion(context.Background(), suite.adminDSN, migrations.FS)

	require.NoError(t, err)
	assert.False(t, dirty)
	assert.Equal(t, migrations.Latest(), version)
}

func TestSchemaGateAdmitsTheAppliedVersionAndRefusesOthers(t *testing.T) {
	pool := appPool(t)

	supported := migrations.Supported()
	require.NoError(t, postgres.NewSchemaGate(pool, postgres.SchemaRange{Min: supported.Min, Max: supported.Max}, nopLog{}).Ping(context.Background()))

	err := postgres.NewSchemaGate(pool, postgres.SchemaRange{Min: supported.Max + 1, Max: supported.Max + 2}, nopLog{}).Ping(context.Background())
	assert.ErrorIs(t, err, postgres.ErrSchemaOutsideRange)
}

func TestMigrateTwiceChangesNothing(t *testing.T) {
	dsn := newDatabase(t)

	require.NoError(t, postgres.Migrate(context.Background(), dsn, migrations.FS, nopLog{}))
	require.NoError(t, postgres.Migrate(context.Background(), dsn, migrations.FS, nopLog{}))
}
