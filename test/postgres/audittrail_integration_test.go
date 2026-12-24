//go:build integration

package postgres_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-audit/pkg/audit"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-audit/pkg/auditoutbox"
	auditconfig "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-audit/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/audittrail"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

func auditConfig(t *testing.T) auditconfig.Config {
	t.Helper()
	env := map[string]string{auditconfig.EnvSourceService: "company-records"}
	cfg, err := auditconfig.FromLookup("", func(k string) (string, bool) { v, ok := env[k]; return v, ok })
	require.NoError(t, err)
	return cfg
}

func TestAnAuditEntryCommitsWithTheChangeAndRepeatsWriteOnce(t *testing.T) {
	cfg := auditConfig(t)
	enq, err := audittrail.NewEnqueuer(cfg, nopLog{})
	require.NoError(t, err)
	trail := audittrail.New(enq, 0)
	tr := postgres.NewTransactor(appPool(t), port.NopMetrics{})
	tenant, actor, record := newID(), newID(), newID()
	at := time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)
	entry := port.AuditEntry{
		TenantID: tenant, Action: "client.created", ActorID: actor, TargetKind: "client", TargetID: record.String(),
		KeyParts: []string{record.String(), "1", "1"}, OccurredAt: at, Metadata: map[string]any{"fields": []string{"name"}},
	}

	for range 2 {
		require.NoError(t, tr.RunInTenantTx(context.Background(), tenant, func(ctx context.Context) error { return trail.Record(ctx, entry) }))
	}

	var n int
	var entryType, status string
	require.NoError(t, admin(t).QueryRow(context.Background(),
		`SELECT count(*), min(entry->>'entry_type'), min(status) FROM pending_audit_entries WHERE tenant_id = $1`, tenant).Scan(&n, &entryType, &status))
	assert.Equal(t, 1, n, "the same change twice is one entry")
	assert.Equal(t, "company_records.client.created", entryType)
	assert.Equal(t, "pending", status)

	assert.Equal(t, 1, count(t, begin(t, "cr_app", tenant), `SELECT count(*) FROM pending_audit_entries`))
	assert.Zero(t, count(t, begin(t, "cr_app", newID()), `SELECT count(*) FROM pending_audit_entries`), "another tenant reads none")
}

func TestAnAuditEntryReportsAnUnreadableMetadataAndADatabaseFailure(t *testing.T) {
	enq, err := audittrail.NewEnqueuer(auditConfig(t), nopLog{})
	require.NoError(t, err)
	trail := audittrail.New(enq, 0)
	tr := postgres.NewTransactor(appPool(t), port.NopMetrics{})
	tenant := newID()
	entry := port.AuditEntry{TenantID: tenant, Action: "trade.created", ActorID: newID(), OccurredAt: time.Now(), KeyParts: []string{"t", "1", "1"}}

	err = tr.RunInTenantTx(context.Background(), tenant, func(ctx context.Context) error {
		bad := entry
		bad.Metadata = map[string]any{"channel": make(chan int)}
		assert.ErrorContains(t, trail.Record(ctx, bad), "audit metadata")

		poison(t, ctx)
		assert.ErrorContains(t, trail.Record(ctx, entry), "enqueue audit entry")
		return assert.AnError
	})

	require.ErrorIs(t, err, assert.AnError)
}

func TestAnAuditEntryOverTheMetadataLimitFailsTheChangeAndWritesNothing(t *testing.T) {
	enq, err := audittrail.NewEnqueuer(auditConfig(t), nopLog{})
	require.NoError(t, err)
	tr := postgres.NewTransactor(appPool(t), port.NopMetrics{})
	tenant := newID()

	err = tr.RunInTenantTx(context.Background(), tenant, func(ctx context.Context) error {
		return audittrail.New(enq, 0).Record(ctx, port.AuditEntry{
			TenantID: tenant, Action: "privacy.contact_erasure", ActorID: newID(), OccurredAt: time.Now(),
			KeyParts: []string{"request", "1"}, Metadata: map[string]any{"records": strings.Repeat("r", 8192)},
		})
	})

	require.ErrorIs(t, err, audit.ErrInvalidEntry)
	var n int
	require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT count(*) FROM pending_audit_entries WHERE tenant_id = $1`, tenant).Scan(&n))
	assert.Zero(t, n)
}

func TestTheTrailChecksAnEntryAgainstTheMetadataLimitItIsGiven(t *testing.T) {
	enq, err := audittrail.NewEnqueuer(auditConfig(t), nopLog{})
	require.NoError(t, err)
	tr := postgres.NewTransactor(appPool(t), port.NopMetrics{})
	tenant := newID()
	record := func(limit int) error {
		return tr.RunInTenantTx(context.Background(), tenant, func(ctx context.Context) error {
			return audittrail.New(enq, limit).Record(ctx, port.AuditEntry{
				TenantID: tenant, Action: "privacy.contact_erasure", ActorID: newID(), OccurredAt: time.Now(),
				KeyParts: []string{"request", "1"}, Metadata: map[string]any{"records": strings.Repeat("r", 200)},
			})
		})
	}

	require.ErrorIs(t, record(100), audit.ErrInvalidEntry)
	require.NoError(t, record(0), "the same entry is within the library's default")
}

func TestAnAuditEntryOfARolledBackChangeIsNotWritten(t *testing.T) {
	enq, err := audittrail.NewEnqueuer(auditConfig(t), nopLog{})
	require.NoError(t, err)
	tr := postgres.NewTransactor(appPool(t), port.NopMetrics{})
	tenant := newID()

	err = tr.RunInTenantTx(context.Background(), tenant, func(ctx context.Context) error {
		if err := audittrail.New(enq, 0).Record(ctx, port.AuditEntry{TenantID: tenant, Action: "trade.created", ActorID: newID(), OccurredAt: time.Now(), KeyParts: []string{"t", "1", "1"}}); err != nil {
			return err
		}
		return assert.AnError
	})

	require.ErrorIs(t, err, assert.AnError)
	var n int
	require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT count(*) FROM pending_audit_entries WHERE tenant_id = $1`, tenant).Scan(&n))
	assert.Zero(t, n)
}

func TestTheEnqueueAccessCheckPassesForTheApplicationRoleAndFailsForOthers(t *testing.T) {
	require.NoError(t, audittrail.CheckEnqueueAccess(context.Background(), appPool(t)))

	relay, err := openPool(t, postgres.RoleRelay, postgres.PoolSpec{Name: "relay", Role: postgres.RoleRelay}, testDatabase)
	require.NoError(t, err)
	assert.ErrorIs(t, audittrail.CheckEnqueueAccess(context.Background(), relay), auditoutbox.ErrNoEnqueueAccess)
}

func TestDeliveryNeedsAPoolThatSeesEveryTenantsEntries(t *testing.T) {
	cfg := auditConfig(t)
	enq, err := audittrail.NewEnqueuer(cfg, nopLog{})
	require.NoError(t, err)

	_, err = audittrail.NewDelivery(cfg, appPool(t), enq, nopLog{})
	assert.ErrorIs(t, err, auditoutbox.ErrNoCrossTenantAccess, "cr_app sees only its tenant's entries")

	drainer, err := openPool(t, postgres.RoleDrainer, postgres.PoolSpec{Name: "audit", Role: postgres.RoleDrainer}, testDatabase)
	require.NoError(t, err)
	runner, err := audittrail.NewDelivery(cfg, drainer, enq, nopLog{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = runner.Stop(context.Background()) })
	assert.NotNil(t, runner)
}
