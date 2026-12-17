// Package admit decides whether a caller may do what a route does, by role first and by department when the role does
// not decide (LLD §7.3).
package admit

import (
	"context"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/access"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

// Decide asks the role first and the Catalog only when the role does not decide. A nil byRole always asks the Catalog.
func Decide(ctx context.Context, depts port.Departments, id identity.Identity, byRole func(identity.Identity) bool, byDepartment func(access.SystemDepartments, identity.Identity) bool) (bool, error) {
	if byRole != nil && byRole(id) {
		return true, nil
	}
	sys, err := depts.Resolve(ctx, id.TenantID)
	if err != nil {
		return false, err
	}
	return byDepartment(sys, id), nil
}
