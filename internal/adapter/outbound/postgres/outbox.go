package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/outbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

const Source = "company-records"

// schemaVersion is the envelope's specversion; the payload schema's version rides dataschema (LLD §5).
const schemaVersion = "1"

type Outbox struct{}

var _ port.Outbox = (*Outbox)(nil)

func NewOutbox() *Outbox { return &Outbox{} }

// Enqueue writes the events into the outbox in the caller's transaction (LLD §5).
func (o *Outbox) Enqueue(ctx context.Context, evs ...port.Event) error {
	tx, ok := TxFrom(ctx)
	if !ok {
		return ErrNoTx
	}
	for _, ev := range evs {
		env, err := envelope(ctx, ev)
		if err != nil {
			return err
		}
		if err := outbox.Enqueue(ctx, tx, env); err != nil {
			return fmt.Errorf("enqueue %s: %w", ev.Type, err)
		}
	}
	return nil
}

// DeleteUnpublished deletes every event of the tenant that no relay has published, in one statement in the caller's
// transaction (LLD §2.7 item 3).
func DeleteUnpublished(ctx context.Context, tenantID uuid.UUID) (int64, error) {
	tx, ok := TxFrom(ctx)
	if !ok {
		return 0, ErrNoTx
	}
	return outbox.DeleteUnpublishedForTenant(ctx, tx, tenantID.String()) //nolint:wrapcheck // the caller names the table
}

func envelope(ctx context.Context, ev port.Event) (events.Envelope[json.RawMessage], error) {
	payload, err := json.Marshal(ev.Payload)
	if err != nil {
		return events.Envelope[json.RawMessage]{}, fmt.Errorf("encode %s: %w", ev.Type, err)
	}
	opts := []events.EnvelopeOpt{events.WithTenantID(ev.TenantID.String()), events.WithSchemaVersion(schemaVersion)}
	trace := events.TraceIDFromContext(ctx)
	if trace == "" {
		trace = gincommon.SpanTraceID(ctx)
	}
	if trace != "" {
		opts = append(opts, events.WithTraceID(trace))
	}
	if ev.Subject != "" {
		opts = append(opts, events.WithSubject(ev.Subject))
	}
	id, _ := identity.From(ctx)
	switch {
	case id.CorrelationID != "":
		opts = append(opts, events.WithCorrelationID(id.CorrelationID))
	case identity.RunID(ctx) != "":
		opts = append(opts, events.WithCorrelationID(identity.RunID(ctx)))
	}
	switch {
	case id.System:
		opts = append(opts, events.WithActor(identity.SystemUser))
	case id.UserID != uuid.Nil:
		opts = append(opts, events.WithActor(id.UserID.String()))
	}
	return events.NewEnvelope(ev.Type, Source, json.RawMessage(payload), opts...), nil
}
