package boot

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-encryption/pkg/enctest"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-encryption/pkg/keys"
	enctransit "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-encryption/pkg/transit"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/obsregistry"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

func migrateSource() config.Source {
	return config.MapSource(map[string]string{"APP_ENV": "dev", "MIGRATION_DATABASE_URL_FILE": "/m"})
}

func TestStartNamesMissingVariables(t *testing.T) {
	var stderr bytes.Buffer

	_, _, ok := Start(config.API, config.MapSource(map[string]string{}), &stderr)

	assert.False(t, ok)
	assert.Contains(t, stderr.String(), "company-records api")
	assert.Contains(t, stderr.String(), "APP_ENV")
}

func TestStartLoadsTheConfiguration(t *testing.T) {
	cfg, log, ok := Start(config.Migrate, migrateSource(), &bytes.Buffer{})

	require.True(t, ok)
	assert.NotNil(t, log)
	assert.Equal(t, "dev", cfg.Process.AppEnv)
}

func TestStartReportsALoggerFailure(t *testing.T) {
	orig := newLogger
	t.Cleanup(func() { newLogger = orig })
	newLogger = func(string) (port.Logger, error) { return nil, errors.New("no sink") }
	var stderr bytes.Buffer

	_, _, ok := Start(config.Migrate, migrateSource(), &stderr)

	assert.False(t, ok)
	assert.Contains(t, stderr.String(), "no sink")
}

func TestGinConfigCarriesTheIdentity(t *testing.T) {
	cfg := &config.Config{Process: config.Process{
		AppEnv: "staging", ServiceName: "company-records", ObservabilityDomain: "tender_management",
		OTLPEndpoint: "otel:4317", TraceSampleRatio: 0.1,
	}}

	g := GinConfig(cfg, nil)

	assert.Equal(t, "company-records", g.ServiceName)
	assert.Equal(t, "tender_management", g.Domain)
	assert.Equal(t, "staging", g.Environment)
	assert.Equal(t, "otel:4317", g.Tracing.Endpoint)
	assert.InDelta(t, 0.1, *g.Tracing.SampleRatio, 0)
}

func TestNewServerBoundsReadsAndIdleConnections(t *testing.T) {
	srv := NewServer(8080, nil)

	assert.Equal(t, ":8080", srv.Addr)
	assert.Equal(t, 5*time.Second, srv.ReadHeaderTimeout)
	assert.Equal(t, 30*time.Second, srv.ReadTimeout, "a body is at most 1 MiB of JSON")
	assert.Equal(t, 60*time.Second, srv.IdleTimeout)
	assert.NotZero(t, srv.WriteTimeout)
}

func TestSignalStopClosesOnTerminate(t *testing.T) {
	stop := SignalStop()

	require.NoError(t, syscall.Kill(syscall.Getpid(), syscall.SIGTERM))

	select {
	case <-stop:
	case <-time.After(30 * time.Second):
		t.Fatal("SIGTERM did not close the stop channel")
	}
}

func TestTelemetryBuildsTheServiceMetrics(t *testing.T) {
	cfg := &config.Config{
		Workload: config.API,
		Process:  config.Process{ServiceName: "company-records", ObservabilityDomain: "tender_management", AppEnv: "dev"},
	}
	log, err := newLogger("dev")
	require.NoError(t, err)

	m, flush, err := Telemetry(cfg, log)
	require.NoError(t, err)
	t.Cleanup(flush)

	m.SecurityEvent("tenancy_violation")
	m.PeerUnmapped("tender", "X")
	m.DecryptFailure("key_missing")
	m.CatalogCodeMissing("TENDER_BD")
	m.DocumentCheckRefusal("not_found")
	m.ContactHashStale(1)
	m.IdempotencyOutcome("new")
}

type warnLog struct {
	port.Logger
	warned []string
}

func (l *warnLog) Warn(msg string, _ map[string]any) { l.warned = append(l.warned, msg) }

func telemetryConfig() *config.Config {
	return &config.Config{
		Workload: config.API,
		Process:  config.Process{ServiceName: "company-records", ObservabilityDomain: "tender_management", AppEnv: "dev"},
	}
}

func TestTelemetryWhenTracingFailsToStartNamesTheStepAndBuildsNothing(t *testing.T) {
	log, err := newLogger("dev")
	require.NoError(t, err)
	cfg := telemetryConfig()
	cfg.Process.ServiceName = ""

	m, flush, err := Telemetry(cfg, log)

	require.Error(t, err)
	assert.ErrorContains(t, err, "tracing: ")
	assert.Nil(t, m)
	assert.Nil(t, flush)
}

