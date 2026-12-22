package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/auditlog"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/audittrail"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	pgclient "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/client"
	pgcontact "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/contact"
	pgidem "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/idempotency"
	pgstate "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/state"
	pgtenant "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/tenant"
	pgvendor "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/vendors"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/tender"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/privacy"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/records"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/restore"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

const (
	// restoreLockWait and restoreDeleteBudget are generous because the Deployment is paused during a restore, so no
	// write waits on a deletion and a large tenant may take minutes (LLD §9.1 step 4).
	restoreLockWait     = 30 * time.Second
	restoreDeleteBudget = 5 * time.Minute
)

type restorer interface {
	Run(ctx context.Context) (restore.Result, error)
}

// repairRestore runs the restore repair and reports what it did. A tenant that failed fails the run after the run went
// on to the rest (LLD §9.1 steps 4 and 5).
func repairRestore(ctx context.Context, svc restorer) (map[string]int, error) {
	res, err := svc.Run(ctx)
	items := map[string]int{
		"checked": res.Checked, "tenants_deleted": res.Deleted, "erasures_applied": res.Erased, "skipped": res.Skipped, "failed": len(res.Failures),
	}
	if err != nil {
		return items, err
	}
	return items, res.Err()
}

// missingRestoreSettings names the settings the restore repair needs and the configuration does not hold. Other jobs
// leave them unset, so config.Load does not require them.
func missingRestoreSettings(cfg *config.Config) []string {
	var missing []string
	for _, s := range []struct {
		name string
		set  bool
	}{
		{"RESTORE_POINT", !cfg.RestorePoint.IsZero()},
		{"TENDER_BASE_URL", cfg.Peers["TENDER"].BaseURL != ""},
		{"AUDIT_LOG_BASE_URL", cfg.Audit.BaseURL != ""},
		{"DATABASE_URL_FILE", cfg.Database.URLFile != ""},
		{"OPENBAO_ADDR", cfg.Transit.Encryption.Addr != ""},
	} {
		if !s.set {
			missing = append(missing, s.name)
		}
	}
	return missing
}

// restoreRepair deletes again the tenants that left after the restore point and re-applies the contact erasures made
// after it (LLD §9.1 steps 4 and 5). It runs under the application pool, which switches to the deletion role for a
// deletion.
func restoreRepair(ctx context.Context, cfg *config.Config, log port.Logger, m port.Metrics) (map[string]int, error) {
	if missing := missingRestoreSettings(cfg); len(missing) > 0 {
		return nil, fmt.Errorf("%s are required by restore-repair", strings.Join(missing, ", "))
	}
	keys, err := newKeyService(cfg, log, m)
	if err != nil {
		return nil, err
	}
	pool, err := postgres.Open(ctx, postgres.PoolSpec{
		Name: "app", URLFile: cfg.Database.URLFile, MaxConns: cfg.Database.MaxConns, Role: postgres.RoleApp, TenantScoped: true,
	}, cfg.Database, log)
	if err != nil {
		return nil, err
	}
	defer pool.Close()
	enq, err := audittrail.NewEnqueuer(cfg.Audit, log)
	if err != nil {
		return nil, err
	}

	withM := peer.WithMetrics(m)
	clock := systemClock{}
	transactor := postgres.NewTransactor(pool, m)
	runner := write.NewRunner(transactor, pgidem.NewStore(pool, clock), clock).WithMetrics(m)
	trail := audittrail.New(enq, cfg.Audit.MaxMetadataBytes)
	privacyService := privacy.New(privacy.Deps{
		Run: runner, Finder: pgcontact.NewFinder(pool), Clients: pgclient.NewStore(pool), Vendors: pgvendor.NewStore(pool),
		Contacts: pgcontact.NewStore(), Epoch: pgstate.NewStore(pool), Outbox: postgres.NewOutbox(), Audit: trail,
		Crypto: keys, Clock: clock, ClientPages: pgclient.NewStore(pool), VendorPages: pgvendor.NewStore(pool),
	})
	recordsService := records.New(records.Deps{
		Run: transactor, Deletion: pgtenant.NewStore(restoreLockWait), Audit: trail, Clock: clock, Budget: restoreDeleteBudget,
	})
	svc := restore.New(restore.Deps{
		Tenants:  pgtenant.NewDirectory(pool),
		Register: tender.NewDestructions(peer.New("tender-service", cfg.Peers["TENDER"].BaseURL, nil, withM), cfg.Peers["TENDER"].Timeout),
		Audit:    auditlog.New(peer.New("audit-log", cfg.Audit.BaseURL, nil, withM), cfg.Audit.Timeout),
		Run:      transactor, Deleter: recordsService, Eraser: privacyService, Point: cfg.RestorePoint,
	})
	return repairRestore(ctx, svc)
}
