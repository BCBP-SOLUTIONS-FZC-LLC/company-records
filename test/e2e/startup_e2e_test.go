//go:build e2e

package e2e_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func serverEnv(t *testing.T) (env map[string]string, base, metrics string) {
	t.Helper()
	httpPort, metricsPort := freePort(t), freePort(t)
	env = baseEnv()
	env["HTTP_PORT"], env["METRICS_PORT"] = httpPort, metricsPort
	return env, "http://127.0.0.1:" + httpPort, "http://127.0.0.1:" + metricsPort
}

func TestServerAnswersProbesAndStopsOnTerm(t *testing.T) {
	env, base, metrics := serverEnv(t)
	p := startProcess(t, "server", env)
	waitReady(t, p, base)

	status, _, body := get(t, base+"/healthz")
	assert.Equal(t, 200, status)
	assert.JSONEq(t, `{"status":"ok"}`, string(body))

	status, _, body = get(t, base+"/readyz")
	require.Equal(t, 200, status, string(body))
	var ready struct {
		Status string            `json:"status"`
		Checks map[string]string `json:"checks"`
		Info   map[string]string `json:"info"`
	}
	require.NoError(t, json.Unmarshal(body, &ready))
	assert.Equal(t, "ready", ready.Status)
	assert.Equal(t, "ok", ready.Checks["database"])
	assert.Equal(t, map[string]string{"openbao": "ok", "encryption": "ok", "catalog": "ok", "tender": "ok"}, ready.Info)

	status, header, body := get(t, base+"/no-such-route")
	assert.Equal(t, 404, status)
	assert.Contains(t, header.Get("Content-Type"), "application/problem+json")
	assert.Contains(t, string(body), "ROUTE_NOT_FOUND")

	status, _, body = get(t, metrics+"/metrics")
	assert.Equal(t, 200, status)
	assert.Contains(t, string(body), "go_gc_duration_seconds")

	assert.Equal(t, 0, p.terminate(t), p.out.String())
}

func TestServerRefusesToStartBehindTheRestoreEpoch(t *testing.T) {
	require.NoError(t, bao(t.Context(), "/v1/secret/data/company-records/e2e-epoch-ahead", map[string]any{"data": map[string]any{"epoch": 99}}))
	env, _, _ := serverEnv(t)
	env["OPENBAO_EPOCH_KV_PATH"] = "company-records/e2e-epoch-ahead"
	p := startProcess(t, "server", env)

	code := p.exit(t, readyDeadline)
	assert.NotEqual(t, 0, code)
	assert.Contains(t, p.out.String(), "restore epoch")
}