func TestTelemetryBuiltTwiceSharesTheLibraryCollectorsWithoutAWarning(t *testing.T) {
	log, err := newLogger("dev")
	require.NoError(t, err)
	_, first, err := Telemetry(telemetryConfig(), log)
	require.NoError(t, err)
	t.Cleanup(first)
	rec := &warnLog{Logger: log}

	m, second, err := Telemetry(telemetryConfig(), rec)

	require.NoError(t, err)
	t.Cleanup(second)
	assert.NotNil(t, m)
	assert.Empty(t, rec.warned)
}

func TestTelemetryRegistersTheEncryptionLibraryMetrics(t *testing.T) {
	cfg := &config.Config{
		Workload: config.API,
		Process:  config.Process{ServiceName: "company-records", ObservabilityDomain: "tender_management", AppEnv: "dev"},
	}
	log, err := newLogger("dev")
	require.NoError(t, err)

	_, flush, err := Telemetry(cfg, log)
	require.NoError(t, err)
	t.Cleanup(flush)

	fake := enctest.NewTransit(t)
	tenant := uuid.New()
	fake.CreateKey("tender-erasure-"+tenant.String(), true)
	token := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(token, []byte("static"), 0o600))
	fake.AllowStaticToken("static", "company-records")
	client, err := enctransit.New(enctransit.Config{
		Addr: fake.URL(), Mount: fake.Mount(), TokenFile: token, Environment: "local", HTTPClient: fake.HTTPClient(),
		KeyTemplates: map[keys.Purpose]string{keys.PurposeRecords: "tender-erasure-{tenant_id}"}, Timeout: 5 * time.Second,
	})
	require.NoError(t, err)
	_, err = client.LatestVersion(t.Context(), tenant)
	require.NoError(t, err)

	families, err := gincommon.MetricsGatherer().Gather()
	require.NoError(t, err)
	var names []string
	var dependencies []string
	for _, f := range families {
		names = append(names, f.GetName())
		if f.GetName() != "platform_dependency_request_seconds" {
			continue
		}
		for _, s := range f.GetMetric() {
			for _, l := range s.GetLabel() {
				if l.GetName() == "dependency" {
					dependencies = append(dependencies, l.GetValue())
				}
			}
		}
	}
	assert.Contains(t, names, "platform_encryption_operations_total", "a library call is counted once Telemetry registered its collectors")
	assert.Contains(t, dependencies, "openbao", "the library's calls are on the shared request metric")
}

// TestStandard_LibrariesShareRegistryCollectors scrapes the registry that Telemetry builds, with every service
// collector set, and checks it against the Platform Observability Registry. make metrics-lint runs it with
// METRICS_SCRAPE_OUT and lints the scrape (LLD §7.4).
func TestStandard_LibrariesShareRegistryCollectors(t *testing.T) {
	cfg := &config.Config{
		Workload: config.API,
		Process:  config.Process{ServiceName: "company-records", ObservabilityDomain: "tender_management", AppEnv: "dev"},
	}
	log, err := newLogger("dev")
	require.NoError(t, err)
	m, flush, err := Telemetry(cfg, log)
	require.NoError(t, err)
	t.Cleanup(flush)
	m.SecurityEvent("tenancy_violation")
	m.PeerUnmapped("tender", "X")
	m.DecryptFailure("key_missing")
	m.CatalogCodeMissing("TENDER_BD")
	m.DocumentCheckRefusal("not_found")
	m.ContactHashStale(1)
	m.IdempotencyOutcome("new")
	m.JobRun("idempotency-prune", port.JobRun{
		Outcome: port.JobSuccess, Items: map[string]int{"done": 1}, At: time.Unix(1_700_000_000, 0),
		Interval: time.Hour, StaleAfter: 3 * time.Hour,
	})

	rep, err := obsregistry.Validate(gincommon.MetricsGatherer(), obsregistry.Options{})
	require.NoError(t, err)
	assert.Empty(t, rep.Errors(), "the scrape conforms to the Platform Observability Registry")

	if out := os.Getenv("METRICS_SCRAPE_OUT"); out != "" {
		scrape := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil)
		req.Header.Set("Accept", "text/plain")
		gincommon.MetricsHandler().ServeHTTP(scrape, req)
		require.NoError(t, os.WriteFile(out, scrape.Body.Bytes(), 0o600))
	}
}
