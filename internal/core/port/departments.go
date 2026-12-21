package port

import (
	"context"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/access"
)

// Departments resolves the ids of the three system departments of a tenant through the Catalog (LLD §4.1 item 2).
type Departments interface {
	Resolve(ctx context.Context, tenantID uuid.UUID) (access.SystemDepartments, error)
	// Has reports whether the id names a department of the tenant (LLD §4.8 item 6).
	Has(ctx context.Context, tenantID, departmentID uuid.UUID) (bool, error)
}
