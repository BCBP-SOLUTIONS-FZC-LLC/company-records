package postgres

import (
	"context"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

func TestEnvelope(t *testing.T) {
	tenant, user := uuid.New(), uuid.New()
	ctx := identity.With(context.Background(), identity.Identity{TenantID: tenant, UserID: user, CorrelationID: "cor-1"})
	tests := []struct {
		name  string
		ctx   context.Context
		actor string
	}{
		{name: "a person's act carries the person", ctx: ctx, actor: user.String()},
		{name: "a service caller", ctx: identity.With(context.Background(), identity.Identity{System: true}), actor: "iam-system"},
		{name: "a job run has no actor", ctx: context.Background()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, err := envelope(tt.ctx, port.Event{Type: "CompanyClientChanged", TenantID: tenant, Subject: "c-1"})
			require.NoError(t, err)
			assert.Equal(t, "CompanyClientChanged", env.Type)
			assert.Equal(t, Source, env.Source)
			assert.Equal(t, tenant.String(), env.TenantID)
			assert.Equal(t, tt.actor, env.Actor)
			assert.Equal(t, "c-1", env.Subject)
			assert.NotEmpty(t, env.ID)
		})
	}

	env, err := envelope(ctx, port.Event{Type: "X", Payload: map[string]int{"a": 1}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"a":1}`, string(env.Payload))
	assert.Equal(t, "cor-1", env.CorrelationID)
	assert.Equal(t, "1", env.SchemaVersion)

	_, err = envelope(ctx, port.Event{Type: "X", Payload: func() {}})
	assert.ErrorContains(t, err, "encode X")
	assert.ErrorIs(t, NewOutbox().Enqueue(ctx, port.Event{}), ErrNoTx)
	_, err = DeleteUnpublished(ctx, tenant)
	assert.ErrorIs(t, err, ErrNoTx)
}

func TestEnvelopeOfAJobRunCarriesTheRunIdAsCorrelationId(t *testing.T) {
	ctx := identity.WithRun(context.Background(), "run-7")

	env, err := envelope(ctx, port.Event{Type: "CompanyClientChanged", TenantID: uuid.New()})
	require.NoError(t, err)
	assert.Equal(t, "run-7", env.CorrelationID)
}

func TestEnvelopeCarriesTheTraceOfTheActiveSpan(t *testing.T) {
	t.Setenv("OTEL_TRACES_EXPORTER", "none")
	ratio := 1.0
	shutdown, err := gincommon.InitTracingWithConfig(gincommon.TracingConfig{
		ServiceName: "company-records", Domain: "tender_management", Environment: "dev", Tracing: &gincommon.TracingOptions{SampleRatio: &ratio},
	})
	require.NoError(t, err)
	t.Cleanup(shutdown)
	ctx, end := gincommon.NewSpanTracer("outbox-test").StartSpan(context.Background(), "request")
	defer end()
	want := gincommon.SpanTraceID(ctx)
	require.NotEmpty(t, want)

	env, err := envelope(ctx, port.Event{Type: "CompanyClientChanged", TenantID: uuid.New()})
	require.NoError(t, err)
	assert.Equal(t, want, env.TraceID)

	env, err = envelope(context.Background(), port.Event{Type: "CompanyClientChanged", TenantID: uuid.New()})
	require.NoError(t, err)
	assert.Empty(t, env.TraceID)
}
