// Package tenant is the PostgreSQL store of a tenant's closure and deletion (LLD §2.7, §3.10, §9.2).
package tenant

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/tenant/sqlcgen"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

// Store runs in the transaction of the context, which the caller opens: the closure under the application role, each
// batch under the deletion role.
type Store struct {
	lockWait time.Duration
}

var _ port.TenantDeletion = (*Store)(nil)

// NewStore waits at most lockWait for the tenant's running writes before it records the closure.
func NewStore(lockWait time.Duration) *Store { return &Store{lockWait: lockWait} }

func (s *Store) Close(ctx context.Context, tenantID uuid.UUID, at time.Time) (bool, error) {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return false, postgres.ErrNoTx
	}
	q := sqlcgen.New(tx)
	if _, err := q.SetLockTimeout(ctx, fmt.Sprintf("%dms", s.lockWait.Milliseconds())); err != nil {
		return false, fmt.Errorf("set the lock wait: %w", err)
	}
	if err := q.LockTenantWrites(ctx, tenantID); err != nil {
		return false, fmt.Errorf("wait for the tenant's writes: %w", err)
	}
	n, err := q.InsertClosure(ctx, sqlcgen.InsertClosureParams{TenantID: tenantID, ClosedAt: at})
	if err != nil {
		return false, fmt.Errorf("record the closure: %w", err)
	}
	return n == 1, nil
}

// The outbox tables belong to platform-events, which has no purge of one tenant's rows. LLD §2.7 item 3 deletes the
// tenant's unpublished events and its dead letters so that no further event is published for it; the exemption of this
// file in .github/scripts/check-outbox-access.sh names that single use. A published event is kept: the relay has
// delivered it and PrunePublished removes it.
const (
	deleteUnpublishedEvents = `DELETE FROM outbox_events
WHERE id IN (SELECT e.id FROM outbox_events e WHERE e.tenant_id = $1 AND e.published_at IS NULL LIMIT $2)`
	deleteDeadLetters = `DELETE FROM outbox_dead_letters
WHERE id IN (SELECT d.id FROM outbox_dead_letters d WHERE d.tenant_id = $1 LIMIT $2)`
)

func deleteOutbox(ctx context.Context, tx postgres.DBTX, statement string, tenantID uuid.UUID, limit int) (int64, error) {
	tag, err := tx.Exec(ctx, statement, tenantID.String(), limit)
	return tag.RowsAffected(), err //nolint:wrapcheck // the caller names the table
}

func (s *Store) DeleteBatch(ctx context.Context, tenantID uuid.UUID, table string, limit int) (int, error) {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return 0, postgres.ErrNoTx
	}
	q := sqlcgen.New(tx)
	rows := int32(limit) //nolint:gosec // the limit is a batch size
	var n int64
	var err error
	switch table {
	case port.TableLibraryVersions:
		n, err = q.DeleteLibraryVersionsBatch(ctx, sqlcgen.DeleteLibraryVersionsBatchParams{TenantID: tenantID, RowLimit: rows})
	case port.TableLibraryItems:
		n, err = q.DeleteLibraryItemsBatch(ctx, sqlcgen.DeleteLibraryItemsBatchParams{TenantID: tenantID, RowLimit: rows})
	case port.TableContactHashes:
		n, err = q.DeleteContactHashesBatch(ctx, sqlcgen.DeleteContactHashesBatchParams{TenantID: tenantID, RowLimit: rows})
	case port.TableVendorTrades:
		n, err = q.DeleteVendorTradesBatch(ctx, sqlcgen.DeleteVendorTradesBatchParams{TenantID: tenantID, RowLimit: rows})
	case port.TableClients:
		n, err = q.DeleteClientsBatch(ctx, sqlcgen.DeleteClientsBatchParams{TenantID: tenantID, RowLimit: rows})
	case port.TableVendors:
		n, err = q.DeleteVendorsBatch(ctx, sqlcgen.DeleteVendorsBatchParams{TenantID: tenantID, RowLimit: rows})
	case port.TableTrades:
		n, err = q.DeleteTradesBatch(ctx, sqlcgen.DeleteTradesBatchParams{TenantID: tenantID, RowLimit: rows})
	case port.TableIdempotencyKeys:
		n, err = q.DeleteIdempotencyKeysBatch(ctx, sqlcgen.DeleteIdempotencyKeysBatchParams{TenantID: tenantID, RowLimit: rows})
	case port.TableOutboxEvents:
		n, err = deleteOutbox(ctx, tx, deleteUnpublishedEvents, tenantID, limit)
	case port.TableDeadLetters:
		n, err = deleteOutbox(ctx, tx, deleteDeadLetters, tenantID, limit)
	default:
		return 0, fmt.Errorf("delete a batch of %q: not a table of the tenant deletion", table)
	}
	if err != nil {
		return 0, fmt.Errorf("delete a batch of %s: %w", table, err)
	}
	return int(n), nil
}
