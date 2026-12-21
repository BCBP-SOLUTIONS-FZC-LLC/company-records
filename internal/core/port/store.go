package port

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/idempotency"
)

type Transactor interface {
	// RunInTx runs fn in one transaction of the tenant in ctx's identity.
	RunInTx(ctx context.Context, fn func(ctx context.Context) error) error
	// RunInTenantTx runs fn in one transaction of the given tenant, for a route or job that has no identity.
	RunInTenantTx(ctx context.Context, tenantID uuid.UUID, fn func(ctx context.Context) error) error
	// RunAsDeletion runs fn in one transaction of the tenant under the deletion role (LLD §6.1).
	RunAsDeletion(ctx context.Context, tenantID uuid.UUID, fn func(ctx context.Context) error) error
	// ForTenant scopes the reads made outside a transaction to the tenant, for a job that has no identity.
	ForTenant(ctx context.Context, tenantID uuid.UUID) context.Context
}

// IdempotencyStore keeps the key rows of LLD §3.8. Every method runs in the transaction of ctx. An absent row
// answers a nil record.
type IdempotencyStore interface {
	// Find reads a key.
	Find(ctx context.Context, tenantID uuid.UUID, key string) (*idempotency.Record, error)
	// Lock reads a key and holds its row until the transaction ends.
	Lock(ctx context.Context, tenantID uuid.UUID, key string) (*idempotency.Record, error)
	// Lease inserts a leased row before a peer call. An existing row is returned and nothing is written; a
	// concurrent insert of the same key waits for the other transaction.
	Lease(ctx context.Context, tenantID uuid.UUID, key, fingerprint string, leaseUntil time.Time) (existing *idempotency.Record, err error)
	// TakeOver extends the lease of a row whose lease passed.
	TakeOver(ctx context.Context, tenantID uuid.UUID, key string, leaseUntil time.Time) error
	// Complete records the status and record id on a leased row.
	Complete(ctx context.Context, tenantID uuid.UUID, key string, result idempotency.Result) error
	// InsertCompleted inserts a finished row in the effect transaction. An existing row is returned and nothing is
	// written; a concurrent insert of the same key waits for the other transaction.
	InsertCompleted(ctx context.Context, tenantID uuid.UUID, key, fingerprint string, result idempotency.Result) (existing *idempotency.Record, err error)
	// Release deletes a leased row that has no result, so a retry runs from the start.
	Release(ctx context.Context, tenantID uuid.UUID, key string) error
}
