package port

import (
	"context"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/vendor"
)

// VendorStore reads and writes the vendor table and its trade links (LLD §3.4). A write runs in the transaction of ctx
// and every query filters by tenant. A missing vendor answers VENDOR_NOT_FOUND. A vendor is read with its trades by
// name, in one query.
type VendorStore interface {
	// Insert adds a vendor and its trade links. A name another vendor of the tenant holds, ignoring case, answers
	// VENDOR_NAME_TAKEN.
	Insert(ctx context.Context, v vendor.Vendor) error
	Get(ctx context.Context, tenantID, id uuid.UUID) (vendor.Vendor, error)
	// Lock reads a vendor and holds its row until the transaction ends.
	Lock(ctx context.Context, tenantID, id uuid.UUID) (vendor.Vendor, error)
	// Update writes every field of v and makes its trades the links of the vendor; v.RecordVersion is the new version
	// and the write applies only to the row at the version before. A name another vendor holds answers VENDOR_NAME_TAKEN.
	Update(ctx context.Context, v vendor.Vendor) error
	// List reads one more than q.Limit vendors in name order, so the caller sees whether a page follows.
	List(ctx context.Context, tenantID uuid.UUID, q vendor.ListQuery) ([]vendor.Entry, error)
	// MissingClients are the ids that name no client of the tenant, archived clients included.
	MissingClients(ctx context.Context, tenantID uuid.UUID, ids []uuid.UUID) ([]uuid.UUID, error)
}
