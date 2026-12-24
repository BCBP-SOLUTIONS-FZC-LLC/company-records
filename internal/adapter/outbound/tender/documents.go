// Package tender is the client of the Tender Service's mesh-only document version read (LLD §4.5, contract §5.1).
package tender

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

// notFound is the errorCode of the read of a version the Tender Service does not hold for the tenant.
const notFound = "DOCUMENT_NOT_FOUND"

var _ port.DocumentChecker = (*Documents)(nil)

// Documents reads each named version, concurrently, with one retry on a 5xx or a timeout.
type Documents struct {
	peer    *peer.Client
	timeout time.Duration
	metrics port.Metrics
}

func NewDocuments(p *peer.Client, timeout time.Duration) *Documents {
	return &Documents{peer: p, timeout: timeout, metrics: port.NopMetrics{}}
}

// WithMetrics sets where a refused version is counted.
func (d *Documents) WithMetrics(m port.Metrics) *Documents {
	d.metrics = m
	return d
}

// outcome is what the read of one version says: refused for a reason, or an error that stops the check.
type outcome struct {
	refused string
	err     error
}

// tenantDocumentVersion is the part of the contract's TenantDocumentVersion the check reads.
type tenantDocumentVersion struct {
	TenantPurpose string `json:"tenant_purpose"`
	IngestState   string `json:"ingest_state"`
	Deleted       bool   `json:"deleted"`
}

func (d *Documents) Check(ctx context.Context, tenantID uuid.UUID, purpose string, ids []uuid.UUID) error {
	out := make([]outcome, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = d.read(ctx, tenantID, purpose, id)
		}()
	}
	wg.Wait()

	for _, o := range out {
		if o.err != nil {
			return o.err
		}
	}
	var refused []string
	for i, o := range out {
		if o.refused != "" {
			d.metrics.DocumentCheckRefusal(o.refused)
			refused = append(refused, ids[i].String())
		}
	}
	if len(refused) > 0 {
		return errcode.New(errcode.DocumentReferenceInvalid, "A document version cannot be named.").With("document_version_ids", refused)
	}
	return nil
}

func (d *Documents) read(ctx context.Context, tenantID uuid.UUID, purpose string, id uuid.UUID) outcome {
	var v tenantDocumentVersion
	err := d.peer.Do(ctx, peer.Call{
		Method: http.MethodGet, Path: fmt.Sprintf("/api/v1/internal/tenants/%s/document-versions/%s", tenantID, id),
		Tenant: tenantID, Caller: peer.System, Timeout: d.timeout, Retries: 1, Operation: "document_version", Response: &v,
	})
	var se *peer.StatusError
	switch {
	case err == nil:
		return outcome{refused: refusal(v, purpose)}
	case errors.As(err, &se) && se.Status == http.StatusNotFound && se.Code == notFound:
		return outcome{refused: "not_found"}
	case errors.As(err, &se) && (se.Status == http.StatusUnauthorized || se.Status == http.StatusForbidden):
		// The service sent the wrong identity: a configuration fault that pages (LLD §4.5).
		d.peer.CountUnmapped(se)
		return outcome{err: errcode.Wrap(errcode.DocumentCheckUnavailable, "", err)}
	case errors.As(err, &se):
		return outcome{err: d.peer.Unmapped(se)}
	}
	return outcome{err: errcode.Wrap(errcode.DocumentCheckUnavailable, "", err)}
}

// refusal is the reason a version cannot be named, or empty when it can (contract §5.1).
func refusal(v tenantDocumentVersion, purpose string) string {
	switch {
	case v.TenantPurpose != purpose:
		return "purpose"
	case v.Deleted:
		return "deleted"
	case v.IngestState == "quarantined":
		return "quarantined"
	}
	return ""
}
