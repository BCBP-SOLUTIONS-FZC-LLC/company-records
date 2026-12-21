package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

type recMetrics struct {
	port.NopMetrics
	events []string
}

func (m *recMetrics) SecurityEvent(e string) { m.events = append(m.events, e) }

func TestClassify(t *testing.T) {
	closed := &pgconn.PgError{Code: SQLStateClosedTenant}
	deadlock := &pgconn.PgError{Code: "40P01"}
	lock := &pgconn.PgError{Code: "55P03"}
	rls := &pgconn.PgError{Code: "42501", Message: "new row violates row-level security policy for table \"client\""}
	coded := errcode.New(errcode.ValidationFailed, "")
	plain := errors.New("boom")
	tests := []struct {
		name string
		err  error
		want *errcode.Code
	}{
		{name: "success", err: nil},
		{name: "a closed tenant (§3.10)", err: closed, want: &errcode.TenantClosed},
		{name: "deadlock that survived the retries", err: deadlock, want: &errcode.ServiceUnavailable},
		{name: "lock timeout (§3.10)", err: lock, want: &errcode.ServiceUnavailable},
		{name: "statement timeout (§7.3)", err: &pgconn.PgError{Code: "57014"}, want: &errcode.ServiceUnavailable},
		{name: "a row of another tenant", err: rls, want: &errcode.InternalError},
		{name: "a coded error passes unchanged", err: coded, want: &errcode.ValidationFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &recMetrics{}
			got := (&Transactor{metrics: m}).classify(tt.err)
			if tt.want == nil {
				assert.NoError(t, got)
				return
			}
			e, ok := errcode.As(got)
			require.True(t, ok)
			assert.Equal(t, *tt.want, e.Code)
			assert.Equal(t, tt.want == &errcode.InternalError, len(m.events) == 1, "only a tenancy refusal is a security event")
		})
	}
	got := (&Transactor{metrics: port.NopMetrics{}}).classify(plain)
	assert.ErrorIs(t, got, plain)
	_, ok := errcode.As(got)
	assert.False(t, ok)
}

func TestTxFromEmptyContext(t *testing.T) {
	_, ok := TxFrom(context.Background())
	assert.False(t, ok)
}

func TestWithTenantSetsTheSettingOnce(t *testing.T) {
	tenant := uuid.New()
	ctx := WithTenant(context.Background(), tenant)
	g, ok := pgcommon.GUCSetFromContext(ctx)
	require.True(t, ok)
	assert.Equal(t, tenant.String(), g.TenantID)
	assert.Equal(t, ctx, WithTenant(ctx, tenant), "the same tenant leaves the context as it is")

	other := uuid.New()
	g, _ = pgcommon.GUCSetFromContext(WithTenant(ctx, other))
	assert.Equal(t, other.String(), g.TenantID)
}
