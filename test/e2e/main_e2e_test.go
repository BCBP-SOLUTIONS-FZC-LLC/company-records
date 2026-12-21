//go:build e2e

// Package e2e_test is the end-to-end suite: the real server, jobs and migrate binaries of cmd/, built once and run as
// child processes against PostgreSQL, OpenBao and Floci in containers, with the HTTP peers an httptest fake.
package e2e_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcexec "github.com/testcontainers/testcontainers-go/exec"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	region     = "ap-south-1"
	account    = "000000000000"
	baoToken   = "e2e-root-token"
	rolePasswd = "e2e-only"
)

// e2eSuite is what TestMain starts once for every test of the package.
var e2eSuite struct {
	repo     string
	dir      string
	bins     map[string]string
	secrets  string
	pgHost   string
	pgPort   string
	adminDSN string
	bao      string
	floci    string
	peers    *fakePeers
}

func TestMain(m *testing.M) {
	os.Exit(runMain(m))
}

func runMain(m *testing.M) int {
	ctx := context.Background()
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e: repository root:", err)
		return 1
	}
	dir, err := os.MkdirTemp("", "company-records-e2e-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e: temp dir:", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	e2eSuite.repo, e2eSuite.dir = repo, dir

	var containers []testcontainers.Container
	defer func() {
		for _, c := range containers {
			_ = testcontainers.TerminateContainer(c)
		}
	}()
	keep := func(c testcontainers.Container, err error) error {
		if c != nil {
			containers = append(containers, c)
		}
		return err
	}

	steps := []struct {
		name string
		run  func() error
	}{
		{"build the binaries", func() error { return buildBinaries(ctx) }},
		{"start PostgreSQL", func() error { c, err := startPostgres(ctx); return keep(c, err) }},
		{"start OpenBao", func() error { c, err := startOpenBao(ctx); return keep(c, err) }},
		{"start Floci", func() error { c, err := startFloci(ctx); return keep(c, err) }},
		{"start the peers", func() error { e2eSuite.peers = startPeers(); return nil }},
	}
	for _, s := range steps {
		if err := s.run(); err != nil {
			fmt.Fprintf(os.Stderr, "e2e: %s: %v\n", s.name, err)
			return 1
		}
	}
	defer e2eSuite.peers.close()

	if err := writeSecrets(); err != nil {
		fmt.Fprintln(os.Stderr, "e2e: secret files:", err)
		return 1
	}
	if code, out := runBinary(ctx, "migrate", baseEnv(), nil); code != 0 {
		fmt.Fprintf(os.Stderr, "e2e: first migration: exit %d\n%s\n", code, out)
		return 1
	}
	if err := setRolePasswords(ctx, containers[0]); err != nil {
		fmt.Fprintln(os.Stderr, "e2e: role passwords:", err)
		return 1
	}
	return m.Run()
}

func buildBinaries(ctx context.Context) error {
	e2eSuite.bins = map[string]string{}
	for _, name := range []string{"server", "jobs", "migrate"} {
		out := filepath.Join(e2eSuite.dir, name)
		cmd := exec.CommandContext(ctx, "go", "build", "-o", out, "./cmd/"+name)
		cmd.Dir = e2eSuite.repo
		if b, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("go build ./cmd/%s: %w\n%s", name, err, b)
		}
		e2eSuite.bins[name] = out
	}
	return nil
}

