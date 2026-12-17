//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

func outboxRows(t *testing.T, tenant string) (types []string, payloads []string) {
	t.Helper()
	rows, err := admin(t).Query(context.Background(), `SELECT event_type, payload::text FROM outbox_events WHERE tenant_id = $1 ORDER BY created_at, id`, tenant)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var typ, payload string
		require.NoError(t, rows.Scan(&typ, &payload))
		types, payloads = append(types, typ), append(payloads, payload)
	}
	require.NoError(t, rows.Err())
	return types, payloads
}

func TestEventsCommitWithTheChange(t *testing.T) {
	tr := postgres.NewTransactor(appPool(t), port.NopMetrics{})
	outbox := postgres.NewOutbox()
	tenant, subject := newID(), newID()
	ctx := identity.With(context.Background(), identity.Identity{TenantID: tenant, UserID: newID()})

	err := tr.RunInTenantTx(ctx, tenant, func(ctx context.Context) error {
		return outbox.Enqueue(ctx, port.Event{Type: "CompanyClientChanged", TenantID: tenant, Subject: subject.String(), Payload: map[string]any{"record_version": 1}})
	})
	require.NoError(t, err)

	types, payloads := outboxRows(t, tenant.String())
	assert.Equal(t, []string{"CompanyClientChanged"}, types)
	assert.Contains(t, payloads[0], `"record_version": 1`)
}

func TestEnqueueReportsADatabaseFailure(t *testing.T) {
	tr := postgres.NewTransactor(appPool(t), port.NopMetrics{})
	tenant := newID()
	ctx := identity.With(context.Background(), identity.Identity{TenantID: tenant, UserID: newID()})

	err := tr.RunInTenantTx(ctx, tenant, func(ctx context.Context) error {
		poison(t, ctx)
		assert.ErrorContains(t, postgres.NewOutbox().Enqueue(ctx, port.Event{Type: "CompanyClientChanged", TenantID: tenant, Subject: newID().String(), Payload: map[string]any{"record_version": 1}}), "enqueue CompanyClientChanged")
		return assert.AnError
	})

	require.ErrorIs(t, err, assert.AnError)
}

func TestEventsOfARolledBackChangeAreNotWritten(t *testing.T) {
	tr := postgres.NewTransactor(appPool(t), port.NopMetrics{})
	tenant := newID()

	err := tr.RunInTenantTx(context.Background(), tenant, func(ctx context.Context) error {
		if err := postgres.NewOutbox().Enqueue(ctx, port.Event{Type: "CompanyClientChanged", TenantID: tenant}); err != nil {
			return err
		}
		return assert.AnError
	})

	require.ErrorIs(t, err, assert.AnError)
	types, _ := outboxRows(t, tenant.String())
	assert.Empty(t, types)
}

func TestEnqueueOutsideATransactionIsRefused(t *testing.T) {
	err := postgres.NewOutbox().Enqueue(context.Background(), port.Event{Type: "CompanyClientChanged", TenantID: newID()})

	assert.ErrorIs(t, err, postgres.ErrNoTx)
}
