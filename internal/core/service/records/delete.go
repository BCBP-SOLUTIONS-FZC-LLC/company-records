package records

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

// ActionDeleted is the audit action written with the closure row (LLD §2.6 item 3).
const ActionDeleted = "tenant.records_deleted"

// retryAfter is how soon the caller repeats a deletion that ran out of budget.
const retryAfter = time.Second

// Delete closes the tenant and empties its tables in batches, until none is left or the budget is spent (LLD §9.2). The
// first transaction waits for the tenant's running writes, records the closure and, when the closure is new, the audit
// entry. Each batch runs in a transaction of its own under the deletion role. A deletion that ran out of budget answers
// SERVICE_UNAVAILABLE, and the repeat resumes where it stopped.
func (s *Service) Delete(ctx context.Context, tenantID uuid.UUID) error {
	return s.delete(ctx, tenantID, true)
}

// delete is Delete with the choice of writing the audit entry of a new closure.
func (s *Service) delete(ctx context.Context, tenantID uuid.UUID, audited bool) error {
	if err := s.close(ctx, tenantID, audited); err != nil {
		return err
	}
	deadline := s.d.Clock.Now().Add(s.d.Budget)
	// A statement still running when the budget ends is cut off and rolls back.
	bounded, cancel := context.WithTimeout(ctx, s.d.Budget)
	defer cancel()
	remain := errcode.New(errcode.ServiceUnavailable, "Rows of the tenant remain.").WithRetryAfter(retryAfter)
	for _, table := range port.DeletionOrder() {
		for {
			if !s.d.Clock.Now().Before(deadline) {
				return remain
			}
			n, err := s.batch(bounded, tenantID, table)
			if err != nil {
				if ctx.Err() == nil && bounded.Err() != nil {
					return remain
				}
				return err
			}
			if n < s.d.BatchSize {
				break
			}
		}
	}
	return nil
}

// Redelete runs a deletion again after a restore brought the tenant's rows back (LLD §9.1 step 4). The closure is
// recorded again; the audit entry is written only when Audit Log does not hold one for the tenant.
func (s *Service) Redelete(ctx context.Context, tenantID uuid.UUID, auditHeld bool) error {
	return s.delete(ctx, tenantID, !auditHeld)
}

// close records the closure of the tenant and, when it is new and audited, writes the audit entry in the same
// transaction.
func (s *Service) close(ctx context.Context, tenantID uuid.UUID, audited bool) error {
	at := s.d.Clock.Now().UTC().Truncate(time.Microsecond)
	return s.d.Run.RunInTenantTx(ctx, tenantID, func(ctx context.Context) error {
		fresh, err := s.d.Deletion.Close(ctx, tenantID, at)
		if err != nil || !fresh || !audited {
			return err
		}
		return s.d.Audit.Record(ctx, port.AuditEntry{
			TenantID: tenantID, Action: ActionDeleted, System: true, TargetKind: "tenant", TargetID: tenantID.String(),
			KeyParts: []string{tenantID.String()}, OccurredAt: at,
		})
	})
}

func (s *Service) batch(ctx context.Context, tenantID uuid.UUID, table string) (n int, err error) {
	err = s.d.Run.RunAsDeletion(ctx, tenantID, func(ctx context.Context) error {
		n, err = s.d.Deletion.DeleteBatch(ctx, tenantID, table, s.d.BatchSize)
		return err
	})
	return n, err
}
