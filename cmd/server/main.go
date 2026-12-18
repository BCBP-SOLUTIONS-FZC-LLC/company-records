// Command server is the API Deployment (LLD §8.1): the user and mesh routes on HTTP_PORT, /metrics on METRICS_PORT,
// the outbox relay and the audit delivery.
package main

import (
	"context"
	"errors"
	"io"
	"os"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/cmd/internal/boot"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/cmd/internal/lifecycle"
	httpadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/audittrail"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/catalog"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	pgclient "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/client"
	pgcontact "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/contact"
	pgidem "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/idempotency"
	pglibrary "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/library"
	pgstate "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/state"
	pgtenant "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/tenant"
	pgtrade "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/trade"
	pgvendor "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/vendors"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/tender"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/transit"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/clients"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/library"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/privacy"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/records"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/trades"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/vendors"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// requestDeadline bounds a request, a write with its document check included (LLD §4.5).
const requestDeadline = 30 * time.Second

// deletionLockWait is how long a tenant deletion waits for the writes in flight before it answers 503 (LLD §9.2).
const deletionLockWait = 2 * time.Second

func main() {
	os.Exit(run(config.OSSource(), os.Stderr, boot.SignalStop()))
}

func run(src config.Source, stderr io.Writer, stop <-chan struct{}) int {
	cfg, log, ok := boot.Start(config.API, src, stderr)
	if !ok {
		return 1
	}
	proc, err := build(context.Background(), cfg, log)
	if err != nil {
		log.Error("start failed", map[string]any{"error": err.Error()})
		return 1
	}
	if err := proc.Run(stop); err != nil {
		return 1
	}
	return 0
}

// pools holds the three connection pools of the API Deployment (LLD §6.1 item 4).
type pools struct {
	app, relay, drainer *pgcommon.Pool
}

func (p pools) close(ctx context.Context) error {
	return errors.Join(p.app.DrainAndClose(ctx), p.relay.DrainAndClose(ctx), p.drainer.DrainAndClose(ctx))
}

func openPools(ctx context.Context, cfg *config.Config, log port.Logger) (pools, error) {
	app, err := postgres.Open(ctx, postgres.PoolSpec{
		Name: "app", URLFile: cfg.Database.URLFile, MaxConns: cfg.Database.MaxConns, Role: postgres.RoleApp, TenantScoped: true,
	}, cfg.Database, log)
	if err != nil {
		return pools{}, err
	}
	relay, err := postgres.Open(ctx, postgres.PoolSpec{
		Name: "relay", URLFile: cfg.Database.RelayURLFile, MaxConns: cfg.Database.RelayMaxConns, Role: postgres.RoleRelay,
	}, cfg.Database, log)
	if err != nil {
		app.Close()
		return pools{}, err
	}
	drainer, err := postgres.Open(ctx, postgres.PoolSpec{
		Name: "audit", URLFile: cfg.Database.AuditURLFile, MaxConns: cfg.Database.AuditMaxConns, Role: postgres.RoleDrainer,
	}, cfg.Database, log)
	if err != nil {
		app.Close()
		relay.Close()
		return pools{}, err
	}
	return pools{app: app, relay: relay, drainer: drainer}, nil
}

func build(ctx context.Context, cfg *config.Config, log port.Logger) (*lifecycle.Process, error) {
	m, flush, err := boot.Telemetry(cfg, log)
	if err != nil {
		return nil, err
	}
	p, err := openPools(ctx, cfg, log)
	if err != nil {
		flush()
		return nil, err
	}
	proc, err := assemble(ctx, cfg, log, m, p, flush)
	if err != nil {
		_ = p.close(ctx)
		flush()
		return nil, err
	}
	return proc, nil
}

func assemble(ctx context.Context, cfg *config.Config, log port.Logger, m port.Metrics, p pools, flush func()) (*lifecycle.Process, error) {
	withM := peer.WithMetrics(m)
	keys := transit.New(peer.New("openbao", cfg.Transit.Addr, nil, withM), transit.Config{
		Mount: cfg.Transit.Mount, ErasureKeyTemplate: cfg.Transit.ErasureKeyTemplate, AuthRole: cfg.Transit.AuthRole,
		TokenFile: string(cfg.Transit.TokenFile), Timeout: cfg.Transit.Timeout,
		EpochKVMount: cfg.Transit.EpochKVMount, EpochKVPath: cfg.Transit.EpochKVPath,
	}).WithMetrics(m)
	if err := checkEpoch(ctx, keys.ReadEpoch, storedEpoch(p.app)); err != nil {
		return nil, err
	}
	if err := audittrail.CheckEnqueueAccess(ctx, p.app); err != nil {
		return nil, err
	}
	outboxRunner, err := relay(ctx, cfg, p.relay, log)
	if err != nil {
		return nil, err
	}
	enq, err := audittrail.NewEnqueuer(cfg.Audit, log)
	if err != nil {
		return nil, err
	}
	delivery, err := audittrail.NewDelivery(cfg.Audit, p.drainer, enq, log)
	if err != nil {
		return nil, err
	}

	proc := &lifecycle.Process{Log: log, Grace: cfg.Process.ShutdownGrace}
	catalogPeer := peer.New("catalog", cfg.Peers["CATALOG"].BaseURL, nil, withM)
	tenderPeer := peer.New("tender", cfg.Peers["TENDER"].BaseURL, nil, withM)
	clock := systemClock{}
	transactor := postgres.NewTransactor(p.app, m)
	runner := write.NewRunner(transactor, pgidem.NewStore(p.app, clock), clock).WithMetrics(m)
	departments := catalog.NewDepartments(catalogPeer, cfg.Peers["CATALOG"].Timeout).WithMetrics(m)
	clientService := clients.New(clients.Deps{
		Run: runner, Store: pgclient.NewStore(p.app), Contacts: pgcontact.NewStore(), Epoch: pgstate.NewStore(p.app),
		Outbox: postgres.NewOutbox(), Audit: audittrail.New(enq), Crypto: keys,
		Departments: departments, Clock: clock,
	})
	tradeService := trades.New(trades.Deps{
		Run: runner, Store: pgtrade.NewStore(p.app), Epoch: pgstate.NewStore(p.app), Audit: audittrail.New(enq),
		Departments: departments, Clock: clock,
	})
	documents := tender.NewDocuments(peer.New("tender-service", cfg.Peers["TENDER"].BaseURL, nil, withM), cfg.Peers["TENDER"].Timeout).WithMetrics(m)
	vendorService := vendors.New(vendors.Deps{
		Run: runner, Store: pgvendor.NewStore(p.app), Trades: pgtrade.NewStore(p.app), Contacts: pgcontact.NewStore(),
		Epoch: pgstate.NewStore(p.app), Outbox: postgres.NewOutbox(), Audit: audittrail.New(enq), Crypto: keys,
		Documents: documents, Departments: departments, Clock: clock,
	})
	libraryService := library.New(library.Deps{
		Run: runner, Store: pglibrary.NewStore(p.app), Clients: pgclient.NewStore(p.app), Epoch: pgstate.NewStore(p.app),
		Outbox: postgres.NewOutbox(), Audit: audittrail.New(enq), Crypto: keys, Documents: documents, Clock: clock,
	})
	privacyService := privacy.New(privacy.Deps{
		Run: runner, Finder: pgcontact.NewFinder(p.app), Clients: pgclient.NewStore(p.app), Vendors: pgvendor.NewStore(p.app),
		Contacts: pgcontact.NewStore(), Epoch: pgstate.NewStore(p.app), Outbox: postgres.NewOutbox(), Audit: audittrail.New(enq),
		Crypto: keys, Clock: clock,
	})
	recordsService := records.New(records.Deps{
		Finder: pgcontact.NewFinder(p.app), Crypto: keys, Clients: pgclient.NewStore(p.app), ClientPages: pgclient.NewStore(p.app),
		VendorPages: pgvendor.NewStore(p.app), LibraryPages: pglibrary.NewStore(p.app), Snapshot: transactor, Epoch: pgstate.NewStore(p.app),
		Run: transactor, Deletion: pgtenant.NewStore(deletionLockWait), Audit: audittrail.New(enq), Clock: clock,
	})
	router, err := httpadapter.NewRouter(httpadapter.Config{
		Gin:             boot.GinConfig(cfg, log),
		AppEnv:          cfg.Process.AppEnv,
		RequestDeadline: requestDeadline,
		DB:              p.app,
		ShuttingDown:    proc.Draining,
		Info: []httpadapter.Dependency{
			{Name: "openbao", Ping: httpadapter.PingFunc(func(ctx context.Context) error { _, err := keys.ReadEpoch(ctx); return err })},
			{Name: "catalog", Ping: httpadapter.PingFunc(peerProbe(catalogPeer))},
			{Name: "tender", Ping: httpadapter.PingFunc(peerProbe(tenderPeer))},
		},
		Routes: httpadapter.BuiltRoutes(httpadapter.Services{
			Clients: clientService, Trades: tradeService, Vendors: vendorService, Library: libraryService, Privacy: privacyService,
			Promotions: libraryService, Records: recordsService,
			Callers: httpadapter.MeshCallers{TenderService: cfg.Callers.TenderService, TenderDeparture: cfg.Callers.TenderDeparture},
		}),
		FreshAuthMaxAge: cfg.Process.FreshAuthMaxAge,
		Log:             log,
		Metrics:         m,
	})
	if err != nil {
		return nil, err
	}
	proc.Servers = []lifecycle.Server{
		{Name: "http", HTTP: boot.NewServer(cfg.Process.HTTPPort, router)},
		{Name: "metrics", HTTP: boot.NewServer(cfg.Process.MetricsPort, httpadapter.MetricsHandler())},
	}
	proc.Background = []func(context.Context) error{outboxRunner.Start, delivery.Start}
	proc.Closers = []func(context.Context) error{
		func(context.Context) error { return outboxRunner.Stop() },
		delivery.Stop,
		p.close,
		func(context.Context) error { flush(); return nil },
	}
	return proc, nil
}
