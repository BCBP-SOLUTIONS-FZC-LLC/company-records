//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/db/migrations"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
)

func TestMigrateNamesTheServiceStepThatFailed(t *testing.T) {
	broken := fstest.MapFS{"000001_broken.up.sql": {Data: []byte(`SELECT * FROM no_such_table;`)}, "000001_broken.down.sql": {Data: []byte(`SELECT 1;`)}}

	err := postgres.Migrate(context.Background(), newDatabase(t), broken, nopLog{})

	require.ErrorContains(t, err, "service migrations")
}

func TestMigrateTwiceChangesNothing(t *testing.T) {
	dsn := newDatabase(t)

	require.NoError(t, postgres.Migrate(context.Background(), dsn, migrations.FS, nopLog{}))
	require.NoError(t, postgres.Migrate(context.Background(), dsn, migrations.FS, nopLog{}))
}
