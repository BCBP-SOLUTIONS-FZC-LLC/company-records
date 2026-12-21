package port

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// AuditEvent is one entry read back from Audit Log (LLD §7.1 item 6).
type AuditEvent struct {
	ID         string
	OccurredAt time.Time
	EntryType  string
	Metadata   json.RawMessage
}

// AuditLog reads a tenant's entries from Audit Log's internal read (AL-7).
type AuditLog interface {
	// TenantEntries gives every entry of the tenant of one of the types from the instant on, oldest first.
	TenantEntries(ctx context.Context, tenantID uuid.UUID, from time.Time, entryTypes []string) ([]AuditEvent, error)
}

// DestructionRegister is the Tender Service's key destruction register (contract v0.7 §5.3).
type DestructionRegister interface {
	// DepartedTenants gives each tenant the register lists with a key whose authorisation or destruction came after the
	// instant, once, in id order.
	DepartedTenants(ctx context.Context, changedAfter time.Time) ([]uuid.UUID, error)
}

// TenantDirectory lists the tenants a database holds and tells which are closed (LLD §9.1 step 4).
type TenantDirectory interface {
	// Tenants gives at most limit tenant ids above after in id order, closed tenants included. A nil after starts at the
	// first.
	Tenants(ctx context.Context, after *uuid.UUID, limit int) ([]uuid.UUID, error)
	// Closed tells whether the tenant has a closure row. It runs in the transaction of ctx.
	Closed(ctx context.Context, tenantID uuid.UUID) (bool, error)
}
