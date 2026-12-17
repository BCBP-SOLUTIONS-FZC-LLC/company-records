package port

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// AuditEntry is one entry of LLD §2.6. Action is the part after "company_records."; KeyParts are what the entry's
// idempotency key derives from: the record id, the restore epoch and the record version (§2.6 item 6).
type AuditEntry struct {
	TenantID   uuid.UUID
	Action     string
	ActorID    uuid.UUID
	System     bool
	TargetKind string
	TargetID   string
	KeyParts   []string
	OccurredAt time.Time
	Metadata   map[string]any
}

// AuditTrail writes an entry into the pending table in the caller's transaction.
type AuditTrail interface {
	Record(ctx context.Context, e AuditEntry) error
}
