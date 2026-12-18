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
	if err := s.close(ctx, tenantID); err != nil {
		return err
	}
	deadline := s.d.Clock.Now().Add(s.d.Budget)
	for _, table := range port.DeletionOrder() {
		for {
			if !s.d.Clock.Now().Before(deadline) {
				return errcode.New(errcode.ServiceUnavailable, "Rows of the tenant remain.").WithRetryAfter(retryAfter)
			}
			n, err := s.batch(ctx, tenantID, table)
			if err != nil {
				return err
			}
			if n < s.d.BatchSize {
				break
			}
		}
	}
	return nil
}

// close records the closure of the tenant and, when it is new, writes the audit entry in the same transaction.
func (s *Service) close(ctx context.Context, tenantID uuid.UUID) error {
	at := s.d.Clock.Now().UTC().Truncate(time.Microsecond)
	return s.d.Run.RunInTenantTx(ctx, tenantID, func(ctx context.Context) error {
		fresh, err := s.d.Deletion.Close(ctx, tenantID, at)
		if err != nil || !fresh {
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
