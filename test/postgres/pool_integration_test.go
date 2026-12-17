//go:build integration

package postgres_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
)

func TestEachPoolOpensAsItsOwnRole(t *testing.T) {
	tests := []struct {
		role   string
		scoped bool
	}{
		{postgres.RoleApp, true},
		{postgres.RoleJob, true},
		{postgres.RoleRelay, false},
		{postgres.RoleDrainer, false},
	}
	for _, tt := range tests {
		_, err := openPool(t, tt.role, postgres.PoolSpec{Name: tt.role, Role: tt.role, TenantScoped: tt.scoped}, testDatabase)
		assert.NoError(t, err, tt.role)
	}
}

func TestAPoolThatConnectedAsAnotherRoleIsRefused(t *testing.T) {
	_, err := openPool(t, postgres.RoleJob, postgres.PoolSpec{Name: "app", Role: postgres.RoleApp, TenantScoped: true}, testDatabase)

	require.ErrorIs(t, err, postgres.ErrWrongRole)
	assert.Contains(t, err.Error(), "connected as cr_job, expected cr_app")
}

func TestATenantScopedPoolThatBypassesRowLevelSecurityIsRefused(t *testing.T) {
	_, err := openPool(t, roleBypass, postgres.PoolSpec{Name: "app", Role: roleBypass, TenantScoped: true}, testDatabase)

	require.ErrorIs(t, err, postgres.ErrWrongRole)
	assert.Contains(t, err.Error(), "bypasses row-level security")
}
