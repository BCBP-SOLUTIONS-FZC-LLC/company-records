package port

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/library"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/vendor"
)

// Snapshotter runs a read in one repeatable-read transaction of the tenant, so every query of it sees the same state.
type Snapshotter interface {
	RunInSnapshot(ctx context.Context, tenantID uuid.UUID, fn func(ctx context.Context) error) error
}

// ClientPager reads every client of a tenant in id order for the records read (contract §4.3).
type ClientPager interface {
	// ListAfter reads at most limit clients whose id is above after, archived ones included. A nil after starts at the
	// first.
	ListAfter(ctx context.Context, tenantID uuid.UUID, after *uuid.UUID, limit int) ([]client.Client, error)
}

// VendorPager reads every vendor of a tenant in id order for the records read. A vendor comes without its trades.
type VendorPager interface {
	ListAfter(ctx context.Context, tenantID uuid.UUID, after *uuid.UUID, limit int) ([]vendor.Vendor, error)
}

// LibraryVersionPager reads every version of every library item of a tenant in version id order for the records read,
// retired ones included. Each is returned with its item.
type LibraryVersionPager interface {
	VersionsAfter(ctx context.Context, tenantID uuid.UUID, after *uuid.UUID, limit int) ([]library.Entry, error)
}

// The tables of the tenant deletion in the order it empties them (LLD §2.7 item 3).
const (
	TableLibraryVersions = "library_item_version"
	TableLibraryItems    = "library_item"
	TableContactHashes   = "contact_lookup"
	TableVendorTrades    = "vendor_trade"
	TableClients         = "client"
	TableVendors         = "vendor"
	TableTrades          = "trade"
	TableIdempotencyKeys = "idempotency_key"
	TableOutboxEvents    = "outbox_events"
	TableDeadLetters     = "outbox_dead_letters"
)

// DeletionOrder lists the tables of the tenant deletion, first to last.
func DeletionOrder() []string {
	return []string{
		TableLibraryVersions, TableLibraryItems, TableContactHashes, TableVendorTrades, TableClients, TableVendors, TableTrades,
		TableIdempotencyKeys, TableOutboxEvents, TableDeadLetters,
	}
}

// TenantDeletion closes a tenant and empties its tables (LLD §2.7, §9.2).
type TenantDeletion interface {
	// Close takes the tenant's write lock exclusively, waiting at most two seconds, then records the closure at the given
	// instant. It runs in the transaction of ctx and answers whether the closure row is new. A lock that stays held
	// answers SERVICE_UNAVAILABLE.
	Close(ctx context.Context, tenantID uuid.UUID, at time.Time) (bool, error)
	// DeleteBatch deletes at most limit rows of the tenant from table, which is one of DeletionOrder, and answers how many
	// went. It runs in the transaction of ctx, which holds the deletion role. The outbox tables lose only the rows no
	// relay has published; TableOutboxEvents loses all of them at once, whatever the limit.
	DeleteBatch(ctx context.Context, tenantID uuid.UUID, table string, limit int) (int, error)
}
