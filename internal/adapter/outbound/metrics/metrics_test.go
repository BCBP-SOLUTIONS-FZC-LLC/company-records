package metrics

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	events "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

func TestMain(m *testing.M) {
	_ = gincommon.ObservabilityMiddlewares(gincommon.Config{ServiceName: "company-records", Domain: "tender_management", Environment: "dev"})
	os.Exit(m.Run())
}

func TestTheDependencyHistogramIsTheOnePlatformEventsRegistered(t *testing.T) {
	reg := prometheus.NewRegistry()
	_, err := events.InitMetrics(events.MetricsIdentityFromLabels(gincommon.MetricsConstLabels()), reg)
	require.NoError(t, err)
	m, err := New(reg)
	require.NoError(t, err)

	m.DependencyRequest("tender-service", "document_version", "success", time.Millisecond)

	families, err := reg.Gather()
	require.NoError(t, err)
	var series int
	for _, f := range families {
		if f.GetName() == "platform_dependency_request_seconds" {
			series += len(f.GetMetric())
		}
	}
	assert.Equal(t, 1, series)
}

func TestTheCountersOfFixedNamesStartAtZero(t *testing.T) {
	reg := prometheus.NewRegistry()

	// increase() over a series that first appears at 1 is 0, so without these the first event would never alert.
	_, err := New(reg)
	require.NoError(t, err)

	families, err := reg.Gather()
	require.NoError(t, err)
	got := map[string]float64{}
	for _, f := range families {
		for _, s := range f.GetMetric() {
			name := f.GetName()
			for _, l := range s.GetLabel() {
				if l.GetName() == "event" {
					name += " " + l.GetValue()
				}
			}
			got[name] = s.GetCounter().GetValue()
		}
	}
	for _, want := range []string{
		"tender_management_company_records_security_events_total tenancy_violation",
		"tender_management_company_records_security_events_total caller_not_admitted",
		"tender_management_company_records_security_events_total fresh_auth_refused",
		"tender_management_company_records_erasure_key_missing_total",
	} {
		v, ok := got[want]
		assert.True(t, ok, want)
		assert.Zero(t, v, want)
	}
}

func TestMetricsAreRegisteredAndRecorded(t *testing.T) {
	reg := prometheus.NewRegistry()
	m, err := New(reg)
	require.NoError(t, err)

	m.SecurityEvent("tenancy_violation")
	m.SecurityEvent("tenancy_violation")
	m.CatalogCodeMissing("PROCUREMENT")
	m.DocumentCheckRefusal("not_found")
	m.IdempotencyOutcome("replay")
	m.ContactHashStale(3)
	m.ContactHashStale(1)
	at := time.Unix(1_800_000_000, 0)
	m.JobRun("idempotency-prune", port.JobRun{Outcome: port.JobSuccess, Items: map[string]int{"deleted": 2}, At: at, Interval: time.Hour, StaleAfter: 3 * time.Hour})

	assert.InDelta(t, 2, testutil.ToFloat64(m.securityEvents.WithLabelValues("tenancy_violation")), 0)
	assert.InDelta(t, 1, testutil.ToFloat64(m.catalogMissing.WithLabelValues("PROCUREMENT")), 0)
	assert.InDelta(t, 1, testutil.ToFloat64(m.documentRefusals.WithLabelValues("not_found")), 0)
	assert.InDelta(t, 1, testutil.ToFloat64(m.idempotency.WithLabelValues("replay")), 0)
	assert.InDelta(t, 1, testutil.ToFloat64(m.staleTenants.WithLabelValues()), 0, "a run sets the gauge, not adds to it")
	assert.InDelta(t, 2, testutil.ToFloat64(m.jobItems.WithLabelValues("deleted")), 0)
	assert.InDelta(t, float64(at.Unix()), testutil.ToFloat64(m.lastSuccess.WithLabelValues()), 0)
	assert.InDelta(t, 3600, testutil.ToFloat64(m.interval.WithLabelValues()), 0)
	assert.InDelta(t, 10800, testutil.ToFloat64(m.staleAfter.WithLabelValues()), 0)

	families, err := reg.Gather()
	require.NoError(t, err)
	for _, f := range families {
		assert.Regexp(t, `^tender_management_company_records_[a-z_]+$`, f.GetName())
	}
}

