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

	auditconfig "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-audit/pkg/config"
)

type Workload string

const (
	API     Workload = "api"
	Jobs    Workload = "jobs"
	Migrate Workload = "migrate"
)

const (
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

func (p Process) IsDev() bool { return p.AppEnv == EnvDev }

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
	TxRetryAttempts  int64
	TxRetryMin       time.Duration
	TxRetryMax       time.Duration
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

// Transit is the key service: the tenant erasure key, the epoch entry and the client's timeout (LLD §6.2, §8.1).
type Transit struct {
	Addr               string
	AuthRole           string
	TokenFile          SecretFile
	RootCAs            *x509.CertPool
	Mount              string
	ErasureKeyTemplate string
	Timeout            time.Duration
	EpochKVMount       string
	EpochKVPath        string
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
	err := r.err()
	if workload == API {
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
	case "", EnvDev, EnvStaging, EnvProd:
	default:
		r.invalid = append(r.invalid, "APP_ENV (dev, staging or prod)")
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
	if p.AppEnv == EnvDev {
		sampleDefault = 1.0
	}
	p.TraceSampleRatio = r.float("OTEL_TRACES_SAMPLER_ARG", sampleDefault)
	if p.TraceSampleRatio > 1 {
		r.invalid = append(r.invalid, "OTEL_TRACES_SAMPLER_ARG (a ratio from 0 to 1)")
	}
	return p
}

func loadDatabase(r *reader, w Workload) Database {
	d := Database{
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
		TxRetryAttempts:  r.count("TX_RETRY_ATTEMPTS", 5),
		TxRetryMin:       r.duration("TX_RETRY_MIN", 10*time.Millisecond),
		TxRetryMax:       r.duration("TX_RETRY_MAX", 200*time.Millisecond),
	}
	if d.TxRetryMin > d.TxRetryMax {
		r.invalid = append(r.invalid, "TX_RETRY_MIN (must not exceed TX_RETRY_MAX)")
	}
	return d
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

func loadTransit(r *reader, w Workload) Transit {
	need := w == API
	t := Transit{
		Addr:               r.required("OPENBAO_ADDR", need),
		AuthRole:           r.str("OPENBAO_AUTH_ROLE", ServiceName),
		TokenFile:          SecretFile(r.str("OPENBAO_TOKEN_FILE", "")),
		Mount:              r.required("TRANSIT_MOUNT", need),
		ErasureKeyTemplate: r.required("TRANSIT_ERASURE_KEY_TEMPLATE", need),
		Timeout:            r.limit("TRANSIT_TIMEOUT", 2*time.Second),
		EpochKVMount:       r.str("OPENBAO_EPOCH_KV_MOUNT", "secret"),
		EpochKVPath:        r.str("OPENBAO_EPOCH_KV_PATH", "company-records/restore-epoch"),
	}
	t.RootCAs = loadRootCAs(r, "OPENBAO_CA_FILE")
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
