package main

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/stretchr/testify/assert"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/config"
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
