// Package contact is the PostgreSQL store of the contact hashes of contact_lookup (LLD §3.3).
package contact

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/contact/sqlcgen"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

type Store struct{}

var _ port.ContactLookup = (*Store)(nil)

func NewStore() *Store { return &Store{} }

// Replace deletes the record's hashes and inserts the given ones, in the transaction of ctx (LLD §2.3 item 1).
func (s *Store) Replace(ctx context.Context, tenantID uuid.UUID, kind string, recordID uuid.UUID, hashes []string) error {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return postgres.ErrNoTx
	}
	q := sqlcgen.New(tx)
	if err := q.DeleteContactLookup(ctx, sqlcgen.DeleteContactLookupParams{TenantID: tenantID, RecordKind: kind, RecordID: recordID}); err != nil {
		return fmt.Errorf("delete contact hashes: %w", err)
	}
	if len(hashes) == 0 {
		return nil
	}
	if err := q.InsertContactLookup(ctx, sqlcgen.InsertContactLookupParams{TenantID: tenantID, RecordKind: kind, RecordID: recordID, Hashes: hashes}); err != nil {
		return fmt.Errorf("insert contact hashes: %w", err)
	}
	return nil
}
