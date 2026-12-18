//go:build e2e

package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	binaryDeadline = 3 * time.Minute
	readyDeadline  = time.Minute
	stopDeadline   = 30 * time.Second
	pollEvery      = 200 * time.Millisecond
)

// writeSecrets writes the secret files the binaries name through *_FILE variables, one login per pool, over a direct
// connection to PostgreSQL.
func writeSecrets() error {
	e2eSuite.secrets = filepath.Join(e2eSuite.dir, "secrets")
	if err := os.MkdirAll(e2eSuite.secrets, 0o700); err != nil {
		return err
	}
	dsn := func(role string) string {
		return fmt.Sprintf("postgres://%s:%s@%s:%s/company_records?sslmode=disable", role, rolePasswd, e2eSuite.pgHost, e2eSuite.pgPort)
	}
	files := map[string]string{
		"database_url":           dsn("cr_app"),
		"relay_database_url":     dsn("cr_relay"),
		"audit_database_url":     dsn("cr_audit_drainer"),
		"job_database_url":       dsn("cr_job"),
		"migration_database_url": e2eSuite.adminDSN,
		"openbao_token":          baoToken,
	}
	for name, value := range files {
		if err := os.WriteFile(filepath.Join(e2eSuite.secrets, name), []byte(value), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// baseEnv is the environment every binary starts with. A test overrides what it needs and adds the ports.
func baseEnv() map[string]string {
	secret := func(name string) string { return filepath.Join(e2eSuite.secrets, name) }
	return map[string]string{
		"APP_ENV":                          "local",
		"SERVICE_NAME":                     "company-records",
		"LOG_LEVEL":                        "info",
		"OTEL_EXPORTER_OTLP_ENDPOINT":      "http://127.0.0.1:1",
		"OTEL_TRACES_SAMPLER_ARG":          "0",
		"DATABASE_URL_FILE":                secret("database_url"),
		"OUTBOX_RELAY_DATABASE_URL_FILE":   secret("relay_database_url"),
		"AUDIT_DATABASE_URL_FILE":          secret("audit_database_url"),
		"JOB_DATABASE_URL_FILE":            secret("job_database_url"),
		"MIGRATION_DATABASE_URL_FILE":      secret("migration_database_url"),
		"PG_BOUNCER_MODE":                  "false",
		"COMPANY_RECORDS_EVENTS_TOPIC_ARN": "arn:aws:sns:" + region + ":" + account + ":companyrecords-events",
		"SCHEMA_REGISTRY_NAME":             "companyrecords-events",
		"AWS_REGION":                       region,
		"AWS_ACCESS_KEY_ID":                "test",
		"AWS_SECRET_ACCESS_KEY":            "test",
		"AWS_ENDPOINT_URL":                 e2eSuite.floci,
		"OPENBAO_ADDR":                     e2eSuite.bao,
		"OPENBAO_AUTH_ROLE":                "company-records",
		"OPENBAO_TOKEN_FILE":               secret("openbao_token"),
		"TRANSIT_MOUNT":                    "transit",
		"TRANSIT_ERASURE_KEY_TEMPLATE":     "tender-erasure-{tenant_id}",
		"TENDER_BASE_URL":                  e2eSuite.peers.url + "/tender",
		"CATALOG_BASE_URL":                 e2eSuite.peers.url + "/catalog",
		"AUDIT_LOG_BASE_URL":               e2eSuite.peers.url,
		"AUDIT_DELIVERY_USE_BATCH":         "false",
		"CALLER_GATEWAY":                   "cluster.local/ns/gateway/sa/envoy-gateway",
		"CALLER_TENDER_SERVICE":            "cluster.local/ns/tender-app/sa/tender-service",
		"CALLER_TENDER_DEPARTURE":          "cluster.local/ns/tender-app/sa/tender-departure",
		"CALLER_METRICS_SCRAPER":           "cluster.local/ns/monitoring/sa/prometheus",
	}
}

func environ(env map[string]string) []string {
	out := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	slices.Sort(out)
	return out
}

// runBinary runs one of the built binaries to completion and answers its exit code and output.
func runBinary(ctx context.Context, name string, env map[string]string, args []string) (int, string) {
	ctx, cancel := context.WithTimeout(ctx, binaryDeadline)
	defer cancel()
	cmd := exec.CommandContext(ctx, e2eSuite.bins[name], args...)
	cmd.Env = environ(env)
	out, err := cmd.CombinedOutput()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), string(out)
		}
		return -1, string(out) + err.Error()
	}
	return 0, string(out)
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// process is a binary running in the background. Its exit is reported once on done, and the test's cleanup joins it.
type process struct {
	cmd  *exec.Cmd
	out  *syncBuffer
	done chan int
}

func startProcess(t *testing.T, name string, env map[string]string, args ...string) *process {
	t.Helper()
	p := &process{out: &syncBuffer{}, done: make(chan int, 1)}
	p.cmd = exec.Command(e2eSuite.bins[name], args...)
	p.cmd.Env = environ(env)
	p.cmd.Stdout, p.cmd.Stderr = p.out, p.out
	require.NoError(t, p.cmd.Start())
	exited := make(chan struct{})
	go func() {
		_ = p.cmd.Wait()
		p.done <- p.cmd.ProcessState.ExitCode()
		close(exited)
	}()
	t.Cleanup(func() {
		_ = p.cmd.Process.Kill()
		<-exited
	})
	return p
}

// exit waits for the process to end and answers its exit code, within the deadline.
func (p *process) exit(t *testing.T, within time.Duration) int {
	t.Helper()
	select {
	case code := <-p.done:
		p.done <- code
		return code
	case <-time.After(within):
		t.Fatalf("the process did not exit within %s\n%s", within, p.out.String())
		return -1
	}
}

// terminate sends SIGTERM, as the platform does, and answers the exit code.
func (p *process) terminate(t *testing.T) int {
	t.Helper()
	require.NoError(t, p.cmd.Process.Signal(syscall.SIGTERM))
	return p.exit(t, stopDeadline)
}

// freePort answers a port nothing listens on at the moment.
func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = l.Close() }()
	_, port, err := net.SplitHostPort(l.Addr().String())
	require.NoError(t, err)
	return port
}

var httpClient = &http.Client{Timeout: 10 * time.Second}

func get(t *testing.T, url string) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	require.NoError(t, err)
	resp, err := httpClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, resp.Header, body
}

// waitReady polls /readyz until it answers 200, the process exits or the deadline passes.
func waitReady(t *testing.T, p *process, base string) {
	t.Helper()
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	deadline := time.After(readyDeadline)
	for {
		select {
		case code := <-p.done:
			t.Fatalf("the server exited with %d before it was ready\n%s", code, p.out.String())
		case <-deadline:
			t.Fatalf("the server was not ready within %s\n%s", readyDeadline, p.out.String())
		case <-tick.C:
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/readyz", nil)
			require.NoError(t, err)
			resp, err := httpClient.Do(req)
			if err != nil {
				continue
			}
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
	}
}

// bao writes a value to the key service's HTTP API as the root token.
func bao(ctx context.Context, path string, body map[string]any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e2eSuite.bao+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("X-Vault-Token", baoToken)
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("POST %s: %d %s", path, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}
