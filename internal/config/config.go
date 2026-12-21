// Package config loads the Company Records Service's settings (LLD §8.1) and locates its secrets, which arrive as
// mounted files. Every workload reads the same variables; Load checks only the ones its workload needs.
package config

import (
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"

	auditconfig "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-audit/pkg/config"
	encconfig "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-encryption/pkg/config"
)

type Workload string

const (
	API     Workload = "api"
	Jobs    Workload = "jobs"
	Migrate Workload = "migrate"
)

// EnvLocal is a developer's own stack. The encryption library treats only "local" and "dev-local" as local, which allow
// a plain address and a token file.
const (
	EnvLocal   = "local"
	EnvDev     = "dev"
	EnvStaging = "staging"
	EnvProd    = "prod"
)

// ServiceName is the service's name in metrics, events and the audit source.
const ServiceName = "company-records"

type Config struct {
	Workload Workload
	Process  Process
	Database Database
	Events   Events
	Peers    map[string]Peer
	Transit  Transit
	Callers  Callers
	Audit    auditconfig.Config
	// RestorePoint is the instant the database was restored to, read by the restore repair Job only (LLD §9.1 step 4).
	RestorePoint time.Time
}

type Process struct {
	ServiceName         string
	ObservabilityDomain string
	AppEnv              string
	HTTPPort            int
	MetricsPort         int
	LogLevel            string
	OTLPEndpoint        string
	PushgatewayURL      string
	JobInterval         time.Duration
	JobStaleAfter       time.Duration
	TraceSampleRatio    float64
	ShutdownGrace       time.Duration
	FreshAuthMaxAge     time.Duration
}

func (p Process) IsDev() bool { return p.AppEnv == EnvDev || p.AppEnv == EnvLocal }

type Database struct {
	URLFile          SecretFile
	RelayURLFile     SecretFile
	AuditURLFile     SecretFile
	JobURLFile       SecretFile
	MigrationURLFile SecretFile
	PGBouncerMode    bool
	MaxConns         int32
	RelayMaxConns    int32
	AuditMaxConns    int32
	JobMaxConns      int32
	StatementTimeout time.Duration
	LockTimeout      time.Duration
}

type Events struct {
	TopicARN           string
	Region             string
	EndpointURL        string
	SchemaRegistryName string
	OutboxPollInterval time.Duration
	OutboxPruneAfter   time.Duration
	OutboxMaxAttempts  int64
}

type Peer struct {
	BaseURL string
	Timeout time.Duration
}

// Transit is the key service: the settings of the platform encryption library, the root certificates and the entry
// of the restore epoch (LLD §6.2, §8.1). ProbeTenant is the tenant of the library's readiness probe; none skips its key
// checks.
type Transit struct {
	Encryption   encconfig.Config
	RootCAs      *x509.CertPool
	EpochKVMount string
	EpochKVPath  string
	ProbeTenant  uuid.UUID
}

// Callers are the mesh principals of LLD §6.3.
type Callers struct {
	Gateway         string
	TenderService   string
	TenderDeparture string
	MetricsScraper  string
}

func Load(workload Workload, src Source) (*Config, error) {
	switch workload {
	case API, Jobs, Migrate:
	default:
		return nil, fmt.Errorf("%w: unknown workload %q", ErrInvalid, workload)
	}
	r := &reader{src: src}
	cfg := &Config{Workload: workload}
	cfg.Process = loadProcess(r, workload)
	cfg.Database = loadDatabase(r, workload)
	cfg.Events = loadEvents(r, workload)
	cfg.Peers = loadPeers(r, workload)
	cfg.Transit = loadTransit(r, workload)
	cfg.Callers = loadCallers(r, workload)
	cfg.RestorePoint = loadRestorePoint(r)
	err := r.err()
	// A job writes audit entries and reads Audit Log as the restore repair does (LLD §7.1 item 6).
	if workload == API || workload == Jobs {
		audit, auditErr := auditconfig.FromLookup("", func(name string) (string, bool) {
			v, ok := src(name)
			if name == auditconfig.EnvSourceService && strings.TrimSpace(v) == "" {
				return ServiceName, true
			}
			return v, ok
		})
		cfg.Audit = audit
		err = errors.Join(err, auditErr)
	}
	if err != nil {
		return nil, err
	}
	return cfg, nil
}

