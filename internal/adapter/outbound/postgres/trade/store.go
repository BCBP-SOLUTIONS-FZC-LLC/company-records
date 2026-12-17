// Package trade is the PostgreSQL store of the trade table (LLD §3.9).
package trade

import (
	"context"
	"errors"
	"fmt"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/trade/sqlcgen"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/trade"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

// nameIndex is the unique index of LLD §3.9 that holds the case-insensitive name rule.
const nameIndex = "trade_name_uq"

// Store reads through the transaction of the context when there is one, and through the pool otherwise. It writes only
// in a transaction.
type Store struct {
	pool *pgcommon.Pool
}

var _ port.TradeStore = (*Store)(nil)

func NewStore(pool *pgcommon.Pool) *Store { return &Store{pool: pool} }

func (s *Store) Insert(ctx context.Context, t trade.Trade) error {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return postgres.ErrNoTx
	}
	err := sqlcgen.New(tx).InsertTrade(ctx, sqlcgen.InsertTradeParams{
		ID: t.ID, TenantID: t.TenantID, Name: t.Name, RetiredAt: postgres.Stamp(t.RetiredAt), RecordVersion: t.RecordVersion,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	})
	return failed("insert trade", err)
}

func (s *Store) Get(ctx context.Context, tenantID, id uuid.UUID) (trade.Trade, error) {
	var row sqlcgen.Trade
	err := postgres.Exec(ctx, s.pool, func(db postgres.DBTX) (err error) {
		row, err = sqlcgen.New(db).GetTrade(ctx, sqlcgen.GetTradeParams{TenantID: tenantID, ID: id})
		return err
	})
	return of(row), failed("read trade", err)
}

func (s *Store) Lock(ctx context.Context, tenantID, id uuid.UUID) (trade.Trade, error) {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return trade.Trade{}, postgres.ErrNoTx
	}
	row, err := sqlcgen.New(tx).LockTrade(ctx, sqlcgen.LockTradeParams{TenantID: tenantID, ID: id})
	return of(row), failed("lock trade", err)
}

func (s *Store) Update(ctx context.Context, t trade.Trade) error {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return postgres.ErrNoTx
	}
	n, err := sqlcgen.New(tx).UpdateTrade(ctx, sqlcgen.UpdateTradeParams{
		TenantID: t.TenantID, ID: t.ID, Name: t.Name, RetiredAt: postgres.Stamp(t.RetiredAt), RecordVersion: t.RecordVersion,
		UpdatedAt: t.UpdatedAt, PreviousVersion: t.RecordVersion - 1,
	})
	if err != nil {
		return failed("update trade", err)
	}
	if n == 0 {
		return errcode.New(errcode.OptimisticLockConflict, "The trade changed since it was read.")
	}
	return nil
}

func (s *Store) List(ctx context.Context, tenantID uuid.UUID, q trade.ListQuery) ([]trade.Entry, error) {
	p := sqlcgen.ListTradesParams{TenantID: tenantID, IncludeRetired: q.IncludeRetired, RowLimit: int32(q.Limit) + 1} //nolint:gosec // the limit is 1 to 100
	if q.After != nil {
		p.AfterName = pgtype.Text{String: q.After.NameKey, Valid: true}
		p.AfterID = pgtype.UUID{Bytes: q.After.ID, Valid: true}
	}
	var rows []sqlcgen.ListTradesRow
	err := postgres.Exec(ctx, s.pool, func(db postgres.DBTX) (err error) {
		rows, err = sqlcgen.New(db).ListTrades(ctx, p)
		return err
	})
	if err != nil {
		return nil, failed("list trades", err)
	}
	out := make([]trade.Entry, len(rows))
	for i, r := range rows {
		out[i] = trade.Entry{Trade: of(sqlcgen.Trade{
			ID: r.ID, TenantID: r.TenantID, Name: r.Name, RetiredAt: r.RetiredAt, RecordVersion: r.RecordVersion,
			CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		}), NameKey: r.NameKey}
	}
	return out, nil
}

func (s *Store) Find(ctx context.Context, tenantID uuid.UUID, ids []uuid.UUID) ([]trade.Trade, error) {
	var rows []sqlcgen.Trade
	err := postgres.Exec(ctx, s.pool, func(db postgres.DBTX) (err error) {
		rows, err = sqlcgen.New(db).FindTrades(ctx, sqlcgen.FindTradesParams{TenantID: tenantID, Ids: postgres.UUIDStrings(ids)})
		return err
	})
	if err != nil {
		return nil, failed("find trades", err)
	}
	return all(rows), nil
}

func (s *Store) LockShared(ctx context.Context, tenantID uuid.UUID, ids []uuid.UUID) ([]trade.Trade, error) {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return nil, postgres.ErrNoTx
	}
	rows, err := sqlcgen.New(tx).LockTradesShared(ctx, sqlcgen.LockTradesSharedParams{TenantID: tenantID, Ids: postgres.UUIDStrings(ids)})
	if err != nil {
		return nil, failed("lock trades", err)
	}
	return all(rows), nil
}

// failed gives a database error its catalogue code where it has one.
func failed(what string, err error) error {
	var pe *pgconn.PgError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, pgcommon.ErrNoRows):
		return errcode.Wrap(errcode.TradeNotFound, "", err)
	case errors.As(err, &pe) && pe.ConstraintName == nameIndex && pgcommon.IsUniqueViolation(err):
		return errcode.Wrap(errcode.TradeNameTaken, "", err)
	}
	return fmt.Errorf("%s: %w", what, err)
}

func all(rows []sqlcgen.Trade) []trade.Trade {
	out := make([]trade.Trade, len(rows))
	for i, r := range rows {
		out[i] = of(r)
	}
	return out
}

func of(r sqlcgen.Trade) trade.Trade {
	return trade.Trade{
		ID: r.ID, TenantID: r.TenantID, Name: r.Name, RetiredAt: postgres.Instant(r.RetiredAt), RecordVersion: r.RecordVersion,
		CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC(),
	}
}
