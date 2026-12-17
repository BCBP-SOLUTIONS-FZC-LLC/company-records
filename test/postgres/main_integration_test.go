//go:build integration

// Package postgres_test is the database suite of LLD §3.11 and §6.1: the migrations, forced row-level security, the
// triggers, the role privileges, the claim functions and the pools' role check, against PostgreSQL 19.
package postgres_test

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/db/migrations"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
)

const image = "postgres:19.0-alpine@sha256:cac45fb483caee3668946088a1c0532db89d5285c28dbfeac889b4068296e06f"

const rolePassword = "test-only"

// roleBypass is a login role that bypasses row-level security, for the role check's refusal of one.
const roleBypass = "cr_test_bypass"

var suite struct {
	container *tcpostgres.PostgresContainer
	adminDSN  string
	host      string
	port      string
}

func TestMain(m *testing.M) {
	os.Exit(runMain(m))
}

func runMain(m *testing.M) int {
	ctx := context.Background()
	c, err := tcpostgres.Run(ctx, image,
		tcpostgres.WithDatabase("company_records"),
		tcpostgres.WithUsername("postgres"),
		tcpostgres.WithPassword("postgres"),
		// Every test holds a few connections until it ends, and the backends of a closed connection leave after the
		// next test has started, so the default of 100 runs out under -race.
		testcontainers.WithCmd("postgres", "-c", "max_connections=500"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").WithOccurrence(2).WithStartupTimeout(3*time.Minute)),
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "start postgres: %v\n", err)
		return 1
	}
	defer func() { _ = testcontainers.TerminateContainer(c) }()
	suite.container = c
	suite.adminDSN, err = c.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		fmt.Fprintf(os.Stderr, "dsn: %v\n", err)
		return 1
	}
	u, _ := url.Parse(suite.adminDSN)
	suite.host, suite.port = u.Hostname(), u.Port()

	if err := postgres.Migrate(ctx, suite.adminDSN, migrations.FS, nopLog{}); err != nil {
		fmt.Fprintf(os.Stderr, "migrate: %v\n", err)
		return 1
	}
	if err := setPasswords(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "role passwords: %v\n", err)
		return 1
	}
	return m.Run()
}

func setPasswords(ctx context.Context) error {
	conn, err := pgx.Connect(ctx, suite.adminDSN)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	for _, r := range []string{postgres.RoleApp, postgres.RoleRelay, postgres.RoleDrainer, postgres.RoleJob, "cr_operator"} {
		if _, err := conn.Exec(ctx, fmt.Sprintf("ALTER ROLE %s PASSWORD '%s'", r, rolePassword)); err != nil {
			return err
		}
	}
	_, err = conn.Exec(ctx, fmt.Sprintf("CREATE ROLE %s LOGIN BYPASSRLS PASSWORD '%s'", roleBypass, rolePassword))
	return err
}

func roleDSN(role string) string {
	return fmt.Sprintf("postgres://%s:%s@%s:%s/company_records?sslmode=disable", role, rolePassword, suite.host, suite.port)
}

func admin(t *testing.T) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), suite.adminDSN)
	if err != nil {
		t.Fatalf("admin connection: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

type nopLog struct{}

func (nopLog) Debug(string, map[string]any) {}
func (nopLog) Info(string, map[string]any)  {}
func (nopLog) Warn(string, map[string]any)  {}
func (nopLog) Error(string, map[string]any) {}
