// Package metrics registers the service metrics of LLD §7.4 through the platform HTTP library, which adds the
// identity labels and checks the names.
package metrics

import (
	"context"
	"errors"
	"sync"
	"time"

	events "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/push"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

// maxLabelValues caps a label that carries a peer's values.
const maxLabelValues = 50

// LabelCronJob is the grouping label the Pushgateway adds to every series a CronJob pushes.
const LabelCronJob = "cronjob"

type Metrics struct {
	securityEvents, peerUnmapped, catalogMissing, documentRefusals, idempotency, jobItems *gincommon.CounterVec
	erasureKeyMissing                                                                     gincommon.Counter
	staleTenants                                                                          *gincommon.GaugeVec
	lastSuccess, interval, staleAfter                                                     *gincommon.GaugeVec
	dependency                                                                            *gincommon.HistogramVec

	// The label that carries a peer's values keeps the first maxLabelValues of them.
	mu    sync.Mutex
	codes map[string]bool
}

var _ port.Metrics = (*Metrics)(nil)

// New registers the metrics on reg (nil is the library's registerer). The job series carry no label of their own:
// the Pushgateway's grouping key adds cronjob to every pushed series.
func New(reg gincommon.Registerer) (*Metrics, error) {
	m := &Metrics{codes: map[string]bool{}}
	var errs []error
	add := func(err error) { errs = append(errs, err) }
	var err error
	m.securityEvents, err = reuse(gincommon.NewCounterVec(reg, "tender_management_company_records_security_events_total", "Security events by name.", "event"))
	add(err)
	// increase() over a series that first appears at 1 is 0, so the events of fixed names exist from the start.
	if err == nil {
		for _, event := range []string{"tenancy_violation", "caller_not_admitted", "fresh_auth_refused"} {
			m.securityEvents.WithLabelValues(event)
		}
	}
	m.peerUnmapped, err = reuse(gincommon.NewCounterVec(reg, "tender_management_company_records_peer_unmapped_errors_total", "Peer answers that no mapping covers.", "dependency", "code"))
	add(err)
	m.erasureKeyMissing, err = reuse(gincommon.NewCounter(reg, "tender_management_company_records_erasure_key_missing_total", "Decryptions that found the tenant's key absent."))
	add(err)
	m.catalogMissing, err = reuse(gincommon.NewCounterVec(reg, "tender_management_company_records_catalog_code_missing_total", "Department codes the Catalog no longer knows.", "code"))
	add(err)
	m.documentRefusals, err = reuse(gincommon.NewCounterVec(reg, "tender_management_company_records_document_check_refusals_total", "Document checks that refused a version, by reason.", "reason"))
	add(err)
	m.idempotency, err = reuse(gincommon.NewCounterVec(reg, "tender_management_company_records_idempotency_outcomes_total", "Idempotency key outcomes.", "result"))
	add(err)
	m.staleTenants, err = reuse(gincommon.NewGaugeVec(reg, "tender_management_company_records_contact_hash_stale_tenants", "Tenants still behind the latest key version after the re-hash run."))
	add(err)
	m.lastSuccess, err = reuse(gincommon.NewGaugeVec(reg, "tender_management_company_records_job_last_success_timestamp_seconds", "Time of the last run that finished every item."))
	add(err)
	m.interval, err = reuse(gincommon.NewGaugeVec(reg, "tender_management_company_records_job_interval_seconds", "The CronJob's schedule interval."))
	add(err)
	m.staleAfter, err = reuse(gincommon.NewGaugeVec(reg, "tender_management_company_records_job_stale_after_seconds", "The CronJob's staleness threshold."))
	add(err)
	m.jobItems, err = reuse(gincommon.NewCounterVec(reg, "tender_management_company_records_job_items_total", "Items a CronJob run handled, by result.", "result"))
	add(err)
	m.dependency, err = dependencyHistogram(reg)
	add(err)
	return m, errors.Join(errs...)
}

func (m *Metrics) SecurityEvent(event string) { m.securityEvents.WithLabelValues(event).Inc() }

func (m *Metrics) PeerUnmapped(dependency, code string) {
	m.peerUnmapped.WithLabelValues(dependency, m.capped(code)).Inc()
}

// DecryptFailure counts a decryption that found the key absent; the other reasons are logged by the caller.
func (m *Metrics) DecryptFailure(reason string) {
	if reason == "key_missing" {
		m.erasureKeyMissing.Inc()
	}
}

func (m *Metrics) CatalogCodeMissing(code string) { m.catalogMissing.WithLabelValues(code).Inc() }

func (m *Metrics) DocumentCheckRefusal(reason string) {
	m.documentRefusals.WithLabelValues(reason).Inc()
}

func (m *Metrics) ContactHashStale(tenants int) {
	m.staleTenants.WithLabelValues().Set(float64(tenants))
}

func (m *Metrics) IdempotencyOutcome(result string) { m.idempotency.WithLabelValues(result).Inc() }

// JobRun records one CronJob run; the series are pushed by Push.
func (m *Metrics) JobRun(_ string, r port.JobRun) {
	for result, n := range r.Items {
		m.jobItems.WithLabelValues(result).Add(float64(n))
	}
	if r.StaleAfter > 0 {
		m.staleAfter.WithLabelValues().Set(r.StaleAfter.Seconds())
	}
	if r.Interval > 0 {
		m.interval.WithLabelValues().Set(r.Interval.Seconds())
	}
	if r.Outcome == port.JobSuccess {
		m.lastSuccess.WithLabelValues().Set(float64(r.At.Unix()))
	}
}

func (m *Metrics) DependencyRequest(dependency, operation, outcome string, d time.Duration) {
	m.dependency.WithLabelValues(dependency, operation, outcome).Observe(d.Seconds())
}

const dependencyMetric = "platform_dependency_request_seconds"

var dependencyBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

// dependencyHistogram gives platform_dependency_request_seconds. platform-events registers this histogram first, for its
// SQS calls, with its own help text, which differs from the one of the platform-gincommon registry, so
// gincommon.NewSharedHistogramVec conflicts with it. A collector built with platform-events' help text is the same
// descriptor, so registering it hands back the one platform-events holds.
func dependencyHistogram(reg gincommon.Registerer) (*gincommon.HistogramVec, error) {
	if reg == nil {
		reg = gincommon.MetricsRegisterer()
	}
	var help string
	for _, e := range events.MetricsRegistry() {
		if e.Name == dependencyMetric {
			help = e.HelpText()
		}
	}
	// metric-guard: shared with platform-events
	h := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: dependencyMetric, Help: help, ConstLabels: gincommon.MetricsConstLabels(), Buckets: dependencyBuckets,
	}, []string{"dependency", "operation", "outcome"})
	return reuse(h, reg.Register(h))
}

// capped keeps the first 50 values of a peer-supplied label and folds the rest into __other__.
func (m *Metrics) capped(v string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.codes[v] {
		return v
	}
	if len(m.codes) >= maxLabelValues {
		return "__other__"
	}
	m.codes[v] = true
	return v
}

// reuse takes the collector already registered under the same name, so building the metrics twice in one process,
// as a test does, shares one set.
func reuse[C any](c C, err error) (C, error) {
	var are prometheus.AlreadyRegisteredError
	if errors.As(err, &are) {
		if existing, ok := are.ExistingCollector.(C); ok {
			return existing, nil
		}
	}
	return c, err
}

// pushJob is the Pushgateway job name of every CronJob run.
const pushJob = "company-records-jobs"

// Push sends the registry's series to the Pushgateway, grouped by cronjob. POST semantics keep the series a failed
// run does not set, so a last success survives it.
func Push(ctx context.Context, url, cronjob string, g gincommon.Gatherer) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return push.New(url, pushJob).Grouping(LabelCronJob, cronjob).Gatherer(g).AddContext(ctx)
}
