// Package state reads the service's one state row (LLD §3.1).
package state

import (
	"context"
	"fmt"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/state/sqlcgen"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

type Store struct {
	pool *pgcommon.Pool
}

var _ port.RestoreEpoch = (*Store)(nil)

func NewStore(pool *pgcommon.Pool) *Store { return &Store{pool: pool} }

// Current reads the epoch in the transaction of ctx, so an event carries the epoch of the transaction that writes it
// (LLD §2.5 item 3).
func (s *Store) Current(ctx context.Context) (int64, error) {
	var epoch int32
	err := postgres.Exec(ctx, s.pool, func(db postgres.DBTX) (err error) {
		epoch, err = sqlcgen.New(db).GetRestoreEpoch(ctx)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("read the restore epoch: %w", err)
	}
	return int64(epoch), nil
}
