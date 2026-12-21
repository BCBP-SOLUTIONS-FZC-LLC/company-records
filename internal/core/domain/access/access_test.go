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

func TestIsDepartmentApprover_AZeroDepartmentAdmitsNobody(t *testing.T) {
	id := identity.Identity{Departments: map[uuid.UUID]identity.Level{uuid.Nil: identity.LevelApprover}}

	assert.False(t, IsDepartmentApprover(id, uuid.Nil), "an approver entry for the zero id approves nothing")
}

func TestClientMaintainersAreTenderBDMembersAndTheTenderAdmin(t *testing.T) {
	sys := SystemDepartments{TenderBD: uuid.New(), Procurement: uuid.New(), Contracts: uuid.New()}
	member := func(dept uuid.UUID) identity.Identity {
		return identity.Identity{Departments: map[uuid.UUID]identity.Level{dept: identity.LevelPreparator}}
	}

	assert.True(t, sys.MaintainsClients(member(sys.TenderBD)))
	assert.True(t, sys.MaintainsClients(identity.Identity{Roles: []string{identity.RoleTenderAdmin}}))
	assert.False(t, sys.MaintainsClients(member(sys.Contracts)), "Contracts reads clients and does not change them")
	assert.False(t, sys.MaintainsClients(member(sys.Procurement)))
	assert.False(t, sys.MaintainsClients(identity.Identity{Roles: []string{identity.RoleTenantAdmin}}), "a Tenant Admin reads clients only")
	assert.True(t, MaintainsClientsByRole(identity.Identity{Roles: []string{identity.RoleTenderAdmin}}))
	assert.False(t, MaintainsClientsByRole(member(sys.TenderBD)))
}

func TestClientContactsAreReadByTenderBDContractsAndBothAdmins(t *testing.T) {
	sys := SystemDepartments{TenderBD: uuid.New(), Procurement: uuid.New(), Contracts: uuid.New()}
	member := func(dept uuid.UUID) identity.Identity {
		return identity.Identity{Departments: map[uuid.UUID]identity.Level{dept: identity.LevelReviewer}}
	}

	assert.True(t, sys.ReadsClientContacts(member(sys.TenderBD)))
	assert.True(t, sys.ReadsClientContacts(member(sys.Contracts)))
	assert.True(t, sys.ReadsClientContacts(identity.Identity{Roles: []string{identity.RoleTenderAdmin}}))
	assert.True(t, sys.ReadsClientContacts(identity.Identity{Roles: []string{identity.RoleTenantOwner}}))
	assert.False(t, sys.ReadsClientContacts(member(sys.Procurement)))
	assert.False(t, sys.ReadsClientContacts(identity.Identity{}))
	assert.True(t, ReadsClientContactsByRole(identity.Identity{Roles: []string{identity.RoleTenantAdmin}}))
	assert.False(t, ReadsClientContactsByRole(member(sys.Contracts)))
}

func TestTradeMaintainersAreProcurementApproversAndTheTenantAdmin(t *testing.T) {
	sys := SystemDepartments{Procurement: uuid.New(), TenderBD: uuid.New()}
	at := func(dept uuid.UUID, l identity.Level) identity.Identity {
		return identity.Identity{Departments: map[uuid.UUID]identity.Level{dept: l}}
	}

	assert.True(t, sys.MaintainsTrades(at(sys.Procurement, identity.LevelApprover)))
	assert.True(t, sys.MaintainsTrades(identity.Identity{Roles: []string{identity.RoleTenantOwner}}))
	assert.False(t, sys.MaintainsTrades(at(sys.Procurement, identity.LevelReviewer)), "a Procurement user below approver reads the list only")
	assert.False(t, sys.MaintainsTrades(at(sys.TenderBD, identity.LevelApprover)))
	assert.False(t, sys.MaintainsTrades(identity.Identity{Roles: []string{identity.RoleTenderAdmin}}))
	assert.True(t, MaintainsTradesByRole(identity.Identity{Roles: []string{identity.RoleTenantAdmin}}))
	assert.False(t, MaintainsTradesByRole(at(sys.Procurement, identity.LevelApprover)))
}

