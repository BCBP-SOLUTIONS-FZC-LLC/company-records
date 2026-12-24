// Package catalog resolves the IAM Catalog's system departments (LLD §4.1 item 2, §7.2).
package catalog

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/access"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

const (
	Fresh = 600 * time.Second
	Stale = 24 * time.Hour
)

var _ port.Departments = (*Departments)(nil)

// Departments reads the ids through the Catalog and keeps them in process: fresh for Fresh, then served for up to
// Stale past that while the Catalog fails (LLD §7.2).
type Departments struct {
	peer    *peer.Client
	timeout time.Duration
	now     func() time.Time
	metrics port.Metrics

	mu    sync.Mutex
	cache map[uuid.UUID]entry
}

type entry struct {
	ids       access.SystemDepartments
	known     map[uuid.UUID]struct{}
	fetchedAt time.Time
}

func NewDepartments(p *peer.Client, timeout time.Duration) *Departments {
	return &Departments{peer: p, timeout: timeout, now: time.Now, metrics: port.NopMetrics{}, cache: map[uuid.UUID]entry{}}
}

// WithMetrics sets where a department code the Catalog no longer knows is counted.
func (d *Departments) WithMetrics(m port.Metrics) *Departments {
	d.metrics = m
	return d
}

func (d *Departments) cached(tenantID uuid.UUID) (entry, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	e, ok := d.cache[tenantID]
	return e, ok
}

func (d *Departments) Resolve(ctx context.Context, tenantID uuid.UUID) (access.SystemDepartments, error) {
	e, err := d.load(ctx, tenantID)
	return e.ids, err
}

func (d *Departments) Has(ctx context.Context, tenantID, departmentID uuid.UUID) (bool, error) {
	e, err := d.load(ctx, tenantID)
	if err != nil {
		return false, err
	}
	_, ok := e.known[departmentID]
	return ok, nil
}

func (d *Departments) load(ctx context.Context, tenantID uuid.UUID) (entry, error) {
	now := d.now()
	cached, ok := d.cached(tenantID)
	if ok && now.Sub(cached.fetchedAt) < Fresh {
		return cached, nil
	}
	fetched, err := d.fetch(ctx, tenantID)
	if err == nil {
		fetched.fetchedAt = now
		d.mu.Lock()
		d.cache[tenantID] = fetched
		d.mu.Unlock()
		return fetched, nil
	}
	if ok && now.Sub(cached.fetchedAt) < Fresh+Stale {
		return cached, nil
	}
	return entry{}, d.failure(err)
}

// failure answers a failed read. A refusal is no outage: no mapping covers it, so it answers 500 INTERNAL_ERROR and
// is counted.
func (d *Departments) failure(err error) error {
	var se *peer.StatusError
	if errors.As(err, &se) {
		return d.peer.Unmapped(se)
	}
	return errcode.Wrap(errcode.DepartmentsUnavailable, "", err)
}

func (d *Departments) fetch(ctx context.Context, tenantID uuid.UUID) (entry, error) {
	var resp struct {
		Departments []struct {
			ID   uuid.UUID `json:"id"`
			Code string    `json:"code"`
		} `json:"departments"`
	}
	err := d.peer.Do(ctx, peer.Call{
		Method: http.MethodGet, Path: "/api/v1/internal/departments", Tenant: tenantID, Caller: peer.System,
		Timeout: d.timeout, Retries: 1, Operation: "departments", Response: &resp,
	})
	if err != nil {
		return entry{}, err
	}
	var ids access.SystemDepartments
	known := make(map[uuid.UUID]struct{}, len(resp.Departments))
	for _, it := range resp.Departments {
		known[it.ID] = struct{}{}
		switch it.Code {
		case access.CodeTenderBD:
			ids.TenderBD = it.ID
		case access.CodeProcurement:
			ids.Procurement = it.ID
		case access.CodeContracts:
			ids.Contracts = it.ID
		}
	}
	for code, id := range map[string]uuid.UUID{access.CodeTenderBD: ids.TenderBD, access.CodeProcurement: ids.Procurement, access.CodeContracts: ids.Contracts} {
		if id == uuid.Nil {
			d.metrics.CatalogCodeMissing(code)
		}
	}
	return entry{ids: ids, known: known}, nil
}
