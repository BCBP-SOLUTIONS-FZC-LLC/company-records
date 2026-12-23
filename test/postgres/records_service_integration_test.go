//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/audittrail"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	pgclient "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/client"
	pglibrary "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/library"
	pgstate "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/state"
	pgtenant "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/tenant"
	pgvendor "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/vendors"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/library"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/vendor"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/records"
)

func newRecordsService(t *testing.T, pool *pgcommon.Pool) *records.Service {
	t.Helper()
	enq, err := audittrail.NewEnqueuer(auditConfig(t), nopLog{})
	require.NoError(t, err)
	return records.New(records.Deps{
		ClientPages: pgclient.NewStore(pool), VendorPages: pgvendor.NewStore(pool), LibraryPages: pglibrary.NewStore(pool),
		Snapshot: postgres.NewTransactor(pool, port.NopMetrics{}), Epoch: pgstate.NewStore(pool),
		Run: postgres.NewTransactor(pool, port.NopMetrics{}), Deletion: pgtenant.NewStore(30 * time.Second),
		Audit: audittrail.New(enq, 0), Clock: fixedClock{at: libraryServiceNow},
	})
}

func TestADeletionWhoseAuditEntryFailsRollsTheClosureBackAndDeletesNoRow(t *testing.T) {
	pool := appPool(t)
	enq, err := audittrail.NewEnqueuer(auditConfig(t), nopLog{})
	require.NoError(t, err)
	f := &faults{audit: errors.New("audit write failed")}
	svc := records.New(records.Deps{
		Run: postgres.NewTransactor(pool, port.NopMetrics{}), Deletion: pgtenant.NewStore(30 * time.Second),
		Audit: faultyAudit{audittrail.New(enq, 0), f}, Clock: fixedClock{at: libraryServiceNow},
	})
	mine := seed(t, newID())

	err = svc.Delete(t.Context(), mine.tenant)

	require.ErrorIs(t, err, f.audit)
	assert.Zero(t, adminCount(t, `SELECT count(*) FROM tenant_closure WHERE tenant_id = $1`, mine.tenant))
	for _, table := range []string{"client", "vendor", "library_item", "library_item_version", "contact_lookup"} {
		assert.Equal(t, 1, adminCount(t, `SELECT count(*) FROM `+table+` WHERE tenant_id = $1`, mine.tenant), table)
	}

	f.audit = nil
	require.NoError(t, svc.Delete(t.Context(), mine.tenant), "the repeat closes the tenant as new")
	assert.Equal(t, 1, adminCount(t, `SELECT count(*) FROM pending_audit_entries WHERE tenant_id = $1 AND entry::text LIKE '%tenant.records_deleted%'`, mine.tenant))
	assert.Zero(t, adminCount(t, `SELECT count(*) FROM client WHERE tenant_id = $1`, mine.tenant))
}

func TestADeletionCutOffInTheOutboxPurgeAnswersUnavailableAndTheRepeatFinishes(t *testing.T) {
	pool := longLockPool(t)
	enq, err := audittrail.NewEnqueuer(auditConfig(t), nopLog{})
	require.NoError(t, err)
	svc := records.New(records.Deps{
		Run: postgres.NewTransactor(pool, port.NopMetrics{}), Deletion: pgtenant.NewStore(30 * time.Second),
		Audit: audittrail.New(enq, 0), Clock: fixedClock{at: libraryServiceNow}, Budget: 3 * time.Second,
	})
	mine := seed(t, newID())
	unpublished, _, dead := tenantOutbox(t, mine.tenant)
	relay := begin(t, "cr_relay", mine.tenant)
	exec(t, relay, `SELECT id FROM outbox_events WHERE id = $1 FOR UPDATE`, unpublished)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	err = svc.Delete(ctx, mine.tenant)

	refusal, ok := errcode.As(err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, errcode.ServiceUnavailable.Name(), refusal.Code.Name())
	assert.Equal(t, time.Second, refusal.RetryAfter)
	require.NoError(t, ctx.Err(), "the budget ended the purge, not the caller")
	assert.Zero(t, adminCount(t, `SELECT count(*) FROM client WHERE tenant_id = $1`, mine.tenant), "the run reached the outbox")
	assert.Equal(t, 1, adminCount(t, `SELECT count(*) FROM outbox_events WHERE id = $1`, unpublished))

	require.NoError(t, relay.Rollback(context.Background()))
	require.NoError(t, svc.Delete(ctx, mine.tenant))

	assert.Zero(t, adminCount(t, `SELECT count(*) FROM outbox_events WHERE id = $1`, unpublished))
	assert.Zero(t, adminCount(t, `SELECT count(*) FROM outbox_dead_letters WHERE id = $1`, dead))
}

func TestARecordsReadOfOneTenantReturnsItsRecordsAndNoneOfAnother(t *testing.T) {
	svc := newRecordsService(t, appPool(t))
	mine, theirs := seed(t, newID()), seed(t, newID())

	page, err := svc.Read(t.Context(), mine.tenant, records.Position{})

	require.NoError(t, err)
	assert.Nil(t, page.Next)
	var got []uuid.UUID
	for _, it := range page.Items {
		switch p := it.Payload.(type) {
		case client.ChangedPayload:
			got = append(got, p.ClientID)
		case vendor.ChangedPayload:
			got = append(got, p.VendorID)
		case library.VersionedPayload:
			got = append(got, p.VersionID)
		}
	}
	assert.Equal(t, []uuid.UUID{mine.client, mine.vendor, mine.version}, got, "a client, a vendor and a library version, all of the tenant read")
	assert.NotContains(t, got, theirs.client)
	assert.NotContains(t, got, theirs.vendor)
	assert.NotContains(t, got, theirs.version)
}