// loadRestorePoint reads the restore point the runbook gives the restore repair Job (LLD §9.1 step 4). Another job
// sets none, and the repair command refuses to run without it.
func loadRestorePoint(r *reader) time.Time {
	raw, ok := r.raw("RESTORE_POINT")
	if !ok {
		return time.Time{}
	}
	at, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		r.invalid = append(r.invalid, "RESTORE_POINT (an RFC 3339 time)")
		return time.Time{}
	}
	return at.UTC()
}

func loadProcess(r *reader, w Workload) Process {
	p := Process{
		ServiceName:         r.str("SERVICE_NAME", ServiceName),
		ObservabilityDomain: r.str("OBSERVABILITY_DOMAIN", "tender_management"),
		AppEnv:              r.required("APP_ENV", true),
		HTTPPort:            r.port("HTTP_PORT", 8080),
		MetricsPort:         r.port("METRICS_PORT", 9090),
		LogLevel:            r.str("LOG_LEVEL", "info"),
		OTLPEndpoint:        r.required("OTEL_EXPORTER_OTLP_ENDPOINT", w != Migrate),
		PushgatewayURL:      r.str("PROMETHEUS_PUSHGATEWAY_URL", ""),
		JobInterval:         time.Duration(r.integer("JOB_INTERVAL_SECONDS", 0)) * time.Second,
		JobStaleAfter:       time.Duration(r.integer("JOB_STALE_AFTER_SECONDS", 0)) * time.Second,
		ShutdownGrace:       time.Duration(r.count("SHUTDOWN_GRACE", 25)) * time.Second,
		FreshAuthMaxAge:     time.Duration(r.count("FRESH_AUTH_MAX_AGE_SECONDS", 900)) * time.Second,
	}
	switch p.AppEnv {
	case "", EnvLocal, EnvDev, EnvStaging, EnvProd:
	default:
		r.invalid = append(r.invalid, "APP_ENV (local, dev, staging or prod)")
	}
	switch p.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		r.invalid = append(r.invalid, "LOG_LEVEL (debug, info, warn or error)")
	}
	if p.LogLevel == "debug" && (p.AppEnv == EnvStaging || p.AppEnv == EnvProd) {
		r.invalid = append(r.invalid, "LOG_LEVEL (debug is refused in staging and production)")
	}
	sampleDefault := 0.1
	if p.IsDev() {
		sampleDefault = 1.0
	}
	p.TraceSampleRatio = r.float("OTEL_TRACES_SAMPLER_ARG", sampleDefault)
	if p.TraceSampleRatio > 1 {
		r.invalid = append(r.invalid, "OTEL_TRACES_SAMPLER_ARG (a ratio from 0 to 1)")
	}
	return p
}

func loadDatabase(r *reader, w Workload) Database {
	return Database{
		URLFile:          SecretFile(r.required("DATABASE_URL_FILE", w == API)),
		RelayURLFile:     SecretFile(r.required("OUTBOX_RELAY_DATABASE_URL_FILE", w == API || w == Jobs)),
		AuditURLFile:     SecretFile(r.required("AUDIT_DATABASE_URL_FILE", w == API)),
		JobURLFile:       SecretFile(r.required("JOB_DATABASE_URL_FILE", w == Jobs)),
		MigrationURLFile: SecretFile(r.required("MIGRATION_DATABASE_URL_FILE", w == Migrate)),
		PGBouncerMode:    r.boolean("PG_BOUNCER_MODE", true),
		MaxConns:         r.conns("DB_MAX_CONNS", 20),
		RelayMaxConns:    r.conns("RELAY_DB_MAX_CONNS", 4),
		AuditMaxConns:    r.conns("AUDIT_DB_MAX_CONNS", 4),
		JobMaxConns:      r.conns("JOB_DB_MAX_CONNS", 4),
		StatementTimeout: r.limit("PG_STATEMENT_TIMEOUT", 5*time.Second),
		LockTimeout:      r.limit("PG_LOCK_TIMEOUT", 2*time.Second),
	}
}

