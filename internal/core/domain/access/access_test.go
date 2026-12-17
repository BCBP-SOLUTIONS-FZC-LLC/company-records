package access

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
)

func TestSystemDepartments_MembershipAtAnyLevel(t *testing.T) {
	sys := SystemDepartments{TenderBD: uuid.New(), Procurement: uuid.New(), Contracts: uuid.New()}
	id := identity.Identity{Departments: map[uuid.UUID]identity.Level{
		sys.TenderBD: identity.LevelPreparator, sys.Procurement: identity.LevelReviewer, sys.Contracts: identity.LevelApprover,
	}}

	assert.True(t, sys.IsTenderBD(id))
	assert.True(t, sys.IsProcurement(id))
	assert.True(t, sys.IsContracts(id))
	assert.False(t, sys.IsTenderBD(identity.Identity{}))
	assert.False(t, sys.IsProcurement(identity.Identity{}))
	assert.False(t, sys.IsContracts(identity.Identity{}))
}

func TestSystemDepartments_AnUnresolvedDepartmentAdmitsNobody(t *testing.T) {
	var sys SystemDepartments
	id := identity.Identity{Departments: map[uuid.UUID]identity.Level{uuid.Nil: identity.LevelApprover}}

	assert.False(t, sys.IsTenderBD(id))
	assert.False(t, sys.IsProcurement(id))
	assert.False(t, sys.IsContracts(id))
	assert.False(t, sys.IsProcurementApprover(id))
}

func TestSystemDepartments_ProcurementApproverNeedsTheApproverLevel(t *testing.T) {
	sys := SystemDepartments{Procurement: uuid.New()}
	reviewer := identity.Identity{Departments: map[uuid.UUID]identity.Level{sys.Procurement: identity.LevelReviewer}}
	approver := identity.Identity{Departments: map[uuid.UUID]identity.Level{sys.Procurement: identity.LevelApprover}}

	assert.False(t, sys.IsProcurementApprover(reviewer))
	assert.True(t, sys.IsProcurementApprover(approver))
}

func TestIsDepartmentApprover_NamesTheDepartmentConcerned(t *testing.T) {
	dept, other := uuid.New(), uuid.New()
	id := identity.Identity{Departments: map[uuid.UUID]identity.Level{dept: identity.LevelApprover, other: identity.LevelReviewer}}

	assert.True(t, IsDepartmentApprover(id, dept))
	assert.False(t, IsDepartmentApprover(id, other))
	assert.False(t, IsDepartmentApprover(id, uuid.New()))
}

func TestAdminRoles(t *testing.T) {
	assert.True(t, IsTenderAdmin(identity.Identity{Roles: []string{identity.RoleTenderAdmin}}))
	assert.False(t, IsTenderAdmin(identity.Identity{Roles: []string{identity.RoleTenantAdmin}}))
	assert.True(t, IsTenantAdmin(identity.Identity{Roles: []string{identity.RoleTenantAdmin}}))
	assert.True(t, IsTenantAdmin(identity.Identity{Roles: []string{identity.RoleTenantOwner}}))
	assert.False(t, IsTenantAdmin(identity.Identity{Roles: []string{identity.RoleTenderAdmin}}))
}
