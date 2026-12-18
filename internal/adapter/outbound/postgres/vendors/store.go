// Package vendors is the PostgreSQL store of the vendor table and its trade links (LLD §3.4).
package vendors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/vendors/sqlcgen"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/vendor"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

// nameIndex is the unique index of LLD §3.4 that holds the case-insensitive name rule.
const nameIndex = "vendor_name_uq"

// Store reads through the transaction of the context when there is one, and through the pool otherwise. It writes only
// in a transaction.
type Store struct {
	pool *pgcommon.Pool
}

var _ port.VendorStore = (*Store)(nil)

func NewStore(pool *pgcommon.Pool) *Store { return &Store{pool: pool} }

func (s *Store) Insert(ctx context.Context, v vendor.Vendor) error {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return postgres.ErrNoTx
	}
	approvals, until, err := columns(v)
	if err != nil {
		return err
	}
	q := sqlcgen.New(tx)
	err = q.InsertVendor(ctx, sqlcgen.InsertVendorParams{
		ID: v.ID, TenantID: v.TenantID, Name: v.Name, ErpReference: postgres.Text(v.ERPReference), ClientApprovals: approvals,
		PrequalifiedUntil: until, DocumentIds: ids(v.DocumentIDs), ArchivedAt: postgres.Stamp(v.ArchivedAt),
		Protected: postgres.Ciphertext(v.Ciphertext), RecordVersion: v.RecordVersion, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
	})
	if err != nil {
		return failed("insert vendor", err)
	}
	return failed("link vendor trades", q.InsertVendorTrades(ctx, sqlcgen.InsertVendorTradesParams{TenantID: v.TenantID, VendorID: v.ID, TradeIds: ids(v.TradeIDs())}))
}

func (s *Store) Get(ctx context.Context, tenantID, id uuid.UUID) (vendor.Vendor, error) {
	var row sqlcgen.GetVendorRow
	err := postgres.Exec(ctx, s.pool, func(db postgres.DBTX) (err error) {
		row, err = sqlcgen.New(db).GetVendor(ctx, sqlcgen.GetVendorParams{TenantID: tenantID, ID: id})
		return err
	})
	if err != nil {
		return vendor.Vendor{}, failed("read vendor", err)
	}
	return of(row)
}

func (s *Store) Lock(ctx context.Context, tenantID, id uuid.UUID) (vendor.Vendor, error) {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return vendor.Vendor{}, postgres.ErrNoTx
	}
	row, err := sqlcgen.New(tx).LockVendor(ctx, sqlcgen.LockVendorParams{TenantID: tenantID, ID: id})
	if err != nil {
		return vendor.Vendor{}, failed("lock vendor", err)
	}
	return of(sqlcgen.GetVendorRow(row))
}

func (s *Store) Update(ctx context.Context, v vendor.Vendor) error {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return postgres.ErrNoTx
	}
	approvals, until, err := columns(v)
	if err != nil {
		return err
	}
	q := sqlcgen.New(tx)
	n, err := q.UpdateVendor(ctx, sqlcgen.UpdateVendorParams{
		TenantID: v.TenantID, ID: v.ID, Name: v.Name, ErpReference: postgres.Text(v.ERPReference), ClientApprovals: approvals,
		PrequalifiedUntil: until, DocumentIds: ids(v.DocumentIDs), ArchivedAt: postgres.Stamp(v.ArchivedAt),
		Protected: postgres.Ciphertext(v.Ciphertext), RecordVersion: v.RecordVersion, UpdatedAt: v.UpdatedAt, PreviousVersion: v.RecordVersion - 1,
	})
	if err != nil {
		return failed("update vendor", err)
	}
	if n == 0 {
		return errcode.New(errcode.OptimisticLockConflict, "The vendor changed since it was read.")
	}
	trades := ids(v.TradeIDs())
	if err := q.DeleteVendorTradesExcept(ctx, sqlcgen.DeleteVendorTradesExceptParams{TenantID: v.TenantID, VendorID: v.ID, TradeIds: trades}); err != nil {
		return failed("unlink vendor trades", err)
	}
	return failed("link vendor trades", q.InsertVendorTrades(ctx, sqlcgen.InsertVendorTradesParams{TenantID: v.TenantID, VendorID: v.ID, TradeIds: trades}))
}

func (s *Store) List(ctx context.Context, tenantID uuid.UUID, q vendor.ListQuery) ([]vendor.Entry, error) {
	p := sqlcgen.ListVendorsParams{
		TenantID: tenantID, IncludeArchived: q.IncludeArchived, Prefix: pgtype.Text{String: q.Prefix, Valid: q.Prefix != ""},
		Approval: pgtype.Text{String: q.Approval, Valid: q.Approval != ""}, RowLimit: int32(q.Limit) + 1, //nolint:gosec // the limit is 1 to 100
	}
	if q.TradeID != nil {
		p.TradeID = pgtype.UUID{Bytes: *q.TradeID, Valid: true}
	}
	if q.ClientID != nil {
		p.ClientID = pgtype.Text{String: q.ClientID.String(), Valid: true}
	}
	if q.After != nil {
		p.AfterName = pgtype.Text{String: q.After.NameKey, Valid: true}
		p.AfterID = pgtype.UUID{Bytes: q.After.ID, Valid: true}
	}
	var rows []sqlcgen.ListVendorsRow
	err := postgres.Exec(ctx, s.pool, func(db postgres.DBTX) (err error) {
		rows, err = sqlcgen.New(db).ListVendors(ctx, p)
		return err
	})
	if err != nil {
		return nil, failed("list vendors", err)
	}
	out := make([]vendor.Entry, len(rows))
	for i, r := range rows {
		v, err := of(sqlcgen.GetVendorRow{
			ID: r.ID, TenantID: r.TenantID, Name: r.Name, ErpReference: r.ErpReference, ClientApprovals: r.ClientApprovals,
			PrequalifiedUntil: r.PrequalifiedUntil, PrequalificationDocumentIds: r.PrequalificationDocumentIds, ArchivedAt: r.ArchivedAt,
			Protected: r.Protected, RecordVersion: r.RecordVersion, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Trades: r.Trades,
		})
		if err != nil {
			return nil, err
		}
		out[i] = vendor.Entry{Vendor: v, NameKey: r.NameKey}
	}
	return out, nil
}

