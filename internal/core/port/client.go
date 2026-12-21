package port

import (
	"context"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
)

// ClientStore reads and writes the client table (LLD §3.2). A write runs in the transaction of ctx and every query
// filters by tenant. A missing client answers CLIENT_NOT_FOUND.
type ClientStore interface {
	// Insert adds a client. A name another client of the tenant holds, ignoring case, answers CLIENT_NAME_TAKEN.
	Insert(ctx context.Context, c client.Client) error
	Get(ctx context.Context, tenantID, id uuid.UUID) (client.Client, error)
	// Lock reads a client and holds its row until the transaction ends.
	Lock(ctx context.Context, tenantID, id uuid.UUID) (client.Client, error)
	// LockShared reads a client and holds a shared lock on its row until the transaction ends, so an archive waits for
	// the write that names the client or the write sees the archive (LLD §2.5 item 7).
	LockShared(ctx context.Context, tenantID, id uuid.UUID) (client.Client, error)
	// Update writes every field of c, whose RecordVersion is the new one; it applies only to the row at the version before.
	// A name another client holds answers CLIENT_NAME_TAKEN.
	Update(ctx context.Context, c client.Client) error
	// List reads one more than q.Limit clients in name order, so the caller sees whether a page follows.
	List(ctx context.Context, tenantID uuid.UUID, q client.ListQuery) ([]client.Entry, error)
}

// Record kinds of contact_lookup (LLD §3.3).
const (
	KindClient = "client"
	KindVendor = "vendor"
)

// ContactLookup holds the keyed hashes of a record's contact addresses (LLD §2.3 item 1).
type ContactLookup interface {
	// Replace makes hashes the whole lookup of one record, in the transaction of ctx.
	Replace(ctx context.Context, tenantID uuid.UUID, kind string, recordID uuid.UUID, hashes []string) error
}

// RecordRef names a client or a vendor.
type RecordRef struct {
	Kind string
	ID   uuid.UUID
}

// ContactFinder reads the contact hashes to find the records that name a person (LLD §2.3 items 3 and 4).
type ContactFinder interface {
	// KeyVersions are the key versions of the tenant's held hashes, lowest first.
	KeyVersions(ctx context.Context, tenantID uuid.UUID) ([]int, error)
	// Find gives each client and vendor that holds any of hashes once, clients first, each kind in id order.
	Find(ctx context.Context, tenantID uuid.UUID, hashes []string) ([]RecordRef, error)
}

// RestoreEpoch reads the restore epoch of service_state (LLD §2.5).
type RestoreEpoch interface {
	Current(ctx context.Context) (int64, error)
}
