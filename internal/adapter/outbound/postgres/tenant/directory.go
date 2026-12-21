package tenant

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/tenant/sqlcgen"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

// Directory lists the tenants of the database through the claim function and reads a tenant's closure (LLD §9.1
// step 4). It reads through the transaction of the context when there is one, and through the pool otherwise.
type Directory struct {
	pool *postgres.Pool
}

var _ port.TenantDirectory = (*Directory)(nil)

func NewDirectory(pool *postgres.Pool) *Directory { return &Directory{pool: pool} }

func (d *Directory) Tenants(ctx context.Context, after *uuid.UUID, limit int) ([]uuid.UUID, error) {
	arg := sqlcgen.ClaimTenantsParams{PageSize: int32(limit)} //nolint:gosec // a page size is small
	if after != nil {
		arg.After = pgtype.UUID{Bytes: *after, Valid: true}
	}
	var rows []uuid.UUID
	err := postgres.Exec(ctx, d.pool, func(db postgres.DBTX) (err error) {
		rows, err = sqlcgen.New(db).ClaimTenants(ctx, arg)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("claim tenants: %w", err)
	}
	return rows, nil
}

func (d *Directory) Closed(ctx context.Context, tenantID uuid.UUID) (bool, error) {
	var closed bool
	err := postgres.Exec(ctx, d.pool, func(db postgres.DBTX) (err error) {
		closed, err = sqlcgen.New(db).TenantClosed(ctx, tenantID)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("read the closure: %w", err)
	}
	return closed, nil
}
