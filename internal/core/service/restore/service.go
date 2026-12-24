// Package restore repairs a restored database: it deletes again the tenants that left after the restore point and
// re-applies the contact erasures recorded after it (LLD §9.1 steps 4 and 5).
package restore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

// The audit entry types the repair reads (LLD §2.6 item 3).
const (
	EntryContactErasure = "company_records.privacy.contact_erasure"
	EntryRecordsDeleted = "company_records.tenant.records_deleted"
)

// DefaultTenantPage is how many tenants of the database one read lists.
const DefaultTenantPage = 200

// Deleter runs a tenant deletion again. auditHeld tells that Audit Log already holds the tenant's deletion entry.
type Deleter interface {
	Redelete(ctx context.Context, tenantID uuid.UUID, auditHeld bool) error
}

// Eraser runs an erasure again by the keyed hashes its request entry holds and answers how many records changed.
type Eraser interface {
	Reapply(ctx context.Context, tenantID uuid.UUID, hashes []string) (int, error)
}

// Deps are what the service needs. A zero TenantPage takes its default.
type Deps struct {
	Tenants    port.TenantDirectory
	Register   port.DestructionRegister
	Audit      port.AuditLog
	Run        port.Transactor
	Deleter    Deleter
	Eraser     Eraser
	Point      time.Time
	TenantPage int
}

// Failure is a tenant the run could not repair.
type Failure struct {
	TenantID uuid.UUID
	Err      error
}

// Result counts what a run did. Checked, Deleted, Skipped and the failures count tenants, Erased counts records.
type Result struct {
	Checked  int
	Deleted  int
	Erased   int
	Skipped  int
	Failures []Failure
}

// Err joins the failures of the run, each naming its tenant.
func (r Result) Err() error {
	errs := make([]error, len(r.Failures))
	for i, f := range r.Failures {
		errs[i] = fmt.Errorf("tenant %s: %w", f.TenantID, f.Err)
	}
	return errors.Join(errs...)
}

type Service struct {
	d Deps
}

func New(d Deps) *Service {
	if d.TenantPage == 0 {
		d.TenantPage = DefaultTenantPage
	}
	return &Service{d: d}
}

// erasureMargin reaches back to an erasure that was still changing records at the restore point: its entry is written
// before them. Running one again changes nothing that was already erased (LLD §9.1 step 5).
const erasureMargin = time.Hour

// deleteAttempts is how many times a deletion that ran out of its budget is repeated (LLD §9.2 item 2).
const deleteAttempts = 3

// Run checks every tenant the Tender Service's register lists or the database holds. A failure of one tenant is
// recorded in the result and the run goes on; a failed read of the register or of the tenant list, or a cancelled
// context, ends it (LLD §9.1 steps 4 and 5).
func (s *Service) Run(ctx context.Context) (Result, error) {
	var res Result
	departed, err := s.d.Register.DepartedTenants(ctx, s.d.Point)
	if err != nil {
		return res, fmt.Errorf("read the destruction register: %w", err)
	}
	listed := make(map[uuid.UUID]bool, len(departed))
	for _, id := range departed {
		listed[id] = false
	}
	var from *uuid.UUID
	for {
		tenants, err := s.d.Tenants.Tenants(ctx, from, s.d.TenantPage)
		if err != nil {
			return res, fmt.Errorf("list the tenants of the database: %w", err)
		}
		for _, id := range tenants {
			if err := s.tenant(ctx, id, listed, &res); err != nil {
				return res, err
			}
		}
		if len(tenants) < s.d.TenantPage {
			break
		}
		last := tenants[len(tenants)-1]
		from = &last
	}
	for _, id := range departed {
		if checked := listed[id]; !checked {
			if err := s.tenant(ctx, id, listed, &res); err != nil {
				return res, err
			}
		}
	}
	return res, nil
}

// tenant repairs one tenant and marks it checked. Only a cancelled context is an error.
func (s *Service) tenant(ctx context.Context, id uuid.UUID, listed map[uuid.UUID]bool, res *Result) error {
	_, inRegister := listed[id]
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("run stopped: %w", err)
	}
	listed[id] = true
	res.Checked++
	if err := s.repair(ctx, id, inRegister, res); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("run stopped: %w", ctxErr)
		}
		res.Failures = append(res.Failures, Failure{TenantID: id, Err: err})
	}
	return nil
}

// repair deletes the tenant again when it left, and otherwise re-applies the erasures recorded after the restore
// point or shortly before it, unless the tenant is closed. A deletion counts only from the point.
func (s *Service) repair(ctx context.Context, id uuid.UUID, inRegister bool, res *Result) error {
	entries, err := s.d.Audit.TenantEntries(ctx, id, s.d.Point.Add(-erasureMargin), []string{EntryContactErasure, EntryRecordsDeleted})
	if err != nil {
		return err
	}
	auditHeld := slices.ContainsFunc(entries, func(e port.AuditEvent) bool {
		return e.EntryType == EntryRecordsDeleted && !e.OccurredAt.Before(s.d.Point)
	})
	if inRegister || auditHeld {
		if err := s.redelete(ctx, id, auditHeld); err != nil {
			return err
		}
		res.Deleted++
		return nil
	}
	var closed bool
	err = s.d.Run.RunInTenantTx(ctx, id, func(ctx context.Context) (err error) {
		closed, err = s.d.Tenants.Closed(ctx, id)
		return err
	})
	if err != nil {
		return fmt.Errorf("read the closure: %w", err)
	}
	if closed {
		res.Skipped++
		return nil
	}
	// The parts of one request each carry its hashes, so a set of hashes is applied once.
	applied := map[string]bool{}
	// An erasure that met a damaged record has erased every other one, so the later entries still run.
	var damaged error
	for _, e := range entries {
		if e.EntryType != EntryContactErasure {
			continue
		}
		var recorded struct {
			ContactHashes []string `json:"contact_hashes"`
		}
		if err := json.Unmarshal(e.Metadata, &recorded); err != nil {
			return fmt.Errorf("read the erasure entry %s: %w", e.ID, err)
		}
		set := strings.Join(recorded.ContactHashes, " ")
		if applied[set] {
			continue
		}
		applied[set] = true
		n, err := s.d.Eraser.Reapply(ctx, id, recorded.ContactHashes)
		res.Erased += n
		if err != nil {
			err = fmt.Errorf("re-apply the erasure of entry %s: %w", e.ID, err)
			if !errors.Is(err, port.ErrDamagedValue) {
				return errors.Join(damaged, err)
			}
			damaged = errors.Join(damaged, err)
		}
	}
	return damaged
}

// redelete repeats a deletion that answered SERVICE_UNAVAILABLE for its budget, as the Tender Service's repeat does.
func (s *Service) redelete(ctx context.Context, id uuid.UUID, auditHeld bool) error {
	var err error
	for range deleteAttempts {
		if err = s.d.Deleter.Redelete(ctx, id, auditHeld); !errors.Is(err, errcode.New(errcode.ServiceUnavailable, "")) {
			return err
		}
	}
	return err
}
