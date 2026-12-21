//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	pgcontact "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/contact"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/rehash"
)

// rehashCrypto stands for the key service: the sealed object of a row is its own plain text, a hash is the key version
// and the address, and the tenant key stands at version 2.
type rehashCrypto struct{}

func (rehashCrypto) Encrypt(context.Context, uuid.UUID, string, uuid.UUID, []byte) (string, error) {
	return "", nil
}

func (rehashCrypto) Decrypt(_ context.Context, _ uuid.UUID, items []port.Protected) ([][]byte, error) {
	out := make([][]byte, len(items))
	for i, it := range items {
		out[i] = []byte(it.Ciphertext)
	}
	return out, nil
}

func (rehashCrypto) Hash(_ context.Context, _ uuid.UUID, version int, value string) (string, error) {
	return fmt.Sprintf("v%d:%s", version, value), nil
}

func (rehashCrypto) LatestKeyVersion(context.Context, uuid.UUID) (int, error) { return 2, nil }

// ownTenants answers only the tenants of one test, the way a claim of a database of its own would.
type ownTenants struct {
	claimer port.HashVersionClaimer
	own     []uuid.UUID
}

func (o ownTenants) ClaimKeyVersions(ctx context.Context, after *uuid.UUID, limit int) ([]port.TenantHashVersions, error) {
	all, err := o.claimer.ClaimKeyVersions(ctx, after, limit)
	return ownClaims(all, o.own), err
}

// lockHook runs a function before the first lock of a record, which is how a test drives an edit into the gap between
// the re-hash's read and its lock.
type lockHook struct {
	port.StaleRecordStore
	once sync.Once
	do   func()
}

func (h *lockHook) LockVersion(ctx context.Context, tenantID uuid.UUID, ref port.RecordRef) (int64, bool, error) {
	h.once.Do(h.do)
	return h.StaleRecordStore.LockVersion(ctx, tenantID, ref)
}

func newRehashService(t *testing.T, own []uuid.UUID, stale port.StaleRecordStore) *rehash.Service {
	t.Helper()
	pool := rehashJobPool(t)
	if stale == nil {
		stale = pgcontact.NewStaleStore()
	}
	return rehash.New(rehash.Deps{
		Claims:   ownTenants{claimer: pgcontact.NewClaimer(pool), own: own},
		Stale:    stale,
		Contacts: pgcontact.NewStore(),
		Crypto:   rehashCrypto{},
		Run:      postgres.NewTransactor(pool, port.NopMetrics{}),
		PageSize: 2,
	})
}

// hashesOf reads the hashes the record holds.
func rehashHashesOf(t *testing.T, tenant uuid.UUID, column string, id uuid.UUID) []string {
	t.Helper()
	rows, err := admin(t).Query(context.Background(), `SELECT email_hmac FROM contact_lookup WHERE tenant_id = $1 AND `+column+` = $2 ORDER BY email_hmac`, tenant, id)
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

func rehashVersionOf(t *testing.T, table string, id uuid.UUID) int64 {
	t.Helper()
	var v int64
	require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT record_version FROM `+table+` WHERE id = $1`, id).Scan(&v))
	return v
}

const rehashObject = `{"contacts":[{"name":"Ann","email":" Ann@Example.com "},{"name":"Bob","email":"bob@example.com"}]}`

func TestRehashMovesEachStaleRecordOfATenantToTheLatestKeyVersionUnderTheJobRole(t *testing.T) {
	tenants := rehashTenants(2)
	mine, other := tenants[0], tenants[1]
	var clients, vendors []uuid.UUID
	for range 3 {
		clients = append(clients, rehashRecord(t, mine, port.KindClient, 5, rehashObject, "v1:old-a", "v1:old-b"))
	}
	vendors = append(vendors, rehashRecord(t, mine, port.KindVendor, 8, rehashObject, "v1:old-c"))
	untouched := rehashRecord(t, mine, port.KindClient, 2, rehashObject, "v2:ann", "v2:bob")
	theirs := rehashRecord(t, other, port.KindClient, 2, rehashObject, "v1:theirs")

	res, err := newRehashService(t, []uuid.UUID{mine}, nil).Run(context.Background())

	require.NoError(t, err)
	require.NoError(t, res.Err())
	assert.Equal(t, 4, res.Rehashed)
	assert.Equal(t, 1, res.Current)
	want := []string{"v2:ann@example.com", "v2:bob@example.com"}
	for _, id := range clients {
		assert.Equal(t, want, rehashHashesOf(t, mine, "client_id", id))
		assert.Equal(t, int64(5), rehashVersionOf(t, "client", id), "the re-hash raises no record version")
	}
	assert.Equal(t, want, rehashHashesOf(t, mine, "vendor_id", vendors[0]))
	assert.Equal(t, int64(8), rehashVersionOf(t, "vendor", vendors[0]))
	assert.Equal(t, []string{"v2:ann", "v2:bob"}, rehashHashesOf(t, mine, "client_id", untouched))
	assert.Equal(t, []string{"v1:theirs"}, rehashHashesOf(t, other, "client_id", theirs), "another tenant's hashes stay")
}

func TestRehashReadsARecordAgainWhenAnEditChangedItsVersionBeforeTheLock(t *testing.T) {
	tenant := rehashTenants(1)[0]
	id := rehashRecord(t, tenant, port.KindClient, 3, rehashObject, "v1:old")
	var edited bool
	stale := &lockHook{StaleRecordStore: pgcontact.NewStaleStore(), do: func() {
		_, err := admin(t).Exec(context.Background(), `UPDATE client SET record_version = record_version + 1 WHERE id = $1`, id)
		require.NoError(t, err)
		edited = true
	}}

	res, err := newRehashService(t, []uuid.UUID{tenant}, stale).Run(context.Background())

	require.NoError(t, err)
	assert.True(t, edited, "the edit came between the read and the lock")
	assert.Equal(t, 1, res.Rehashed)
	assert.Equal(t, 1, res.Current)
	assert.Equal(t, []string{"v2:ann@example.com", "v2:bob@example.com"}, rehashHashesOf(t, tenant, "client_id", id))
	assert.Equal(t, int64(4), rehashVersionOf(t, "client", id))
}

func TestRehashSkipsATenantClosedAfterItWasClaimedAndKeepsItsHashes(t *testing.T) {
	tenant := rehashTenants(1)[0]
	id := rehashRecord(t, tenant, port.KindClient, 3, rehashObject, "v1:old")
	stale := &lockHook{StaleRecordStore: pgcontact.NewStaleStore(), do: func() { rehashCloses(t, tenant) }}

	res, err := newRehashService(t, []uuid.UUID{tenant}, stale).Run(context.Background())

	require.NoError(t, err)
	require.NoError(t, res.Err())
	assert.Equal(t, 1, res.Closed)
	assert.Zero(t, res.Rehashed)
	assert.True(t, slices.Equal([]string{"v1:old"}, rehashHashesOf(t, tenant, "client_id", id)), "the closed tenant's rows are left as they were")
}

func TestRehashAnswersAFailedClaim(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := newRehashService(t, nil, nil).Run(ctx)

	assert.Error(t, err)
}
