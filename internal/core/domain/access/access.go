// Package access holds the role predicates of LLD §4.1.
package access

import (
	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
)

// The Catalog codes of the system departments.
const (
	CodeTenderBD    = "TENDER_BD"
	CodeProcurement = "PROCUREMENT"
	CodeContracts   = "CONTRACTS"
)

// SystemDepartments are the ids the Catalog resolves for the three system departments of the tenant.
type SystemDepartments struct {
	TenderBD    uuid.UUID
	Procurement uuid.UUID
	Contracts   uuid.UUID
}

func member(id identity.Identity, dept uuid.UUID) bool {
	return dept != uuid.Nil && id.LevelIn(dept) != identity.LevelNone
}

func (s SystemDepartments) IsTenderBD(id identity.Identity) bool    { return member(id, s.TenderBD) }
func (s SystemDepartments) IsProcurement(id identity.Identity) bool { return member(id, s.Procurement) }
func (s SystemDepartments) IsContracts(id identity.Identity) bool   { return member(id, s.Contracts) }

func (s SystemDepartments) IsProcurementApprover(id identity.Identity) bool {
	return s.Procurement != uuid.Nil && IsDepartmentApprover(id, s.Procurement)
}

func IsDepartmentApprover(id identity.Identity, dept uuid.UUID) bool {
	return id.LevelIn(dept) == identity.LevelApprover
}

func IsTenderAdmin(id identity.Identity) bool { return id.IsTenderAdmin() }

func IsTenantAdmin(id identity.Identity) bool { return id.IsTenantAdmin() }