func TestFailedJobRunLeavesTheLastSuccessUnset(t *testing.T) {
	m, err := New(prometheus.NewRegistry())
	require.NoError(t, err)

	m.JobRun("idempotency-prune", port.JobRun{Outcome: port.JobFailure, At: time.Now()})

	assert.Zero(t, testutil.CollectAndCount(m.lastSuccess), "no success series exists until a run succeeds")
	assert.Zero(t, testutil.CollectAndCount(m.interval))
}

func TestDecryptFailureCountsOnlyAMissingKey(t *testing.T) {
	m, err := New(prometheus.NewRegistry())
	require.NoError(t, err)

	m.DecryptFailure("engine_unavailable")
	m.DecryptFailure("context_mismatch")
	assert.Zero(t, testutil.ToFloat64(m.erasureKeyMissing))
	m.DecryptFailure("key_missing")

	assert.InDelta(t, 1, testutil.ToFloat64(m.erasureKeyMissing), 0)
}

func TestPeerUnmappedCodeIsCapped(t *testing.T) {
	m, err := New(prometheus.NewRegistry())
	require.NoError(t, err)

	for i := range maxLabelValues + 5 {
		m.PeerUnmapped("catalog", "CODE_"+strconv.Itoa(i))
	}
	m.PeerUnmapped("catalog", "CODE_0")

	assert.InDelta(t, 5, testutil.ToFloat64(m.peerUnmapped.WithLabelValues("catalog", "__other__")), 0)
	assert.InDelta(t, 2, testutil.ToFloat64(m.peerUnmapped.WithLabelValues("catalog", "CODE_0")), 0, "a seen code keeps its own series")
}

func TestBuildingTheMetricsTwiceSharesOneSet(t *testing.T) {
	reg := prometheus.NewRegistry()
	first, err := New(reg)
	require.NoError(t, err)
	second, err := New(reg)
	require.NoError(t, err)

	first.SecurityEvent("tenancy_violation")

	assert.InDelta(t, 1, testutil.ToFloat64(second.securityEvents.WithLabelValues("tenancy_violation")), 0)
}

func TestNewOnARegistryHoldingAServiceMetricNameOfAnotherTypeNamesTheClashAndBuildsTheRest(t *testing.T) {
	const clash = "tender_management_company_records_idempotency_outcomes_total"
	reg := prometheus.NewRegistry()
	require.NoError(t, reg.Register(prometheus.NewGauge(prometheus.GaugeOpts{Name: clash, Help: "another collector"})))

	m, err := New(reg)

	require.Error(t, err)
	assert.ErrorContains(t, err, clash)
	require.NotNil(t, m)
	m.CatalogCodeMissing("PROCUREMENT")
	m.JobRun("idempotency-prune", port.JobRun{Outcome: port.JobSuccess, Items: map[string]int{"deleted": 2}, At: time.Unix(1_800_000_000, 0)})
	assert.InDelta(t, 1, testutil.ToFloat64(m.catalogMissing.WithLabelValues("PROCUREMENT")), 0)
	assert.InDelta(t, 2, testutil.ToFloat64(m.jobItems.WithLabelValues("deleted")), 0)
}

func TestOnlyASuccessfulRunAdvancesTheLastSuccess(t *testing.T) {
	m, err := New(prometheus.NewRegistry())
	require.NoError(t, err)
	first, later := time.Unix(1_800_000_000, 0), time.Unix(1_800_003_600, 0)

	m.JobRun("idempotency-prune", port.JobRun{Outcome: port.JobSuccess, At: first})
	m.JobRun("idempotency-prune", port.JobRun{Outcome: port.JobFailure, At: later})

	assert.InDelta(t, float64(first.Unix()), testutil.ToFloat64(m.lastSuccess.WithLabelValues()), 0)

	m.JobRun("idempotency-prune", port.JobRun{Outcome: port.JobSuccess, At: later})

	assert.InDelta(t, float64(later.Unix()), testutil.ToFloat64(m.lastSuccess.WithLabelValues()), 0)
}

func TestPushGroupsByCronJobWithPostSemantics(t *testing.T) {
	var method, path, body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	reg := prometheus.NewRegistry()
	m, err := New(reg)
	require.NoError(t, err)
	m.JobRun("outbox-prune", port.JobRun{Outcome: port.JobSuccess, At: time.Now(), Interval: 24 * time.Hour, StaleAfter: 48 * time.Hour})

	require.NoError(t, Push(context.Background(), srv.URL, "outbox-prune", reg))

	assert.Equal(t, http.MethodPost, method, "POST keeps the series a failed run leaves unset")
	assert.Equal(t, "/metrics/job/company-records-jobs/cronjob/outbox-prune", path)
	assert.NotEmpty(t, body)
}
