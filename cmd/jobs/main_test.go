package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-encryption/pkg/enctest"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/cmd/internal/boot"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

func jobsEnv(t *testing.T) map[string]string {
	t.Helper()
	t.Setenv("OTEL_EXPORTER_OTLP_TIMEOUT", "100")
	return map[string]string{
		"APP_ENV":                        "dev",
		"OTEL_EXPORTER_OTLP_ENDPOINT":    "http://127.0.0.1:1",
		"JOB_DATABASE_URL_FILE":          "/nonexistent/job",
		"OUTBOX_RELAY_DATABASE_URL_FILE": "/nonexistent/relay",
	}
}

func TestRunRefusesAMissingOrUnknownJob(t *testing.T) {
	var stderr bytes.Buffer

	src := config.MapSource(jobsEnv(t))
	assert.Equal(t, exitUsage, run(nil, src, &stderr))
	assert.Equal(t, exitUsage, run([]string{"nope"}, src, &stderr))
	assert.Equal(t, exitUsage, run([]string{"outbox-prune", "extra"}, src, &stderr))
	assert.Contains(t, stderr.String(), "idempotency-prune")
}

func TestRunRefusesAnIncompleteConfiguration(t *testing.T) {
	var stderr bytes.Buffer

	code := run([]string{"outbox-prune"}, config.MapSource(map[string]string{}), &stderr)

	assert.Equal(t, exitFailed, code)
	assert.Contains(t, stderr.String(), "JOB_DATABASE_URL_FILE")
}

func TestARunThatCannotOpenItsPoolFails(t *testing.T) {
	src := config.MapSource(jobsEnv(t))
	for name := range jobs {
		assert.Equal(t, exitFailed, run([]string{name}, src, &bytes.Buffer{}), name)
	}
}

func TestContactRehashNeedsTheKeyServiceSettings(t *testing.T) {
	var stderr bytes.Buffer
	cfg, log, ok := boot.Start(config.Jobs, config.MapSource(jobsEnv(t)), &stderr)
	require.True(t, ok, stderr.String())

	_, err := contactRehash(context.Background(), cfg, log, port.NopMetrics{})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "OPENBAO_ADDR")
}

func TestContactRehashBuildsTheKeyServiceBeforeItOpensItsPool(t *testing.T) {
	fake := enctest.NewTransit(t)
	fake.AllowStaticToken("static", "company-records")
	token := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(token, []byte("static"), 0o600))
	env := jobsEnv(t)
	env["APP_ENV"] = "local"
	env["OPENBAO_ADDR"] = fake.URL()
	env["OPENBAO_CA_FILE"] = fake.CAFile()
	env["OPENBAO_TOKEN_FILE"] = token
	env["TRANSIT_MOUNT"] = fake.Mount()
	env["TRANSIT_ERASURE_KEY_TEMPLATE"] = "tender-erasure-{tenant_id}"
	var stderr bytes.Buffer
	cfg, log, ok := boot.Start(config.Jobs, config.MapSource(env), &stderr)
	require.True(t, ok, stderr.String())

	_, err := contactRehash(context.Background(), cfg, log, port.NopMetrics{})

	require.Error(t, err)
	assert.NotContains(t, err.Error(), "OPENBAO_ADDR", "the key service was built and the job went on to the database")
	assert.NotContains(t, err.Error(), "key service")
}

func TestContactRehashRefusesAKeyServiceTheLibraryRejects(t *testing.T) {
	var stderr bytes.Buffer
	env := jobsEnv(t)
	env["OPENBAO_ADDR"] = "https://openbao:8200"
	env["TRANSIT_MOUNT"] = "transit"
	env["TRANSIT_ERASURE_KEY_TEMPLATE"] = "tender-erasure-{tenant_id}"
	cfg, log, ok := boot.Start(config.Jobs, config.MapSource(env), &stderr)
	require.True(t, ok, stderr.String())
	cfg.Transit.Encryption.Mount = ""

	_, err := contactRehash(context.Background(), cfg, log, port.NopMetrics{})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "key service")
}

func TestAFailedRunStillPushesItsMetrics(t *testing.T) {
	env := jobsEnv(t)
	env["PROMETHEUS_PUSHGATEWAY_URL"] = "http://127.0.0.1:1"

	assert.Equal(t, exitFailed, run([]string{"idempotency-prune"}, config.MapSource(env), &bytes.Buffer{}))
}

func TestRefusingPublisherPublishesNothing(t *testing.T) {
	p := refusingPublisher{}

	assert.ErrorIs(t, p.Publish(context.Background(), events.Envelope[json.RawMessage]{}), errNotARelay)
	assert.ErrorIs(t, p.PublishBatch(context.Background(), nil), errNotARelay)
}

func TestSystemClockIsTheHostClock(t *testing.T) {
	before := time.Now()
	got := systemClock{}.Now()

	assert.False(t, got.Before(before))
}
