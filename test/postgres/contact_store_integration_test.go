//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	pgcontact "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/contact"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

func hashesOf(t *testing.T, tenant, record uuid.UUID) []string {
	t.Helper()
	rows, err := admin(t).Query(context.Background(),
		`SELECT email_hmac FROM contact_lookup WHERE tenant_id = $1 AND COALESCE(client_id, vendor_id) = $2 ORDER BY email_hmac`, tenant, record)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var h string
		require.NoError(t, rows.Scan(&h))
		out = append(out, h)
	}
	require.NoError(t, rows.Err())
	return out
}

func TestReplaceMakesTheGivenHashesTheWholeLookupOfOneRecord(t *testing.T) {
	f := newClientFixture(t)
	tr, store := postgres.NewTransactor(appPool(t), port.NopMetrics{}), pgcontact.NewStore()
	a := f.add(t, clientNamed("A"))
	b := f.add(t, clientNamed("B"))
	replace := func(c uuid.UUID, hashes ...string) {
		require.NoError(t, tr.RunInTenantTx(context.Background(), f.tenant, func(ctx context.Context) error {
			return store.Replace(ctx, f.tenant, port.KindClient, c, hashes)
		}))
	}

	replace(a.ID, "v1:x", "v1:y", "v1:x")
	replace(b.ID, "v1:x")
	assert.Equal(t, []string{"v1:x", "v1:y"}, hashesOf(t, f.tenant, a.ID), "a repeated hash is stored once")

	replace(a.ID, "v2:z")
	assert.Equal(t, []string{"v2:z"}, hashesOf(t, f.tenant, a.ID), "the old hashes go")
	assert.Equal(t, []string{"v1:x"}, hashesOf(t, f.tenant, b.ID), "another record's hashes stay")

	replace(a.ID)
	assert.Empty(t, hashesOf(t, f.tenant, a.ID))
}

func TestReplaceNeedsATransactionAndReportsADatabaseFailure(t *testing.T) {
	f := newClientFixture(t)
	store := pgcontact.NewStore()
	record := newID()

	assert.ErrorIs(t, store.Replace(context.Background(), f.tenant, port.KindClient, record, nil), postgres.ErrNoTx)

	err := f.in(t, f.tenant, func(ctx context.Context) error {
		assert.Error(t, store.Replace(ctx, f.tenant, port.KindClient, record, []string{"v1:x"}), "no such client: the foreign key refuses")
		return assert.AnError
	})
	require.ErrorIs(t, err, assert.AnError)

	err = f.in(t, f.tenant, func(ctx context.Context) error {
		poison(t, ctx)
		assert.Error(t, store.Replace(ctx, f.tenant, port.KindClient, record, nil), "the delete fails")
		return assert.AnError
	})
	require.ErrorIs(t, err, assert.AnError)
}
