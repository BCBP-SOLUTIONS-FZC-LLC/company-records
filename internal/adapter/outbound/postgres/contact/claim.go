package contact

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/contact/sqlcgen"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

// Claimer lists the tenants that hold contact hashes with the key versions the hashes carry, across tenants, through the
// claim function of LLD §7.1.
type Claimer struct {
	pool *pgcommon.Pool
}

var _ port.HashVersionClaimer = (*Claimer)(nil)

func NewClaimer(pool *pgcommon.Pool) *Claimer { return &Claimer{pool: pool} }

func (c *Claimer) ClaimKeyVersions(ctx context.Context, after *uuid.UUID, limit int) ([]port.TenantHashVersions, error) {
	arg := sqlcgen.ClaimHashKeyVersionsParams{PageSize: int32(limit)} //nolint:gosec // a page size is small
	if after != nil {
		arg.After = pgtype.UUID{Bytes: *after, Valid: true}
	}
	var rows []sqlcgen.ClaimHashKeyVersionsRow
	err := postgres.Exec(ctx, c.pool, func(db postgres.DBTX) (err error) {
		rows, err = sqlcgen.New(db).ClaimHashKeyVersions(ctx, arg)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("claim hash key versions: %w", err)
	}
	out := make([]port.TenantHashVersions, len(rows))
	for i, r := range rows {
		versions, err := parseKeyVersions(r.KeyVersions)
		if err != nil {
			return nil, fmt.Errorf("tenant %s: %w", r.TenantID, err)
		}
		out[i] = port.TenantHashVersions{TenantID: r.TenantID, KeyVersions: versions}
	}
	return out, nil
}

// parseKeyVersions reads the "v<n>" prefixes of the claim into numbers, in numeric order.
func parseKeyVersions(prefixes []string) ([]int, error) {
	out := make([]int, len(prefixes))
	for i, p := range prefixes {
		n, err := strconv.Atoi(strings.TrimPrefix(p, "v"))
		if err != nil {
			return nil, fmt.Errorf("key version %q: %w", p, err)
		}
		out[i] = n
	}
	slices.Sort(out)
	return out, nil
}
