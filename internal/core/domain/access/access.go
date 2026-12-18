// Package access holds the role predicates of LLD §4.1.
package access

import (
	"bytes"
	"slices"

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

// MaintainsClientsByRole is the part of the client maintainers a role decides, with no department read (LLD §7.3).
func MaintainsClientsByRole(id identity.Identity) bool { return id.IsTenderAdmin() }

// MaintainsClients: a Tender/BD user or a Tender Admin changes the client register (LLD §4.6).
func (s SystemDepartments) MaintainsClients(id identity.Identity) bool {
	return MaintainsClientsByRole(id) || s.IsTenderBD(id)
}

// ReadsClientContactsByRole is the part of the contact readers a role decides, with no department read.
func ReadsClientContactsByRole(id identity.Identity) bool {
	return id.IsTenderAdmin() || id.IsTenantAdmin()
}

// ReadsClientContacts: a Tender/BD user, a Contracts user, a Tender Admin and a Tenant Admin read a client's contacts
// and correspondence addresses (LLD §4.6 item 1).
func (s SystemDepartments) ReadsClientContacts(id identity.Identity) bool {
	return ReadsClientContactsByRole(id) || s.IsTenderBD(id) || s.IsContracts(id)
}

// MaintainsTradesByRole is the part of the trade maintainers a role decides, with no department read (LLD §7.3).
func MaintainsTradesByRole(id identity.Identity) bool { return id.IsTenantAdmin() }

// MaintainsTrades: a Procurement approver or a Tenant Admin changes the trade list (LLD §2.8 item 1).
func (s SystemDepartments) MaintainsTrades(id identity.Identity) bool {
	return MaintainsTradesByRole(id) || s.IsProcurementApprover(id)
}

// MaintainsVendors: a Procurement user at any level changes the vendor register. No role does (LLD §4.7).
func (s SystemDepartments) MaintainsVendors(id identity.Identity) bool { return s.IsProcurement(id) }

// ReadsVendorContactsByRole is the part of the vendor contact readers a role decides, with no department read.
func ReadsVendorContactsByRole(id identity.Identity) bool { return id.IsTenantAdmin() }

// ReadsVendorContacts: a Procurement user and a Tenant Admin read a vendor's contacts and notes (LLD §4.7 item 1).
func (s SystemDepartments) ReadsVendorContacts(id identity.Identity) bool {
	return ReadsVendorContactsByRole(id) || s.IsProcurement(id)
}

// MaintainsLibraryItem: an approver of the item's department or a Tenant Admin changes a library item (LLD §4.8).
func MaintainsLibraryItem(id identity.Identity, dept uuid.UUID) bool {
	return id.IsTenantAdmin() || IsDepartmentApprover(id, dept)
}

// ApproverDepartments are the departments the caller approves in, in id order.
func ApproverDepartments(id identity.Identity) []uuid.UUID {
	var out []uuid.UUID
	for dept, level := range id.Departments {
		if level == identity.LevelApprover {
			out = append(out, dept)
		}
	}
	slices.SortFunc(out, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	return out
}

func IsTenderAdmin(id identity.Identity) bool { return id.IsTenderAdmin() }

func IsTenantAdmin(id identity.Identity) bool { return id.IsTenantAdmin() }
