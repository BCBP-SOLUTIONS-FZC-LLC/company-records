package contact

import (
	"context"
	"fmt"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/contact/sqlcgen"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

// Finder reads the hashes through the transaction of the context when there is one, and through the pool otherwise.
type Finder struct {
	pool *pgcommon.Pool
}

var _ port.ContactFinder = (*Finder)(nil)

func NewFinder(pool *pgcommon.Pool) *Finder { return &Finder{pool: pool} }

func (f *Finder) KeyVersions(ctx context.Context, tenantID uuid.UUID) ([]int, error) {
	var rows []int32
	err := postgres.Exec(ctx, f.pool, func(db postgres.DBTX) (err error) {
		rows, err = sqlcgen.New(db).ContactKeyVersions(ctx, tenantID)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("read contact key versions: %w", err)
	}
	out := make([]int, len(rows))
	for i, v := range rows {
		out[i] = int(v)
	}
	return out, nil
}

func (f *Finder) Find(ctx context.Context, tenantID uuid.UUID, hashes []string) ([]port.RecordRef, error) {
	if len(hashes) == 0 {
		return nil, nil
	}
	var rows []sqlcgen.FindContactRecordsRow
	err := postgres.Exec(ctx, f.pool, func(db postgres.DBTX) (err error) {
		rows, err = sqlcgen.New(db).FindContactRecords(ctx, sqlcgen.FindContactRecordsParams{TenantID: tenantID, Hashes: hashes})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("find contact records: %w", err)
	}
	out := make([]port.RecordRef, len(rows))
	for i, r := range rows {
		out[i] = port.RecordRef{Kind: r.RecordKind, ID: r.RecordID}
	}
	return out, nil
}
