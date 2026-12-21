package port

import (
	"context"

	"github.com/google/uuid"
)

type Protected struct {
	Table      string
	RowID      uuid.UUID
	Ciphertext string
}

// Encrypter is the tenant's erasure key in the key service (LLD §6.2).
type Encrypter interface {
	Encrypt(ctx context.Context, tenantID uuid.UUID, table string, rowID uuid.UUID, plaintext []byte) (string, error)
	Decrypt(ctx context.Context, tenantID uuid.UUID, items []Protected) ([][]byte, error)
	// Hash is the keyed hash of value under the given key version, written "v<n>:<digest>" (§6.2 item 4).
	Hash(ctx context.Context, tenantID uuid.UUID, keyVersion int, value string) (string, error)
	LatestKeyVersion(ctx context.Context, tenantID uuid.UUID) (int, error)
}
