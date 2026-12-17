package boot

import (
	"bytes"
	"errors"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
