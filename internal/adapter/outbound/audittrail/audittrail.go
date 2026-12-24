// Package audittrail writes the audit entries of LLD §2.6 into the platform-audit buffer in the change's transaction
// and builds its delivery.
package audittrail

import (
	"context"
	"fmt"
	"strings"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-audit/pkg/audit"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-audit/pkg/auditoutbox"
	auditconfig "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-audit/pkg/config"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

// EntryTypePrefix starts the type of every entry (LLD §2.6 item 3).
const EntryTypePrefix = "company_records."

// producer is the source service an entry is checked with. The enqueuer sets the configured one.
const producer = "company-records"

type Trail struct {
	enq         *auditoutbox.Enqueuer
	maxMetadata int
}

var _ port.AuditTrail = (*Trail)(nil)

// New builds the trail. maxMetadata is the AUDIT_MAX_METADATA_BYTES of the enqueuer; zero is the library's default.
func New(enq *auditoutbox.Enqueuer, maxMetadata int) *Trail {
	return &Trail{enq: enq, maxMetadata: maxMetadata}
}

// NewEnqueuer builds the library's enqueuer from the AUDIT_ settings.
func NewEnqueuer(cfg auditconfig.Config, log port.Logger) (*auditoutbox.Enqueuer, error) {
	enq, err := auditoutbox.NewEnqueuer(cfg.EnqueueConfig(log))
	if err != nil {
		return nil, fmt.Errorf("audit enqueuer: %w", err)
	}
	return enq, nil
}

// NewDelivery builds the runner that delivers the buffered entries on the drainer pool. NewRunner itself refuses a
// pool whose role cannot read every tenant's entries (LLD §6.1 item 4). The runner delivers nothing while
// AUDIT_LOG_BASE_URL is unset.
func NewDelivery(cfg auditconfig.Config, drainer *postgres.Pool, enq *auditoutbox.Enqueuer, log port.Logger) (*auditoutbox.Runner, error) {
	client, err := cfg.NewClient(log)
	if err != nil {
		return nil, fmt.Errorf("audit client: %w", err)
	}
	runner, err := auditoutbox.NewRunner(cfg.RunnerConfig(drainer, client, enq, log))
	if err != nil {
		return nil, fmt.Errorf("audit delivery: %w", err)
	}
	return runner, nil
}

// CheckEnqueueAccess refuses a pool whose role cannot insert into the buffer, which the library would otherwise hide
// (LLD §6.1 item 4).
func CheckEnqueueAccess(ctx context.Context, app *postgres.Pool) error {
	if err := auditoutbox.CheckEnqueueAccess(ctx, app); err != nil {
		return fmt.Errorf("audit enqueue access: %w", err)
	}
	return nil
}

// Record writes the entry in the transaction of ctx. The key derives from the action and the entry's key parts.
func (t *Trail) Record(ctx context.Context, e port.AuditEntry) error {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return postgres.ErrNoTx
	}
	entry, err := entryOf(e)
	if err != nil {
		return err
	}
	key := t.enq.NewKeyStrict(append([]string{e.Action}, e.KeyParts...)...)
	// The library drops an entry it refuses and reports success, which would let the change commit without its entry
	// (LLD §2.6, §4.9 item 2).
	checked := entry
	checked.SourceService = producer
	if err := audit.Validate(checked, key, t.maxMetadata); err != nil {
		return fmt.Errorf("audit entry %s: %w", e.Action, err)
	}
	if err := t.enq.Enqueue(ctx, tx, entry, key); err != nil {
		return fmt.Errorf("enqueue audit entry %s: %w", e.Action, err)
	}
	return nil
}

func entryOf(e port.AuditEntry) (audit.Entry, error) {
	entryType := EntryTypePrefix + e.Action
	out := audit.Entry{
		TenantID:        e.TenantID,
		EntryType:       entryType,
		Action:          verb(e.Action),
		Actor:           audit.UserActor(e.ActorID),
		OccurredAt:      e.OccurredAt,
		SourceEventType: entryType,
	}
	if e.System {
		// audit.SystemActor is for IAM's own services (LLD §2.6 item 5).
		out.Actor = audit.CommercialSystemActor()
	}
	if e.TargetKind != "" {
		out.Target = &audit.Target{Type: e.TargetKind, ID: e.TargetID}
	}
	if len(e.Metadata) > 0 {
		md, err := audit.Metadata(e.Metadata)
		if err != nil {
			return audit.Entry{}, fmt.Errorf("audit metadata of %s: %w", e.Action, err)
		}
		out.Metadata = md
	}
	return out, nil
}

// verb is the AL-5 action of an entry: what happened to the record, from the last part of the action name.
func verb(action string) string {
	last := action[strings.LastIndex(action, ".")+1:]
	switch last {
	case "created", "promoted", "versioned":
		return "create"
	case "contact_erased", "contact_erasure", "records_deleted":
		return "delete"
	case "contact_access":
		return "read"
	}
	return "update"
}
