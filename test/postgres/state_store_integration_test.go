//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	pgstate "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/state"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

func TestTheRestoreEpochIsReadInTheTransactionOfTheContext(t *testing.T) {
	pool := appPool(t)
	store, tr := pgstate.NewStore(pool), postgres.NewTransactor(pool, port.NopMetrics{})
	var inTx int64
	require.NoError(t, tr.RunInTenantTx(context.Background(), newID(), func(ctx context.Context) (err error) {
		inTx, err = store.Current(ctx)
		return err
	}))

	var stored int64
	require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT restore_epoch FROM service_state WHERE id = 1`).Scan(&stored))
	assert.Equal(t, stored, inTx)
	outside, err := store.Current(context.Background())
	require.NoError(t, err)
	assert.Equal(t, stored, outside, "a read outside a transaction gives the same row")
}

func TestTheRestoreEpochReportsADatabaseFailure(t *testing.T) {
	store := pgstate.NewStore(appPool(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := store.Current(ctx)

	assert.Error(t, err)
}