func TestATenantDeletionLeavesEveryRowOfAnotherTenant(t *testing.T) {
	svc := newRecordsService(t, appPool(t))
	mine, theirs := seed(t, newID()), seed(t, newID())
	tenantOutbox(t, mine.tenant)
	theirUnpublished, _, theirDead := tenantOutbox(t, theirs.tenant)

	require.NoError(t, svc.Delete(t.Context(), mine.tenant))

	for _, table := range []string{"client", "vendor", "trade", "vendor_trade", "contact_lookup", "library_item", "library_item_version", "idempotency_key"} {
		assert.Zero(t, adminCount(t, `SELECT count(*) FROM `+table+` WHERE tenant_id = $1`, mine.tenant), table)
		assert.Equal(t, 1, adminCount(t, `SELECT count(*) FROM `+table+` WHERE tenant_id = $1`, theirs.tenant), table+" of the other tenant")
	}
	assert.Equal(t, 1, adminCount(t, `SELECT count(*) FROM outbox_events WHERE id = $1`, theirUnpublished))
	assert.Equal(t, 1, adminCount(t, `SELECT count(*) FROM outbox_dead_letters WHERE id = $1`, theirDead))
	assert.Equal(t, 1, adminCount(t, `SELECT count(*) FROM pending_audit_entries WHERE tenant_id = $1`, theirs.tenant))
	assert.Equal(t, 1, adminCount(t, `SELECT count(*) FROM tenant_closure WHERE tenant_id = $1`, mine.tenant))
	assert.Zero(t, adminCount(t, `SELECT count(*) FROM tenant_closure WHERE tenant_id = $1`, theirs.tenant))
}

func TestARedeletionOfARestoredTenantRemovesItsRowsAndItsUnpublishedEventsAgain(t *testing.T) {
	svc := newRecordsService(t, appPool(t))
	mine, theirs := seed(t, newID()), seed(t, newID())
	unpublished, published, _ := tenantOutbox(t, mine.tenant)
	theirUnpublished, _, _ := tenantOutbox(t, theirs.tenant)

	require.NoError(t, svc.Redelete(t.Context(), mine.tenant, true))

	for _, table := range []string{"client", "vendor", "trade", "vendor_trade", "contact_lookup", "library_item", "library_item_version", "idempotency_key"} {
		assert.Zero(t, adminCount(t, `SELECT count(*) FROM `+table+` WHERE tenant_id = $1`, mine.tenant), table)
		assert.Equal(t, 1, adminCount(t, `SELECT count(*) FROM `+table+` WHERE tenant_id = $1`, theirs.tenant), table+" of the other tenant")
	}
	assert.Zero(t, adminCount(t, `SELECT count(*) FROM outbox_events WHERE id = $1`, unpublished))
	assert.Equal(t, 1, adminCount(t, `SELECT count(*) FROM outbox_events WHERE id = $1`, published))
	assert.Equal(t, 1, adminCount(t, `SELECT count(*) FROM outbox_events WHERE id = $1`, theirUnpublished))
	assert.Equal(t, 1, adminCount(t, `SELECT count(*) FROM tenant_closure WHERE tenant_id = $1`, mine.tenant))
	assert.Zero(t, adminCount(t, `SELECT count(*) FROM pending_audit_entries WHERE tenant_id = $1 AND entry::text LIKE '%tenant.records_deleted%'`, mine.tenant),
		"Audit Log holds the deletion entry already, so none is written (LLD §9.1 step 4)")
}

func TestARedeletionWritesTheDeletionEntryWhenAuditLogHoldsNone(t *testing.T) {
	svc := newRecordsService(t, appPool(t))
	mine := seed(t, newID())

	require.NoError(t, svc.Redelete(t.Context(), mine.tenant, false))

	assert.Equal(t, 1, adminCount(t, `SELECT count(*) FROM pending_audit_entries WHERE tenant_id = $1 AND entry::text LIKE '%tenant.records_deleted%'`, mine.tenant))
}

func TestAPromotionAfterTheTenantDeletionClosedItAnswersTenantClosedAndAnotherTenantStillPromotes(t *testing.T) {
	f := newLibraryFixture(t)
	svc := newRecordsService(t, f.pool)
	other := f.tenant
	closed := newID()

	require.NoError(t, svc.Delete(t.Context(), closed))

	_, err := f.svc.Promote(f.ctx(closed), closed, *key("key-closed-promo", "fp-closed"), promotion(newID(), "Late"))
	assert.Equal(t, "TENANT_CLOSED", codeNameOf(t, err))
	assert.Equal(t, libraryTally{audits: 1}, libraryTallyOf(t, closed), "only the deletion's own audit entry; the promotion wrote nothing")
	res, err := f.svc.Promote(f.ctx(other), other, *key("key-open-promo", "fp-open"), promotion(newID(), "Open"))
	require.NoError(t, err)
	assert.True(t, res.Created)
}
