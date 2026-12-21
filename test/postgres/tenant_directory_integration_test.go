//go:build integration

package postgres_test

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	pgtenant "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/tenant"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

// onlyTenants keeps the listed tenants the test made, for the database is shared with other tests.
func onlyTenants(listed, own []uuid.UUID) []uuid.UUID {
	var out []uuid.UUID
	for _, id := range listed {
		if slices.Contains(own, id) {
			out = append(out, id)
		}
	}
	return out
}

func TestTenantsListsEveryTenantThatHoldsARowOrAClosureInIdOrder(t *testing.T) {
	pool := appPool(t)
	ids := rehashTenants(5)
	rehashRecord(t, ids[0], port.KindClient, 1, "")
	rehashRecord(t, ids[1], port.KindVendor, 1, "")
	commitAs(t, "cr_app", ids[2], func(tx pgx.Tx) {
		exec(t, tx, `INSERT INTO trade (id, tenant_id, name) VALUES ($1, $2, 'Civil')`, newID(), ids[2])
	})
	seed(t, ids[3])
	rehashCloses(t, ids[4])

	got, err := pgtenant.NewDirectory(pool).Tenants(context.Background(), nil, 100000)

	require.NoError(t, err)
	assert.Equal(t, ids, onlyTenants(got, ids), "a client, a vendor, a trade, a library item or a closure each put a tenant on the list")
}

func TestTenantsStartsAfterTheGivenTenantAndStopsAtTheLimit(t *testing.T) {
	pool := appPool(t)
	ids := rehashTenants(3)
	for _, id := range ids {
		rehashRecord(t, id, port.KindClient, 1, "")
	}
	dir := pgtenant.NewDirectory(pool)

	got, err := dir.Tenants(context.Background(), &ids[0], 100000)
	require.NoError(t, err)
	assert.Equal(t, ids[1:], onlyTenants(got, ids))

	one, err := dir.Tenants(context.Background(), nil, 1)
	require.NoError(t, err)
	assert.Len(t, one, 1)
}

func TestClosedTellsWhetherTheTenantHasAClosureRowInItsOwnTransaction(t *testing.T) {
	pool := appPool(t)
	open, closed := newID(), newID()
	rehashRecord(t, open, port.KindClient, 1, "")
	rehashCloses(t, closed)
	dir := pgtenant.NewDirectory(pool)
	tr := postgres.NewTransactor(pool, port.NopMetrics{})

	read := func(id uuid.UUID) (got bool) {
		require.NoError(t, tr.RunInTenantTx(context.Background(), id, func(ctx context.Context) (err error) {
			got, err = dir.Closed(ctx, id)
			return err
		}))
		return got
	}

	assert.False(t, read(open))
	assert.True(t, read(closed))
	assert.False(t, read(newID()), "a tenant with no rows is not closed")
}

func TestTheTenantListRefusesARoleThatMayNotClaim(t *testing.T) {
	assert.Equal(t, "42501", sqlState(execErr(connect(t, "cr_relay"), `SELECT * FROM claim_tenants(NULL, 1)`)))
	assert.Equal(t, "42501", sqlState(execErr(connect(t, "cr_job"), `SELECT * FROM claim_tenants(NULL, 1)`)))
}

func TestTheTenantListAndTheClosureReadFailWhenTheDatabaseCannotBeReached(t *testing.T) {
	pool := appPool(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dir := pgtenant.NewDirectory(pool)

	_, err := dir.Tenants(ctx, nil, 10)
	assert.Error(t, err)
	_, err = dir.Closed(ctx, newID())
	assert.Error(t, err)
}
