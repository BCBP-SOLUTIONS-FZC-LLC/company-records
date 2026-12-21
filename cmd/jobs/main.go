// Command jobs runs one CronJob of LLD §7.1 per invocation: jobs <name>. Every CronJob of the image runs this one
// binary.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"time"

	enctransit "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-encryption/pkg/transit"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/outbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/cmd/internal/boot"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/metrics"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	pgcontact "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/contact"
	pgidem "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/idempotency"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/transit"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/rehash"
)

const (
	exitOK     = 0
	exitFailed = 1
	exitUsage  = 2
)

type job func(ctx context.Context, cfg *config.Config, log port.Logger, m port.Metrics) (map[string]int, error)

var jobs = map[string]job{
	"contact-rehash":    contactRehash,
	"idempotency-prune": idempotencyPrune,
	"outbox-prune":      outboxPrune,
	"restore-repair":    restoreRepair,
}

func main() {
	os.Exit(run(os.Args[1:], config.OSSource(), os.Stderr))
}

func names() []string { return slices.Sorted(maps.Keys(jobs)) }

func run(args []string, src config.Source, stderr io.Writer) int {
	if len(args) != 1 || jobs[args[0]] == nil {
		_, _ = fmt.Fprintf(stderr, "jobs: usage: jobs <name>; one of %v\n", names())
		return exitUsage
	}
	name := args[0]
	cfg, log, ok := boot.Start(config.Jobs, src, stderr)
	if !ok {
		return exitFailed
	}
	m, flush, err := boot.Telemetry(cfg, log)
	if err != nil {
		log.Error("job failed", map[string]any{"cronjob": name, "error": err.Error()})
		return exitFailed
	}
	defer flush()

	runID := uuid.NewString()
	ctx, endSpan := gincommon.NewSpanTracer("company-records/job").StartSpan(identity.WithRun(context.Background(), runID), "job "+name)
	defer endSpan()
	log = withJob(log, name, runID)

	started := time.Now()
	items, runErr := jobs[name](ctx, cfg, log, m)
	outcome := port.JobSuccess
	if runErr != nil {
		outcome = port.JobFailure
		log.Error("job failed", map[string]any{"error": runErr.Error()})
	}
	m.JobRun(name, port.JobRun{
		Outcome: outcome, Items: items, Duration: time.Since(started), At: time.Now(),
		Interval: cfg.Process.JobInterval, StaleAfter: cfg.Process.JobStaleAfter,
	})
	if url := cfg.Process.PushgatewayURL; url != "" {
		if err := metrics.Push(ctx, url, name, gincommon.MetricsGatherer()); err != nil {
			log.Error("metrics push failed", map[string]any{"error": err.Error()})
			runErr = errors.Join(runErr, err)
		}
	}
	if runErr != nil {
		return exitFailed
	}
	log.Info("job finished", map[string]any{"items": items})
	return exitOK
}

type jobLog struct {
	port.Logger
	fields map[string]any
}

func withJob(l port.Logger, name, runID string) port.Logger {
	return jobLog{Logger: l, fields: map[string]any{"cronjob": name, "run_id": runID}}
}

func (l jobLog) merged(f map[string]any) map[string]any {
	out := maps.Clone(l.fields)
	maps.Copy(out, f)
	return out
}

func (l jobLog) Debug(msg string, f map[string]any) { l.Logger.Debug(msg, l.merged(f)) }
func (l jobLog) Info(msg string, f map[string]any)  { l.Logger.Info(msg, l.merged(f)) }
func (l jobLog) Warn(msg string, f map[string]any)  { l.Logger.Warn(msg, l.merged(f)) }
func (l jobLog) Error(msg string, f map[string]any) { l.Logger.Error(msg, l.merged(f)) }

func idempotencyPrune(ctx context.Context, cfg *config.Config, log port.Logger, _ port.Metrics) (map[string]int, error) {
	pool, err := postgres.Open(ctx, postgres.PoolSpec{
		Name: "job", URLFile: cfg.Database.JobURLFile, MaxConns: cfg.Database.JobMaxConns, Role: postgres.RoleJob, TenantScoped: true,
	}, cfg.Database, log)
	if err != nil {
		return nil, err
	}
	defer pool.Close()
	return pruneIdempotency(ctx, pgidem.NewStore(pool, systemClock{}), postgres.NewTransactor(pool, port.NopMetrics{}))
}

// contactRehash moves each tenant's contact hashes to the latest key version of its erasure key (LLD §7.1). It needs
// the key service as well as the database.
func contactRehash(ctx context.Context, cfg *config.Config, log port.Logger, m port.Metrics) (map[string]int, error) {
	if cfg.Transit.Encryption.Addr == "" {
		return nil, errors.New("OPENBAO_ADDR, TRANSIT_MOUNT and TRANSIT_ERASURE_KEY_TEMPLATE are required by contact-rehash")
	}
	crypto, err := newKeyService(cfg, log, m)
	if err != nil {
		return nil, err
	}
	pool, err := postgres.Open(ctx, postgres.PoolSpec{
		Name: "job", URLFile: cfg.Database.JobURLFile, MaxConns: cfg.Database.JobMaxConns, Role: postgres.RoleJob, TenantScoped: true,
	}, cfg.Database, log)
	if err != nil {
		return nil, err
	}
	defer pool.Close()
	svc := rehash.New(rehash.Deps{
		Claims: pgcontact.NewClaimer(pool), Stale: pgcontact.NewStaleStore(), Contacts: pgcontact.NewStore(), Crypto: crypto,
		Run: postgres.NewTransactor(pool, m),
	})
	return rehashContacts(ctx, svc, m)
}

// newKeyService builds the encryption port over OpenBao for a job that reads or hashes contacts.
func newKeyService(cfg *config.Config, log port.Logger, m port.Metrics) (*transit.Client, error) {
	enc := cfg.Transit.Encryption
	tc := enc.Transit()
	tc.Environment = cfg.Process.AppEnv
	crypto, err := transit.New(tc, enc.FieldOptions(), enctransit.WithLogger(log))
	if err != nil {
		return nil, fmt.Errorf("key service: %w", err)
	}
	crypto.WithMetrics(m)
	return crypto, nil
}

func outboxPrune(ctx context.Context, cfg *config.Config, log port.Logger, _ port.Metrics) (map[string]int, error) {
	pool, err := postgres.Open(ctx, postgres.PoolSpec{
		Name: "relay", URLFile: cfg.Database.RelayURLFile, MaxConns: cfg.Database.RelayMaxConns, Role: postgres.RoleRelay,
	}, cfg.Database, log)
	if err != nil {
		return nil, err
	}
	defer pool.Close()
	runner, err := outbox.NewRunner(outbox.Config{Pool: pool, Publisher: refusingPublisher{}, Logger: log})
	if err != nil {
		return nil, fmt.Errorf("outbox runner: %w", err)
	}
	return pruneOutbox(ctx, runner.PrunePublished, cfg.Events.OutboxPruneAfter)
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// refusingPublisher stands in for the relay's publisher: the prune job only deletes rows, and publishes nothing.
type refusingPublisher struct{}

var errNotARelay = errors.New("the prune job publishes nothing")

func (refusingPublisher) Publish(context.Context, events.Envelope[json.RawMessage]) error {
	return errNotARelay
}

func (refusingPublisher) PublishBatch(context.Context, []events.Envelope[json.RawMessage]) error {
	return errNotARelay
}