func loadEvents(r *reader, w Workload) Events {
	return Events{
		TopicARN:           r.required("COMPANY_RECORDS_EVENTS_TOPIC_ARN", w == API),
		Region:             r.required("AWS_REGION", w == API),
		EndpointURL:        r.str("AWS_ENDPOINT_URL", ""),
		SchemaRegistryName: r.str("SCHEMA_REGISTRY_NAME", "companyrecords-events"),
		OutboxPollInterval: r.limit("OUTBOX_POLL_INTERVAL", 500*time.Millisecond),
		OutboxPruneAfter:   r.limit("OUTBOX_PRUNE_AFTER", 8*24*time.Hour),
		OutboxMaxAttempts:  r.count("OUTBOX_MAX_ATTEMPTS", 5),
	}
}

func loadPeers(r *reader, w Workload) map[string]Peer {
	need := w == API
	return map[string]Peer{
		"TENDER":  {BaseURL: r.required("TENDER_BASE_URL", need), Timeout: r.limit("TENDER_TIMEOUT", time.Second)},
		"CATALOG": {BaseURL: r.required("CATALOG_BASE_URL", need), Timeout: r.limit("CATALOG_TIMEOUT", time.Second)},
	}
}

// transitTimeout is the timeout of one OpenBao attempt, above the library's default of 1 s (LLD §6.2 item 8).
const transitTimeout = 2 * time.Second

func loadTransit(r *reader, w Workload) Transit {
	t := Transit{
		EpochKVMount: r.str("OPENBAO_EPOCH_KV_MOUNT", "secret"),
		EpochKVPath:  r.str("OPENBAO_EPOCH_KV_PATH", "company-records/restore-epoch"),
		RootCAs:      loadRootCAs(r, "OPENBAO_CA_FILE"),
	}
	// The API needs the key service. A CronJob needs it only when it sets the address, and then needs all of it.
	addr := r.required("OPENBAO_ADDR", w == API)
	need := w == API || addr != ""
	mount := r.required("TRANSIT_MOUNT", need)
	template := r.required("TRANSIT_ERASURE_KEY_TEMPLATE", need)
	if !need || addr == "" || mount == "" || template == "" {
		return t
	}
	enc, err := encconfig.FromLookup(func(name string) (string, bool) {
		v, ok := r.src(name)
		if name == encconfig.EnvAuthRole && strings.TrimSpace(v) == "" {
			return ServiceName, true
		}
		return v, ok
	})
	if err != nil {
		name := encconfig.Variable(err)
		if name == "" {
			name = "the OpenBao settings"
		}
		r.invalid = append(r.invalid, name+" (refused by the platform encryption library)")
		return t
	}
	if enc.Timeout == 0 {
		enc.Timeout = transitTimeout
	}
	t.Encryption = enc
	if raw, ok := r.raw("ENCRYPTION_PROBE_TENANT_ID"); ok {
		id, err := uuid.Parse(raw)
		if err != nil {
			r.invalid = append(r.invalid, "ENCRYPTION_PROBE_TENANT_ID (a tenant id)")
		}
		t.ProbeTenant = id
	}
	return t
}

// loadRootCAs reads the PEM roots a variable names. An unreadable file or one with no certificate fails start-up.
func loadRootCAs(r *reader, name string) *x509.CertPool {
	path, ok := r.raw(name)
	if !ok {
		return nil
	}
	pemBytes, err := os.ReadFile(path)
	if err != nil {
		r.invalid = append(r.invalid, name+" (unreadable: "+err.Error()+")")
		return nil
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		r.invalid = append(r.invalid, name+" (holds no PEM certificate)")
		return nil
	}
	return pool
}

func loadCallers(r *reader, w Workload) Callers {
	need := w == API
	return Callers{
		Gateway:         r.required("CALLER_GATEWAY", need),
		TenderService:   r.required("CALLER_TENDER_SERVICE", need),
		TenderDeparture: r.required("CALLER_TENDER_DEPARTURE", need),
		MetricsScraper:  r.required("CALLER_METRICS_SCRAPER", need),
	}
}
