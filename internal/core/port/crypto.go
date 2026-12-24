package port

import (
	"context"
	"errors"

	"github.com/google/uuid"
)

type Protected struct {
	Table      string
	RowID      uuid.UUID
	Ciphertext string
}

// ErrDamagedValue marks a failed decrypt of a stored value that will never open: it was altered, or moved from its
// row. A run over many records passes over such a record; every other failure stops it.
var ErrDamagedValue = errors.New("the stored value is damaged")

// Encrypter is the tenant's erasure key in the key service (LLD §6.2).
type Encrypter interface {
	Encrypt(ctx context.Context, tenantID uuid.UUID, table string, rowID uuid.UUID, plaintext []byte) (string, error)
	Decrypt(ctx context.Context, tenantID uuid.UUID, items []Protected) ([][]byte, error)
	// Hash is the keyed hash of value under the given key version, written "v<n>:<digest>" (§6.2 item 4).
	Hash(ctx context.Context, tenantID uuid.UUID, keyVersion int, value string) (string, error)
	LatestKeyVersion(ctx context.Context, tenantID uuid.UUID) (int, error)
}
