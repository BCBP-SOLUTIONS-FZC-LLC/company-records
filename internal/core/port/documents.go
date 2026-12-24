package port

import (
	"context"

	"github.com/google/uuid"
)

// PurposeVendorPrequalification is the tenant purpose of a document version behind a vendor's prequalification.
const PurposeVendorPrequalification = "vendor_prequalification"

// PurposeLibraryItem is the tenant purpose of a document version behind a library item.
const PurposeLibraryItem = "library_item"

// DocumentChecker asks the Tender Service whether tenant-level document versions may be named for a purpose (LLD §4.5,
// contract §5.1). It runs before the transaction of a write and never inside one.
type DocumentChecker interface {
	// Check answers nil when every version passes. A version that fails answers DOCUMENT_REFERENCE_INVALID listing
	// the ids, a version whose malware scan still runs answers DOCUMENT_SCAN_PENDING unless another one fails, and a
	// Tender Service that does not answer, answers 401 or 403, or does not say how a scan ended answers
	// DOCUMENT_CHECK_UNAVAILABLE.
	Check(ctx context.Context, tenantID uuid.UUID, purpose string, ids []uuid.UUID) error
}
