// Package rehash moves each tenant's contact hashes to the latest key version of the tenant's erasure key
// (LLD §2.3 item 2, §7.1).
package rehash

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/vendor"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/protect"
)

// The sizes of LLD §7.1 item 4.
const (
	DefaultPageSize   = 100
	DefaultTenantPage = 200
	DefaultPasses     = 3
)

// Deps are what the service needs. A zero PageSize, TenantPage or Passes takes its default.
type Deps struct {
	Claims     port.HashVersionClaimer
	Stale      port.StaleRecordStore
	Contacts   port.ContactLookup
	Crypto     port.Encrypter
	Run        port.Transactor
	PageSize   int
	TenantPage int
	Passes     int
}

// Failure is a tenant the run could not bring to the latest key version.
type Failure struct {
	TenantID uuid.UUID
	Err      error
}

// Result counts what a run did. Rehashed counts records. Current counts the tenants that hold only the latest key
// version when the run is done with them, Closed those closed before or during the run and Behind those still not at it.
type Result struct {
	Rehashed int
	Current  int
	Closed   int
	Behind   int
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
	if d.PageSize == 0 {
		d.PageSize = DefaultPageSize
	}
	if d.TenantPage == 0 {
		d.TenantPage = DefaultTenantPage
	}
	if d.Passes == 0 {
		d.Passes = DefaultPasses
	}
	return &Service{d: d}
}

// Run re-hashes every tenant whose hashes are behind its key's latest version. A failure of one tenant is recorded in
// the result and the run goes on; a failed claim or a cancelled context ends it.
func (s *Service) Run(ctx context.Context) (Result, error) {
	var res Result
	var from *uuid.UUID
	for {
		tenants, err := s.d.Claims.ClaimKeyVersions(ctx, from, s.d.TenantPage)
		if err != nil {
			return res, fmt.Errorf("claim hash key versions: %w", err)
		}
		for _, t := range tenants {
			if err := ctx.Err(); err != nil {
				return res, fmt.Errorf("run stopped: %w", err)
			}
			if err := s.tenant(ctx, t, &res); err != nil {
				return res, fmt.Errorf("run stopped: %w", err)
			}
		}
		if len(tenants) < s.d.TenantPage {
			return res, nil
		}
		last := tenants[len(tenants)-1].TenantID
		from = &last
	}
}

// tenant brings one tenant to the latest key version and counts it. Only a cancelled context is an error.
func (s *Service) tenant(ctx context.Context, t port.TenantHashVersions, res *Result) error {
	latest, err := s.d.Crypto.LatestKeyVersion(ctx, t.TenantID)
	if err != nil {
		return s.failed(ctx, res, t.TenantID, fmt.Errorf("latest key version: %w", err))
	}
	if slices.Equal(t.KeyVersions, []int{latest}) {
		res.Current++
		return nil
	}
	for range s.d.Passes {
		changed, closed, err := s.pass(ctx, t.TenantID, latest, res)
		switch {
		case err != nil:
			return s.failed(ctx, res, t.TenantID, err)
		case closed:
			res.Closed++
			return nil
		case changed == 0:
			res.Current++
			return nil
		}
	}
	res.Behind++
	return nil
}

// failed counts the tenant as behind and keeps its error, unless the context ended, which ends the run.
func (s *Service) failed(ctx context.Context, res *Result, tenantID uuid.UUID, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	res.Behind++
	res.Failures = append(res.Failures, Failure{TenantID: tenantID, Err: err})
	return nil
}

// pass re-hashes every stale record of the tenant, clients first, each kind in pages in id order. It answers how many
// records had changed before their lock and whether the tenant is closed.
func (s *Service) pass(ctx context.Context, tenantID uuid.UUID, latest int, res *Result) (changed int, closed bool, err error) {
	// A record that will never open is passed over, so that the others do not stay under an old key version for good.
	var damaged error
	for _, kind := range []string{port.KindClient, port.KindVendor} {
		var cursor *uuid.UUID
		for {
			if err := ctx.Err(); err != nil {
				return changed, false, err
			}
			records, err := s.page(ctx, tenantID, kind, latest, cursor)
			if err != nil {
				return changed, false, err
			}
			for _, r := range records {
				outcome, err := s.record(ctx, tenantID, latest, r)
				if errors.Is(err, errcode.New(errcode.TenantClosed, "")) {
					return changed, true, nil
				}
				if errors.Is(err, port.ErrDamagedValue) {
					damaged = err
					continue
				}
				if err != nil {
					return changed, false, err
				}
				switch outcome {
				case replaced:
					res.Rehashed++
				case versionChanged:
					changed++
				case gone:
				}
			}
			if len(records) < s.d.PageSize {
				break
			}
			last := records[len(records)-1].Ref.ID
			cursor = &last
		}
	}
	return changed, false, damaged
}

func (s *Service) page(ctx context.Context, tenantID uuid.UUID, kind string, latest int, after *uuid.UUID) ([]port.StaleRecord, error) {
	var records []port.StaleRecord
	err := s.d.Run.RunInTenantTx(ctx, tenantID, func(ctx context.Context) error {
		var err error
		records, err = s.d.Stale.StaleRecords(ctx, tenantID, kind, latest, after, s.d.PageSize)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("read stale %s records: %w", kind, err)
	}
	return records, nil
}

type outcome int

const (
	replaced outcome = iota
	versionChanged
	gone
)

// record reads the addresses of a record and hashes them under the latest key version outside any transaction, then
// locks the record and replaces its hashes unless its version changed since the read.
func (s *Service) record(ctx context.Context, tenantID uuid.UUID, latest int, r port.StaleRecord) (outcome, error) {
	emails, err := s.emails(ctx, tenantID, r)
	if err != nil {
		return 0, err
	}
	hashes := make([]string, len(emails))
	for i, e := range emails {
		if hashes[i], err = s.d.Crypto.Hash(ctx, tenantID, latest, e); err != nil {
			return 0, fmt.Errorf("hash an address of %s %s: %w", r.Ref.Kind, r.Ref.ID, err)
		}
	}
	var out outcome
	err = s.d.Run.RunInTenantTx(ctx, tenantID, func(ctx context.Context) error {
		version, found, err := s.d.Stale.LockVersion(ctx, tenantID, r.Ref)
		switch {
		case err != nil:
			return err
		case !found:
			out = gone
			return nil
		case version != r.RecordVersion:
			out = versionChanged
			return nil
		}
		out = replaced
		return s.d.Contacts.Replace(ctx, tenantID, r.Ref.Kind, r.Ref.ID, hashes)
	})
	if err != nil {
		return 0, fmt.Errorf("replace the hashes of %s %s: %w", r.Ref.Kind, r.Ref.ID, err)
	}
	return out, nil
}

// emails opens the object of a record and gives its normalised addresses.
func (s *Service) emails(ctx context.Context, tenantID uuid.UUID, r port.StaleRecord) ([]string, error) {
	var emails func() []string
	var dst any
	switch r.Ref.Kind {
	case port.KindClient:
		var held client.Protected
		dst, emails = &held, func() []string { return held.Emails() }
	default:
		var held vendor.Protected
		dst, emails = &held, func() []string { return held.Emails() }
	}
	table := r.Ref.Kind
	if err := protect.Open(ctx, s.d.Crypto, tenantID, table, r.Ref.ID, r.Ciphertext, dst); err != nil {
		return nil, fmt.Errorf("open %s %s: %w", r.Ref.Kind, r.Ref.ID, err)
	}
	return emails(), nil
}
