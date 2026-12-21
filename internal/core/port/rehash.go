package port

import (
	"context"

	"github.com/google/uuid"
)

// TenantHashVersions is a tenant with the key versions its contact hashes carry, lowest first.
type TenantHashVersions struct {
	TenantID    uuid.UUID
	KeyVersions []int
}

// HashVersionClaimer lists tenants by the key versions of their hashes across tenants (LLD §7.1 item 2).
type HashVersionClaimer interface {
	// ClaimKeyVersions reads at most limit tenants whose id is above after, in id order. A tenant that is closed or holds
	// no hash is left out. A nil after starts at the first.
	ClaimKeyVersions(ctx context.Context, after *uuid.UUID, limit int) ([]TenantHashVersions, error)
}

// StaleRecord is a record that holds a hash of another key version, with what the re-hash needs to read it.
type StaleRecord struct {
	Ref           RecordRef
	RecordVersion int64
	Ciphertext    string
}

// StaleRecordStore reads and locks the records the re-hash works on. Each call runs in the transaction of ctx.
type StaleRecordStore interface {
	// StaleRecords reads at most limit records of kind whose id is above after, in id order, that hold a hash not written
	// under keyVersion. A nil after starts at the first.
	StaleRecords(ctx context.Context, tenantID uuid.UUID, kind string, keyVersion int, after *uuid.UUID, limit int) ([]StaleRecord, error)
	// LockVersion holds the record's row until the transaction ends and gives its record version. Found is false when the
	// record is gone.
	LockVersion(ctx context.Context, tenantID uuid.UUID, ref RecordRef) (version int64, found bool, err error)
}
