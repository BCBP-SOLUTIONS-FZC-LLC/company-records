package main

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/cmd/internal/boot"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/config"
)

func apiEnv() map[string]string {
	return map[string]string{
		"APP_ENV":                          "dev",
		"OTEL_EXPORTER_OTLP_ENDPOINT":      "http://127.0.0.1:1",
		"DATABASE_URL_FILE":                "/nonexistent/app",
		"OUTBOX_RELAY_DATABASE_URL_FILE":   "/nonexistent/relay",
		"AUDIT_DATABASE_URL_FILE":          "/nonexistent/audit",
		"COMPANY_RECORDS_EVENTS_TOPIC_ARN": "arn:aws:sns:eu-west-1:1:companyrecords-events",
		"AWS_REGION":                       "eu-west-1",
		"AWS_ENDPOINT_URL":                 "http://127.0.0.1:1",
		"OPENBAO_ADDR":                     "http://127.0.0.1:1",
		"TRANSIT_MOUNT":                    "transit",
		"TRANSIT_ERASURE_KEY_TEMPLATE":     "tender-erasure-{tenant_id}",
		"TENDER_BASE_URL":                  "http://127.0.0.1:1",
		"CATALOG_BASE_URL":                 "http://127.0.0.1:1",
		"CALLER_GATEWAY":                   "gateway",
		"CALLER_TENDER_SERVICE":            "tender-app/tender-service",
		"CALLER_TENDER_DEPARTURE":          "tender-app/tender-departure",
		"CALLER_METRICS_SCRAPER":           "monitoring/scraper",
	}
}

// briefFlush shortens the tracer's export timeout: the collector at 127.0.0.1:1 never answers.
func briefFlush(t *testing.T) {
	t.Helper()
	t.Setenv("OTEL_EXPORTER_OTLP_TIMEOUT", "100")
}

func TestRunRefusesAnIncompleteConfiguration(t *testing.T) {
	var stderr bytes.Buffer

	code := run(config.MapSource(map[string]string{}), &stderr, make(chan struct{}))

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr.String(), "DATABASE_URL_FILE")
}

func TestRunStopsWhenAPoolCannotBeOpened(t *testing.T) {
	briefFlush(t)
	code := run(config.MapSource(apiEnv()), &bytes.Buffer{}, make(chan struct{}))

	assert.Equal(t, 1, code, "an unreadable database secret stops the start")
}

func TestBuildNamesTheFailedPool(t *testing.T) {
	briefFlush(t)
	cfg, log, ok := boot.Start(config.API, config.MapSource(apiEnv()), &bytes.Buffer{})
	assert.True(t, ok)

	_, err := build(context.Background(), cfg, log)

	assert.ErrorContains(t, err, "app pool")
}
