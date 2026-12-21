package main

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/cmd/internal/boot"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/restore"
)

type fakeRestorer struct {
	res restore.Result
	err error
}

func (f fakeRestorer) Run(context.Context) (restore.Result, error) { return f.res, f.err }

func TestRepairRestoreReportsWhatItCheckedDeletedErasedSkippedAndFailed(t *testing.T) {
	tenant := uuid.MustParse("00000000-0000-7000-8000-0000000000a1")
	boom := errors.New("boom")
	res := restore.Result{Checked: 5, Deleted: 2, Erased: 3, Skipped: 1, Failures: []restore.Failure{{TenantID: tenant, Err: boom}}}

	items, err := repairRestore(context.Background(), fakeRestorer{res: res})

	require.ErrorIs(t, err, boom, "a tenant that failed fails the run, after the run went on")
	assert.Contains(t, err.Error(), tenant.String())
	assert.Equal(t, map[string]int{"checked": 5, "tenants_deleted": 2, "erasures_applied": 3, "skipped": 1, "failed": 1}, items)
}

func TestRepairRestoreOfACleanRunSucceeds(t *testing.T) {
	items, err := repairRestore(context.Background(), fakeRestorer{res: restore.Result{Checked: 2, Skipped: 2}})

	require.NoError(t, err)
	assert.Equal(t, map[string]int{"checked": 2, "tenants_deleted": 0, "erasures_applied": 0, "skipped": 2, "failed": 0}, items)
}

func TestRepairRestoreOfARunThatStoppedStillReportsWhatWasDone(t *testing.T) {
	boom := errors.New("boom")

	items, err := repairRestore(context.Background(), fakeRestorer{res: restore.Result{Checked: 1, Deleted: 1}, err: boom})

	require.ErrorIs(t, err, boom)
	assert.Equal(t, 1, items["tenants_deleted"])
}

func TestMissingRestoreSettingsNamesEveryOneTheJobNeeds(t *testing.T) {
	var stderr bytes.Buffer
	cfg, _, ok := boot.Start(config.Jobs, config.MapSource(jobsEnv(t)), &stderr)
	require.True(t, ok, stderr.String())

	assert.Equal(t, []string{"RESTORE_POINT", "TENDER_BASE_URL", "AUDIT_LOG_BASE_URL", "DATABASE_URL_FILE", "OPENBAO_ADDR"}, missingRestoreSettings(cfg))

	cfg.RestorePoint = time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)
	cfg.Peers["TENDER"] = config.Peer{BaseURL: "http://tender"}
	cfg.Audit.BaseURL = "http://audit"
	cfg.Database.URLFile = "/run/db"
	cfg.Transit.Encryption.Addr = "https://openbao:8200"
	assert.Empty(t, missingRestoreSettings(cfg))
}

func TestRestoreRepairRefusesToRunWithoutItsSettings(t *testing.T) {
	var stderr bytes.Buffer
	cfg, log, ok := boot.Start(config.Jobs, config.MapSource(jobsEnv(t)), &stderr)
	require.True(t, ok, stderr.String())

	_, err := restoreRepair(context.Background(), cfg, log, port.NopMetrics{})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "RESTORE_POINT")
	assert.Contains(t, err.Error(), "restore-repair")
}

func TestRestoreRepairRefusesAKeyServiceTheLibraryRejects(t *testing.T) {
	var stderr bytes.Buffer
	env := jobsEnv(t)
	env["RESTORE_POINT"] = "2030-05-06T07:08:09Z"
	env["TENDER_BASE_URL"] = "http://tender.invalid"
	env["AUDIT_LOG_BASE_URL"] = "http://audit.invalid"
	env["DATABASE_URL_FILE"] = "/nonexistent/app"
	env["OPENBAO_ADDR"] = "https://openbao:8200"
	env["TRANSIT_MOUNT"] = "transit"
	env["TRANSIT_ERASURE_KEY_TEMPLATE"] = "tender-erasure-{tenant_id}"
	cfg, log, ok := boot.Start(config.Jobs, config.MapSource(env), &stderr)
	require.True(t, ok, stderr.String())
	cfg.Transit.Encryption.Mount = ""

	_, err := restoreRepair(context.Background(), cfg, log, port.NopMetrics{})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "key service")
}

func TestRestoreRepairFailsWhenItCannotOpenItsPool(t *testing.T) {
	var stderr bytes.Buffer
	env := jobsEnv(t)
	env["RESTORE_POINT"] = "2030-05-06T07:08:09Z"
	env["TENDER_BASE_URL"] = "http://tender.invalid"
	env["AUDIT_LOG_BASE_URL"] = "http://audit.invalid"
	env["DATABASE_URL_FILE"] = "/nonexistent/app"
	env["APP_ENV"] = "local"
	env["OPENBAO_ADDR"] = "https://openbao:8200"
	env["TRANSIT_MOUNT"] = "transit"
	env["TRANSIT_ERASURE_KEY_TEMPLATE"] = "tender-erasure-{tenant_id}"
	cfg, log, ok := boot.Start(config.Jobs, config.MapSource(env), &stderr)
	require.True(t, ok, stderr.String())

	_, err := restoreRepair(context.Background(), cfg, log, port.NopMetrics{})

	require.Error(t, err)
	assert.NotContains(t, err.Error(), "RESTORE_POINT")
}
