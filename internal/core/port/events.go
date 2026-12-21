package port

import (
	"context"

	"github.com/google/uuid"
)

// Event is one event of LLD §5.1. Subject is the record id; OrderingKey is empty because the topic is standard (§5).
type Event struct {
	Type     string
	TenantID uuid.UUID
	Subject  string
	Payload  any
}

// Outbox enqueues events in the caller's transaction.
type Outbox interface {
	Enqueue(ctx context.Context, events ...Event) error
}