func startPostgres(ctx context.Context) (testcontainers.Container, error) {
	c, err := tcpostgres.Run(ctx, "postgres:19.0-alpine@sha256:cac45fb483caee3668946088a1c0532db89d5285c28dbfeac889b4068296e06f",
		tcpostgres.WithDatabase("company_records"),
		tcpostgres.WithUsername("postgres"),
		tcpostgres.WithPassword("postgres"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").WithOccurrence(2).WithStartupTimeout(3*time.Minute)),
	)
	if err != nil {
		return c, err
	}
	if e2eSuite.pgHost, err = c.Host(ctx); err != nil {
		return c, err
	}
	port, err := c.MappedPort(ctx, "5432/tcp")
	if err != nil {
		return c, err
	}
	e2eSuite.pgPort = port.Port()
	e2eSuite.adminDSN = fmt.Sprintf("postgres://postgres:postgres@%s:%s/company_records?sslmode=disable", e2eSuite.pgHost, e2eSuite.pgPort)
	return c, nil
}

// setRolePasswords gives the login roles the migration created without a password the one the secret files hold.
func setRolePasswords(ctx context.Context, pg testcontainers.Container) error {
	for _, role := range []string{"cr_app", "cr_relay", "cr_audit_drainer", "cr_job"} {
		code, _, err := pg.Exec(ctx, []string{"psql", "-U", "postgres", "-d", "company_records", "-v", "ON_ERROR_STOP=1",
			"-c", fmt.Sprintf("ALTER ROLE %s PASSWORD '%s'", role, rolePasswd)}, tcexec.Multiplexed())
		if err != nil || code != 0 {
			return fmt.Errorf("alter role %s: exit %d: %v", role, code, err)
		}
	}
	return nil
}

func startOpenBao(ctx context.Context) (testcontainers.Container, error) {
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "openbao/openbao:2.4.1@sha256:597f62847dd382382056a1d6704d50465908c2040038c4611832a23269a67112",
			ExposedPorts: []string{"8200/tcp"},
			Cmd:          []string{"server", "-dev", "-dev-root-token-id=" + baoToken, "-dev-listen-address=0.0.0.0:8200"},
			CapAdd:       []string{"IPC_LOCK"},
			WaitingFor:   wait.ForHTTP("/v1/sys/health").WithPort("8200/tcp").WithStartupTimeout(2 * time.Minute),
		},
		Started: true,
	})
	if err != nil {
		return c, err
	}
	if e2eSuite.bao, err = c.PortEndpoint(ctx, "8200/tcp", "http"); err != nil {
		return c, err
	}
	if err := bao(ctx, "/v1/sys/mounts/transit", map[string]any{"type": "transit"}); err != nil {
		return c, err
	}
	return c, bao(ctx, "/v1/secret/data/company-records/restore-epoch", map[string]any{"data": map[string]any{"epoch": 1}})
}

// startFloci runs Floci with the repository's own init script, which creates the companyrecords-events topic and
// registers the event schemas the relay looks up at start.
func startFloci(ctx context.Context) (testcontainers.Container, error) {
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "floci/floci:2.1.0-compat@sha256:bb98b11f837bdacdda21ce6635a0773509e50aa471c35be9332a9efef502127c",
			ExposedPorts: []string{"4566/tcp"},
			Env: map[string]string{
				"FLOCI_DEFAULT_REGION": region, "FLOCI_DEFAULT_ACCOUNT_ID": account, "FLOCI_INIT_HOOKS_TIMEOUT_SECONDS": "90",
			},
			HostConfigModifier: func(hc *container.HostConfig) {
				hc.Binds = append(hc.Binds,
					filepath.Join(e2eSuite.repo, "scripts", "init-floci.sh")+":/etc/floci/init/ready.d/init-floci.sh:ro",
					e2eSuite.repo+":/workspace:ro")
			},
			WaitingFor: wait.ForExec([]string{"aws", "--region", region, "sqs", "get-queue-url", "--queue-name", "floci-init-done"}).
				WithStartupTimeout(4 * time.Minute),
		},
		Started: true,
	})
	if err != nil {
		return c, err
	}
	e2eSuite.floci, err = c.PortEndpoint(ctx, "4566/tcp", "http")
	return c, err
}

func TestMigrateIsIdempotent(t *testing.T) {
	code, out := runBinary(t.Context(), "migrate", baseEnv(), nil)
	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "migrations applied")
}