var _ port.VendorPager = (*Store)(nil)

func (s *Store) ListAfter(ctx context.Context, tenantID uuid.UUID, after *uuid.UUID, limit int) ([]vendor.Vendor, error) {
	p := sqlcgen.ListVendorsAfterParams{TenantID: tenantID, AfterID: postgres.UUIDOf(after), RowLimit: int32(limit)} //nolint:gosec // the limit is a page size
	var rows []sqlcgen.Vendor
	err := postgres.Exec(ctx, s.pool, func(db postgres.DBTX) (err error) {
		rows, err = sqlcgen.New(db).ListVendorsAfter(ctx, p)
		return err
	})
	if err != nil {
		return nil, failed("list vendors after", err)
	}
	out := make([]vendor.Vendor, len(rows))
	for i, r := range rows {
		out[i], err = of(sqlcgen.GetVendorRow{
			ID: r.ID, TenantID: r.TenantID, Name: r.Name, ErpReference: r.ErpReference, ClientApprovals: r.ClientApprovals,
			PrequalifiedUntil: r.PrequalifiedUntil, PrequalificationDocumentIds: r.PrequalificationDocumentIds, ArchivedAt: r.ArchivedAt,
			Protected: r.Protected, RecordVersion: r.RecordVersion, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Trades: noTrades,
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// noTrades is the trades column of a vendor read without them.
var noTrades = json.RawMessage("[]")

func (s *Store) MissingClients(ctx context.Context, tenantID uuid.UUID, want []uuid.UUID) ([]uuid.UUID, error) {
	var found []uuid.UUID
	err := postgres.Exec(ctx, s.pool, func(db postgres.DBTX) (err error) {
		found, err = sqlcgen.New(db).FindClientIDs(ctx, sqlcgen.FindClientIDsParams{TenantID: tenantID, Ids: ids(want)})
		return err
	})
	if err != nil {
		return nil, failed("find clients", err)
	}
	have := make(map[uuid.UUID]bool, len(found))
	for _, id := range found {
		have[id] = true
	}
	var missing []uuid.UUID
	for _, id := range want {
		if !have[id] {
			missing = append(missing, id)
		}
	}
	return missing, nil
}

// failed gives a database error its catalogue code where it has one.
func failed(what string, err error) error {
	var pe *pgconn.PgError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, pgcommon.ErrNoRows):
		return errcode.Wrap(errcode.VendorNotFound, "", err)
	case errors.As(err, &pe) && pe.ConstraintName == nameIndex && pgcommon.IsUniqueViolation(err):
		return errcode.Wrap(errcode.VendorNameTaken, "", err)
	}
	return fmt.Errorf("%s: %w", what, err)
}

func ids(in []uuid.UUID) []string { return postgres.UUIDStrings(in) }

// columns are the stored forms of a vendor's approvals and its date.
func columns(v vendor.Vendor) (json.RawMessage, pgtype.Date, error) {
	approvals := v.ClientApprovals
	if approvals == nil {
		approvals = map[string]string{}
	}
	raw, _ := json.Marshal(approvals) // a map of strings always encodes
	if v.PrequalifiedUntil == nil {
		return raw, pgtype.Date{}, nil
	}
	day, err := time.Parse(vendor.DateLayout, *v.PrequalifiedUntil)
	if err != nil {
		return nil, pgtype.Date{}, fmt.Errorf("prequalified_until %q: %w", *v.PrequalifiedUntil, err)
	}
	return raw, pgtype.Date{Time: day, Valid: true}, nil
}

// tradeRow is one entry of the trades a vendor is read with.
type tradeRow struct {
	ID      uuid.UUID `json:"id"`
	Name    string    `json:"name"`
	Retired bool      `json:"retired"`
}

func of(r sqlcgen.GetVendorRow) (vendor.Vendor, error) {
	var approvals map[string]string
	var rows []tradeRow
	if err := json.Unmarshal(r.ClientApprovals, &approvals); err != nil {
		return vendor.Vendor{}, fmt.Errorf("read client approvals: %w", err)
	}
	if err := json.Unmarshal(r.Trades, &rows); err != nil {
		return vendor.Vendor{}, fmt.Errorf("read vendor trades: %w", err)
	}
	trades := make([]vendor.TradeRef, len(rows))
	for i, t := range rows {
		trades[i] = vendor.TradeRef{ID: t.ID, Name: t.Name, Retired: t.Retired}
	}
	vendor.SortTrades(trades)
	v := vendor.Vendor{
		ID: r.ID, TenantID: r.TenantID, Name: r.Name, ERPReference: postgres.TextPtr(r.ErpReference), Trades: trades,
		ClientApprovals: approvals, DocumentIDs: r.PrequalificationDocumentIds, ArchivedAt: postgres.Instant(r.ArchivedAt),
		Ciphertext: r.Protected.String, RecordVersion: r.RecordVersion, CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC(),
	}
	if r.PrequalifiedUntil.Valid {
		day := r.PrequalifiedUntil.Time.Format(vendor.DateLayout)
		v.PrequalifiedUntil = &day
	}
	return v, nil
}
