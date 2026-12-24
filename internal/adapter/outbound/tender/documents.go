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

// The reasons a version is counted under. A pending scan is the one the caller can wait out.
const (
	scanBlocked = "scan_blocked"
	scanPending = "scan_pending"
)

// outcome is what the read of one version says: refused for a reason, or an error that stops the check.
type outcome struct {
	refused string
	err     error
}

// tenantDocumentVersion is the part of the contract's TenantDocumentVersion the check reads.
type tenantDocumentVersion struct {
	TenantPurpose string `json:"tenant_purpose"`
	IngestState   string `json:"ingest_state"`
	ScanState     string `json:"scan_state"`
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
	var refused, pending []string
	for i, o := range out {
		if o.refused == "" {
			continue
		}
		d.metrics.DocumentCheckRefusal(o.refused)
		if o.refused == scanPending {
			pending = append(pending, ids[i].String())
		} else {
			refused = append(refused, ids[i].String())
		}
	}
	// A refusal wins: waiting for the other scans would not make the request pass (LLD §4.5).
	if len(refused) > 0 {
		return errcode.New(errcode.DocumentReferenceInvalid, "A document version cannot be named.").With("document_version_ids", refused)
	}
	if len(pending) > 0 {
		return errcode.New(errcode.DocumentScanPending, "The malware scan of a document version still runs.").With("document_version_ids", pending)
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
		// An answer that does not say how the scan ended is broken, like one that cannot be decoded.
		if !knownScanState(v.ScanState) {
			return outcome{err: errcode.Wrap(errcode.DocumentCheckUnavailable, "", fmt.Errorf("tender-service: scan_state %q", v.ScanState))}
		}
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

func knownScanState(s string) bool {
	switch s {
	case "pending", "clean", "infected", "unscannable", "failed":
		return true
	}
	return false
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
	case v.ScanState == "pending":
		return scanPending
	case v.ScanState != "clean":
		return scanBlocked
	}
	return ""
}
