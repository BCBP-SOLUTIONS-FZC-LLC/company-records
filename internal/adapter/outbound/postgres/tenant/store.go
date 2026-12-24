// Package tenant is the PostgreSQL store of a tenant's closure and deletion (LLD §2.7, §3.10, §9.2).
package tenant

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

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

// The library's discard of dead letters does not join the caller's transaction, so this is the service's own write to
// an outbox table; the exemption in .github/scripts/check-outbox-access.sh names that single use (LLD §2.7 item 3).
const deleteDeadLetters = `DELETE FROM outbox_dead_letters
WHERE id IN (SELECT d.id FROM outbox_dead_letters d WHERE d.tenant_id = $1 LIMIT $2)`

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
		// One statement whatever the limit: the library has no batched purge.
		n, err = postgres.DeleteUnpublished(ctx, tenantID)
	case port.TableDeadLetters:
		var tag pgconn.CommandTag
		tag, err = tx.Exec(ctx, deleteDeadLetters, tenantID.String(), limit)
		n = tag.RowsAffected()
	default:
		return 0, fmt.Errorf("delete a batch of %q: not a table of the tenant deletion", table)
	}
	if err != nil {
		return 0, fmt.Errorf("delete a batch of %s: %w", table, err)
	}
	return int(n), nil
}
