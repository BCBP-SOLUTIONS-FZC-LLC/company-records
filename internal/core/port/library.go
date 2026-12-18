package port

import (
	"context"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/library"
)

// LibraryStore reads and writes the library_item and library_item_version tables (LLD §3.5, §3.6). A write runs in the
// transaction of ctx and every query filters by tenant. A missing item answers LIBRARY_ITEM_NOT_FOUND. An entry is an
// item with one of its versions.
type LibraryStore interface {
	// Insert adds an item and its first version. An item already made for the same source content version adds nothing
	// and answers false.
	Insert(ctx context.Context, item library.Item, first library.Version) (bool, error)
	// Get reads an item with its current version.
	Get(ctx context.Context, tenantID, id uuid.UUID) (library.Entry, error)
	// Lock reads an item and holds its row until the transaction ends.
	Lock(ctx context.Context, tenantID, id uuid.UUID) (library.Item, error)
	// BySource reads the item made for a source content version, with its first version.
	BySource(ctx context.Context, tenantID, sourceContentVersionID uuid.UUID) (library.Entry, error)
	// Version reads one version with the item as it stands now.
	Version(ctx context.Context, tenantID, versionID uuid.UUID) (library.Entry, error)
	// InsertVersion adds the next version of an item, which moves the item's current fields. A number the item has
	// already passed answers OPTIMISTIC_LOCK_CONFLICT.
	InsertVersion(ctx context.Context, v library.Version) error
	// List reads one more than q.Limit items in id order, so the caller sees whether a page follows.
	List(ctx context.Context, tenantID uuid.UUID, q library.ListQuery) ([]library.Entry, error)
	// Versions reads one more than q.Limit versions of an item, newest first.
	Versions(ctx context.Context, tenantID, itemID uuid.UUID, q library.VersionQuery) ([]library.Version, error)
	// Expiring reads one more than q.Limit items that are not retired and expire by the window of their kind, soonest
	// first.
	Expiring(ctx context.Context, tenantID uuid.UUID, q library.ExpiryQuery) ([]library.Entry, error)
}
