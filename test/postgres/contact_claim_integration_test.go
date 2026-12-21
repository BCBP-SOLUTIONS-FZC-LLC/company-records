//go:build integration

package postgres_test

import (
	"bytes"
	"context"
	"slices"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	pgcontact "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/contact"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

// rehashJobPool opens the pool of the CronJobs, which runs as cr_job.
func rehashJobPool(t *testing.T) *pgcommon.Pool {
	t.Helper()
	pool, err := openPool(t, postgres.RoleJob, postgres.PoolSpec{Name: "job", Role: postgres.RoleJob, TenantScoped: true}, testDatabase)
	require.NoError(t, err)
	return pool
}

// rehashRecord inserts a client or a vendor of the tenant with the given record version and sealed object, and one
// contact_lookup row for each hash, as cr_app.
func rehashRecord(t *testing.T, tenant uuid.UUID, kind string, version int64, protected string, hashes ...string) uuid.UUID {
	t.Helper()
	id := newID()
	commitAs(t, "cr_app", tenant, func(tx pgx.Tx) {
		var prot any
		if protected != "" {
			prot = protected
		}
		if kind == port.KindClient {
			exec(t, tx, `INSERT INTO client (id, tenant_id, name, kind, protected, record_version) VALUES ($1, $2, $3, 'owner', $4, $5)`,
				id, tenant, "client-"+id.String(), prot, version)
		} else {
			exec(t, tx, `INSERT INTO vendor (id, tenant_id, name, protected, record_version) VALUES ($1, $2, $3, $4, $5)`,
				id, tenant, "vendor-"+id.String(), prot, version)
		}
		for _, h := range hashes {
			if kind == port.KindClient {
				exec(t, tx, `INSERT INTO contact_lookup (tenant_id, email_hmac, record_kind, client_id) VALUES ($1, $2, 'client', $3)`, tenant, h, id)
			} else {
				exec(t, tx, `INSERT INTO contact_lookup (tenant_id, email_hmac, record_kind, vendor_id) VALUES ($1, $2, 'vendor', $3)`, tenant, h, id)
			}
		}
	})
	return id
}

// rehashTenants makes n tenant ids in ascending order.
func rehashTenants(n int) []uuid.UUID {
	ids := make([]uuid.UUID, n)
	for i := range ids {
		ids[i] = newID()
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	return ids
}

// rehashCloses records the closure of the tenant, after which its writes are refused.
func rehashCloses(t *testing.T, tenant uuid.UUID) {
	t.Helper()
	commitAs(t, "cr_app", tenant, func(tx pgx.Tx) {
		exec(t, tx, `INSERT INTO tenant_closure (tenant_id) VALUES ($1)`, tenant)
	})
}

// ownClaims keeps the claimed tenants the test made, for the database is shared with other tests.
func ownClaims(claimed []port.TenantHashVersions, own []uuid.UUID) []port.TenantHashVersions {
	var out []port.TenantHashVersions
	for _, c := range claimed {
		if slices.Contains(own, c.TenantID) {
			out = append(out, c)
		}
	}
	return out
}

func TestClaimKeyVersionsListsEachOpenTenantWithTheVersionsOfItsHashesInIdOrder(t *testing.T) {
	pool := rehashJobPool(t)
	ids := rehashTenants(4)
	rehashRecord(t, ids[0], port.KindClient, 1, "", "v1:a", "v2:b")
	rehashRecord(t, ids[0], port.KindVendor, 1, "", "v2:c")
	rehashRecord(t, ids[1], port.KindClient, 1, "", "v2:d", "v10:e")
	rehashRecord(t, ids[2], port.KindClient, 1, "", "v3:f")
	rehashClosedTenant := ids[3]
	rehashRecord(t, rehashClosedTenant, port.KindClient, 1, "", "v1:g")
	rehashCloses(t, rehashClosedTenant)

	got, err := pgcontact.NewClaimer(pool).ClaimKeyVersions(context.Background(), nil, 100000)

	require.NoError(t, err)
	assert.Equal(t, []port.TenantHashVersions{
		{TenantID: ids[0], KeyVersions: []int{1, 2}},
		{TenantID: ids[1], KeyVersions: []int{2, 10}},
		{TenantID: ids[2], KeyVersions: []int{3}},
	}, ownClaims(got, ids), "versions are in numeric order, and a closed tenant is left out")
}

func TestClaimKeyVersionsStartsAfterTheGivenTenantAndStopsAtTheLimit(t *testing.T) {
	pool := rehashJobPool(t)
	ids := rehashTenants(3)
	for _, id := range ids {
		rehashRecord(t, id, port.KindClient, 1, "", "v1:a")
	}
	claimer := pgcontact.NewClaimer(pool)

	got, err := claimer.ClaimKeyVersions(context.Background(), &ids[0], 100000)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{ids[1], ids[2]}, tenantIDs(ownClaims(got, ids)))

	one, err := claimer.ClaimKeyVersions(context.Background(), nil, 1)
	require.NoError(t, err)
	assert.Len(t, one, 1, "one tenant is a page of one")
}

func tenantIDs(claims []port.TenantHashVersions) []uuid.UUID {
	out := make([]uuid.UUID, len(claims))
	for i, c := range claims {
		out[i] = c.TenantID
	}
	return out
}

func TestAClaimThatCannotReachTheDatabaseFails(t *testing.T) {
	pool := rehashJobPool(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := pgcontact.NewClaimer(pool).ClaimKeyVersions(ctx, nil, 10)

	assert.Error(t, err)
}
