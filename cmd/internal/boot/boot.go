// Package boot holds the start-up steps every binary shares: configuration and logger, the platform libraries'
// identity and metrics, servers and signals.
package boot

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-audit/pkg/audit"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-encryption/pkg/encryption"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/logger"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgmetrics"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/metrics"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

var BuildVersion = "dev"

var newLogger = func(env string) (port.Logger, error) { return logger.NewLogger(env) }

func Start(w config.Workload, src config.Source, stderr io.Writer) (*config.Config, port.Logger, bool) {
	cfg, err := config.Load(w, src)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "company-records %s: %v\n", w, err)
		return nil, nil, false
	}
	log, err := newLogger(cfg.Process.AppEnv)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "company-records %s: logger: %v\n", w, err)
		return nil, nil, false
	}
	return cfg, log, true
}

func GinConfig(cfg *config.Config, log port.Logger) gincommon.Config {
	ratio := cfg.Process.TraceSampleRatio
	return gincommon.Config{
		Logger:       log,
		ServiceName:  cfg.Process.ServiceName,
		BuildVersion: BuildVersion,
		Domain:       cfg.Process.ObservabilityDomain,
		Environment:  cfg.Process.AppEnv,
		Tracing:      &gincommon.TracingOptions{Endpoint: cfg.Process.OTLPEndpoint, SampleRatio: &ratio},
	}
}

// NewServer reads a whole request within 30 s: every body is at most 1 MiB of JSON.
func NewServer(port int, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              ":" + strconv.Itoa(port),
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

func SignalStop() <-chan struct{} {
	stop := make(chan struct{})
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() { <-sig; close(stop) }()
	return stop
}

// Telemetry starts tracing, registers the platform libraries' metrics and returns the service's own metrics. The
// returned function flushes the tracer (LLD §7.4).
func Telemetry(cfg *config.Config, log port.Logger) (*metrics.Metrics, func(), error) {
	ginCfg := GinConfig(cfg, log)
	if cfg.Workload == config.Jobs {
		one := 1.0
		ginCfg.Tracing.SampleRatio = &one
	}
	if cfg.Process.OTLPEndpoint == "" && os.Getenv("OTEL_TRACES_EXPORTER") == "" {
		_ = os.Setenv("OTEL_TRACES_EXPORTER", "none")
	}
	shutdown, err := gincommon.InitTracingWithConfig(gincommon.TracingConfig{
		ServiceName: ginCfg.ServiceName, BuildVersion: ginCfg.BuildVersion, Domain: ginCfg.Domain,
		Environment: ginCfg.Environment, Logger: log, Tracing: ginCfg.Tracing,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("tracing: %w", err)
	}
	_ = gincommon.ObservabilityMiddlewares(ginCfg)
	identity, reg := gincommon.MetricsConstLabels(), gincommon.MetricsRegisterer()
	warnings, err := events.InitMetrics(events.MetricsIdentityFromLabels(identity), reg)
	if err != nil {
		shutdown()
		return nil, nil, fmt.Errorf("platform-events metrics: %w", err)
	}
	for _, w := range warnings {
		log.Warn("platform-events metric not registered", map[string]any{"metric": w.Metric, "error": w.Error()})
	}
	pgWarnings, err := pgmetrics.InitWithIdentity(pgmetrics.IdentityFromLabels(identity), reg)
	if err != nil {
		shutdown()
		return nil, nil, fmt.Errorf("platform-pgcommon metrics: %w", err)
	}
	for _, w := range pgWarnings {
		log.Warn("platform-pgcommon metric not registered", map[string]any{"metric": w.Metric, "error": w.Error()})
	}
	auditWarnings, err := audit.InitMetrics(audit.MetricsIdentity{
		Domain: ginCfg.Domain, Service: ginCfg.ServiceName, Environment: ginCfg.Environment,
	}, reg)
	if err != nil {
		shutdown()
		return nil, nil, fmt.Errorf("platform-audit metrics: %w", err)
	}
	for _, w := range auditWarnings {
		log.Warn("platform-audit metric not registered", map[string]any{"metric": w.Metric, "error": w.Error()})
	}
	for _, w := range encryption.InitMetrics() {
		log.Warn("platform-encryption metric not registered", map[string]any{"metric": w.Metric, "error": w.Err})
	}
	m, err := metrics.New(reg)
	if err != nil {
		shutdown()
		return nil, nil, fmt.Errorf("service metrics: %w", err)
	}
	return m, shutdown, nil
}
