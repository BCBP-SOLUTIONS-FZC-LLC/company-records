//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/db/migrations"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
)

func TestMigrateTwiceChangesNothing(t *testing.T) {
	dsn := newDatabase(t)

	require.NoError(t, postgres.Migrate(context.Background(), dsn, migrations.FS, nopLog{}))
	require.NoError(t, postgres.Migrate(context.Background(), dsn, migrations.FS, nopLog{}))
}