func TestVendorWritersAreProcurementMembersAtAnyLevelAndNoAdmin(t *testing.T) {
	sys := SystemDepartments{Procurement: uuid.New(), TenderBD: uuid.New()}
	at := func(dept uuid.UUID, l identity.Level) identity.Identity {
		return identity.Identity{Departments: map[uuid.UUID]identity.Level{dept: l}}
	}

	assert.True(t, sys.MaintainsVendors(at(sys.Procurement, identity.LevelPreparator)))
	assert.True(t, sys.MaintainsVendors(at(sys.Procurement, identity.LevelApprover)))
	assert.False(t, sys.MaintainsVendors(at(sys.TenderBD, identity.LevelApprover)))
	assert.False(t, sys.MaintainsVendors(identity.Identity{Roles: []string{identity.RoleTenantAdmin}}), "a Tenant Admin does not write vendors")
}

func TestVendorContactsAreReadByProcurementAndTheTenantAdmin(t *testing.T) {
	sys := SystemDepartments{Procurement: uuid.New(), Contracts: uuid.New()}
	at := func(dept uuid.UUID) identity.Identity {
		return identity.Identity{Departments: map[uuid.UUID]identity.Level{dept: identity.LevelPreparator}}
	}

	assert.True(t, sys.ReadsVendorContacts(at(sys.Procurement)))
	assert.True(t, sys.ReadsVendorContacts(identity.Identity{Roles: []string{identity.RoleTenantOwner}}))
	assert.False(t, sys.ReadsVendorContacts(at(sys.Contracts)))
	assert.False(t, sys.ReadsVendorContacts(identity.Identity{Roles: []string{identity.RoleTenderAdmin}}))
	assert.True(t, ReadsVendorContactsByRole(identity.Identity{Roles: []string{identity.RoleTenantAdmin}}))
	assert.False(t, ReadsVendorContactsByRole(at(sys.Procurement)))
}

func TestAdminRoles(t *testing.T) {
	assert.True(t, IsTenderAdmin(identity.Identity{Roles: []string{identity.RoleTenderAdmin}}))
	assert.False(t, IsTenderAdmin(identity.Identity{Roles: []string{identity.RoleTenantAdmin}}))
	assert.True(t, IsTenantAdmin(identity.Identity{Roles: []string{identity.RoleTenantAdmin}}))
	assert.True(t, IsTenantAdmin(identity.Identity{Roles: []string{identity.RoleTenantOwner}}))
	assert.False(t, IsTenantAdmin(identity.Identity{Roles: []string{identity.RoleTenderAdmin}}))
}

func TestLibraryItemIsMaintainedByAnApproverOfItsDepartmentAndTheTenantAdmin(t *testing.T) {
	dept, other := uuid.New(), uuid.New()
	at := func(d uuid.UUID, l identity.Level) identity.Identity {
		return identity.Identity{Departments: map[uuid.UUID]identity.Level{d: l}}
	}

	assert.True(t, MaintainsLibraryItem(at(dept, identity.LevelApprover), dept))
	assert.False(t, MaintainsLibraryItem(at(dept, identity.LevelReviewer), dept))
	assert.False(t, MaintainsLibraryItem(at(other, identity.LevelApprover), dept))
	assert.True(t, MaintainsLibraryItem(identity.Identity{Roles: []string{identity.RoleTenantOwner}}, dept))
	assert.False(t, MaintainsLibraryItem(identity.Identity{Roles: []string{identity.RoleTenderAdmin}}, dept))
}

func TestApproverDepartmentsAreTheOnesTheCallerApprovesInInIDOrder(t *testing.T) {
	low, high := uuid.MustParse("00000000-0000-7000-8000-000000000001"), uuid.MustParse("00000000-0000-7000-8000-000000000002")
	id := identity.Identity{Departments: map[uuid.UUID]identity.Level{
		high: identity.LevelApprover, low: identity.LevelApprover, uuid.New(): identity.LevelReviewer,
	}}

	assert.Equal(t, []uuid.UUID{low, high}, ApproverDepartments(id))
	assert.Empty(t, ApproverDepartments(identity.Identity{}))
}
