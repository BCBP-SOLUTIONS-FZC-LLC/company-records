// Package library is the PostgreSQL store of the library item and library item version tables (LLD §3.5, §3.6).
package library

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/library/sqlcgen"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/library"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

// Store reads through the transaction of the context when there is one, and through the pool otherwise. It writes only
// in a transaction.
type Store struct {
	pool *pgcommon.Pool
}

var _ port.LibraryStore = (*Store)(nil)

func NewStore(pool *pgcommon.Pool) *Store { return &Store{pool: pool} }

func (s *Store) Insert(ctx context.Context, item library.Item, first library.Version) (bool, error) {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return false, postgres.ErrNoTx
	}
	q := sqlcgen.New(tx)
	n, err := q.InsertLibraryItem(ctx, sqlcgen.InsertLibraryItemParams{
		ID: item.ID, TenantID: item.TenantID, Kind: sqlcgen.LibraryKind(item.Kind), OwningDepartmentID: item.OwningDepartmentID,
		ClientID: uuidOf(item.ClientID), SourceContentVersionID: uuidOf(item.SourceContentVersionID),
		SourceTenderID: uuidOf(item.SourceTenderID), CreatedAt: item.CreatedAt,
	})
	if err != nil {
		return false, failed("insert library item", err)
	}
	if n == 0 {
		return false, nil
	}
	return true, s.insertVersion(ctx, q, first)
}

func (s *Store) Get(ctx context.Context, tenantID, id uuid.UUID) (library.Entry, error) {
	var row sqlcgen.GetLibraryItemRow
	err := postgres.Exec(ctx, s.pool, func(db postgres.DBTX) (err error) {
		row, err = sqlcgen.New(db).GetLibraryItem(ctx, sqlcgen.GetLibraryItemParams{TenantID: tenantID, ID: id})
		return err
	})
	if err != nil {
		return library.Entry{}, failed("read library item", err)
	}
	return entry(row.LibraryItem, row.LibraryItemVersion), nil
}

func (s *Store) Lock(ctx context.Context, tenantID, id uuid.UUID) (library.Item, error) {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return library.Item{}, postgres.ErrNoTx
	}
	row, err := sqlcgen.New(tx).LockLibraryItem(ctx, sqlcgen.LockLibraryItemParams{TenantID: tenantID, ID: id})
	if err != nil {
		return library.Item{}, failed("lock library item", err)
	}
	return itemOf(row), nil
}

func (s *Store) BySource(ctx context.Context, tenantID, sourceContentVersionID uuid.UUID) (library.Entry, error) {
	var row sqlcgen.GetLibraryItemBySourceRow
	err := postgres.Exec(ctx, s.pool, func(db postgres.DBTX) (err error) {
		row, err = sqlcgen.New(db).GetLibraryItemBySource(ctx, sqlcgen.GetLibraryItemBySourceParams{
			TenantID: tenantID, SourceContentVersionID: pgtype.UUID{Bytes: sourceContentVersionID, Valid: true},
		})
		return err
	})
	if err != nil {
		return library.Entry{}, failed("read promoted library item", err)
	}
	return entry(row.LibraryItem, row.LibraryItemVersion), nil
}

func (s *Store) Version(ctx context.Context, tenantID, versionID uuid.UUID) (library.Entry, error) {
	var row sqlcgen.GetLibraryVersionRow
	err := postgres.Exec(ctx, s.pool, func(db postgres.DBTX) (err error) {
		row, err = sqlcgen.New(db).GetLibraryVersion(ctx, sqlcgen.GetLibraryVersionParams{TenantID: tenantID, ID: versionID})
		return err
	})
	if err != nil {
		return library.Entry{}, failed("read library version", err)
	}
	return entry(row.LibraryItem, row.LibraryItemVersion), nil
}

func (s *Store) InsertVersion(ctx context.Context, v library.Version) error {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return postgres.ErrNoTx
	}
	return s.insertVersion(ctx, sqlcgen.New(tx), v)
}

func (s *Store) insertVersion(ctx context.Context, q *sqlcgen.Queries, v library.Version) error {
	valid, review, err := dates(v)
	if err != nil {
		return err
	}
	err = q.InsertLibraryVersion(ctx, sqlcgen.InsertLibraryVersionParams{
		ID: v.ID, TenantID: v.TenantID, ItemID: v.ItemID, VersionNo: int32(v.No), //nolint:gosec // a version number stays far below 2^31
		Title: v.Title, ValidUntil: valid, ReviewBy: review, DocumentIds: postgres.UUIDStrings(v.DocumentIDs), Retired: v.Retired,
		RecordedBySubjectID: v.RecordedBy, Protected: postgres.Ciphertext(v.Ciphertext), CreatedAt: v.CreatedAt,
	})
	if pgcommon.IsUniqueViolation(err) {
		return errcode.Wrap(errcode.OptimisticLockConflict, "The library item changed since it was read.", err)
	}
	return failed("insert library version", err)
}

func (s *Store) List(ctx context.Context, tenantID uuid.UUID, q library.ListQuery) ([]library.Entry, error) {
	p := sqlcgen.ListLibraryItemsParams{
		TenantID: tenantID, Kind: pgtype.Text{String: q.Kind, Valid: q.Kind != ""}, DepartmentID: uuidOf(q.DepartmentID),
		ClientID: uuidOf(q.ClientID), Prefix: pgtype.Text{String: q.TitlePrefix, Valid: q.TitlePrefix != ""},
		IncludeRetired: q.IncludeRetired, AfterID: uuidOf(q.After), RowLimit: int32(q.Limit) + 1, //nolint:gosec // the limit is 1 to 100
	}
	if q.ExpiringBefore != nil {
		day, err := time.Parse(library.DateLayout, *q.ExpiringBefore)
		if err != nil {
			return nil, fmt.Errorf("expiring_before %q: %w", *q.ExpiringBefore, err)
		}
		p.ExpiringBefore = pgtype.Date{Time: day, Valid: true}
	}
	var rows []sqlcgen.ListLibraryItemsRow
	err := postgres.Exec(ctx, s.pool, func(db postgres.DBTX) (err error) {
		rows, err = sqlcgen.New(db).ListLibraryItems(ctx, p)
		return err
	})
	if err != nil {
		return nil, failed("list library items", err)
	}
	out := make([]library.Entry, len(rows))
	for i, r := range rows {
		out[i] = entry(r.LibraryItem, r.LibraryItemVersion)
	}
	return out, nil
}

func (s *Store) Versions(ctx context.Context, tenantID, itemID uuid.UUID, q library.VersionQuery) ([]library.Version, error) {
	p := sqlcgen.ListLibraryVersionsParams{TenantID: tenantID, ItemID: itemID, RowLimit: int32(q.Limit) + 1} //nolint:gosec // the limit is 1 to 100
	if q.After != nil {
		p.BeforeNo = pgtype.Int4{Int32: int32(*q.After), Valid: true} //nolint:gosec // a version number stays far below 2^31
	}
	var rows []sqlcgen.LibraryItemVersion
	err := postgres.Exec(ctx, s.pool, func(db postgres.DBTX) (err error) {
		rows, err = sqlcgen.New(db).ListLibraryVersions(ctx, p)
		return err
	})
	if err != nil {
		return nil, failed("list library versions", err)
	}
	out := make([]library.Version, len(rows))
	for i, r := range rows {
		out[i] = versionOf(r)
	}
	return out, nil
}

func (s *Store) Expiring(ctx context.Context, tenantID uuid.UUID, q library.ExpiryQuery) ([]library.Entry, error) {
	today, err := time.Parse(library.DateLayout, q.Today)
	if err != nil {
		return nil, fmt.Errorf("today %q: %w", q.Today, err)
	}
	p := sqlcgen.ListLibraryExpiringParams{
		TenantID: tenantID, AllDepartments: q.Departments == nil, DepartmentIds: postgres.UUIDStrings(q.Departments),
		Today: pgtype.Date{Time: today, Valid: true}, LongKinds: library.LongWindowKinds(), LongDays: library.LongWindowDays,
		ShortDays: library.ShortWindowDays, RowLimit: int32(q.Limit) + 1, //nolint:gosec // the limit is 1 to 100
	}
	if q.After != nil {
		after, err := time.Parse(library.DateLayout, q.After.ExpiresOn)
		if err != nil {
			return nil, fmt.Errorf("cursor date %q: %w", q.After.ExpiresOn, err)
		}
		p.AfterOn = pgtype.Date{Time: after, Valid: true}
		p.AfterID = pgtype.UUID{Bytes: q.After.ItemID, Valid: true}
	}
	var rows []sqlcgen.ListLibraryExpiringRow
	err = postgres.Exec(ctx, s.pool, func(db postgres.DBTX) (err error) {
		rows, err = sqlcgen.New(db).ListLibraryExpiring(ctx, p)
		return err
	})
	if err != nil {
		return nil, failed("list expiring library items", err)
	}
	out := make([]library.Entry, len(rows))
	for i, r := range rows {
		out[i] = entry(r.LibraryItem, r.LibraryItemVersion)
	}
	return out, nil
}

var _ port.LibraryVersionPager = (*Store)(nil)

func (s *Store) VersionsAfter(ctx context.Context, tenantID uuid.UUID, after *uuid.UUID, limit int) ([]library.Entry, error) {
	p := sqlcgen.ListLibraryVersionsAfterParams{TenantID: tenantID, AfterID: uuidOf(after), RowLimit: int32(limit)} //nolint:gosec // the limit is a page size
	var rows []sqlcgen.ListLibraryVersionsAfterRow
	err := postgres.Exec(ctx, s.pool, func(db postgres.DBTX) (err error) {
		rows, err = sqlcgen.New(db).ListLibraryVersionsAfter(ctx, p)
		return err
	})
	if err != nil {
		return nil, failed("list library versions after", err)
	}
	out := make([]library.Entry, len(rows))
	for i, r := range rows {
		out[i] = entry(r.LibraryItem, r.LibraryItemVersion)
	}
	return out, nil
}

// failed gives a database error its catalogue code where it has one.
func failed(what string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, pgcommon.ErrNoRows):
		return errcode.Wrap(errcode.LibraryItemNotFound, "", err)
	}
	return fmt.Errorf("%s: %w", what, err)
}

func uuidOf(id *uuid.UUID) pgtype.UUID {
	if id == nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *id, Valid: true}
}

func uuidPtr(id pgtype.UUID) *uuid.UUID {
	if !id.Valid {
		return nil
	}
	u := uuid.UUID(id.Bytes)
	return &u
}

// dates are the stored forms of a version's two dates.
func dates(v library.Version) (valid, review pgtype.Date, err error) {
	if valid, err = day(v.ValidUntil); err != nil {
		return valid, review, err
	}
	review, err = day(v.ReviewBy)
	return valid, review, err
}

func day(s *string) (pgtype.Date, error) {
	if s == nil {
		return pgtype.Date{}, nil
	}
	t, err := time.Parse(library.DateLayout, *s)
	if err != nil {
		return pgtype.Date{}, fmt.Errorf("date %q: %w", *s, err)
	}
	return pgtype.Date{Time: t, Valid: true}, nil
}

func dayPtr(d pgtype.Date) *string {
	if !d.Valid {
		return nil
	}
	s := d.Time.Format(library.DateLayout)
	return &s
}

func entry(i sqlcgen.LibraryItem, v sqlcgen.LibraryItemVersion) library.Entry {
	return library.Entry{Item: itemOf(i), Version: versionOf(v)}
}

func itemOf(r sqlcgen.LibraryItem) library.Item {
	expires := ""
	if p := dayPtr(r.CurrentExpiresOn); p != nil {
		expires = *p
	}
	return library.Item{
		ID: r.ID, TenantID: r.TenantID, Kind: string(r.Kind), OwningDepartmentID: r.OwningDepartmentID,
		ClientID: uuidPtr(r.ClientID), SourceContentVersionID: uuidPtr(r.SourceContentVersionID),
		SourceTenderID: uuidPtr(r.SourceTenderID), CurrentVersionNo: int(r.CurrentVersionNo), Retired: r.Retired,
		ExpiresOn: expires, CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC(),
	}
}

func versionOf(r sqlcgen.LibraryItemVersion) library.Version {
	return library.Version{
		ID: r.ID, TenantID: r.TenantID, ItemID: r.ItemID, No: int(r.VersionNo), Title: r.Title,
		ValidUntil: dayPtr(r.ValidUntil), ReviewBy: dayPtr(r.ReviewBy), DocumentIDs: r.DocumentVersionIds, Retired: r.Retired,
		RecordedBy: r.RecordedBySubjectID, Ciphertext: r.Protected.String, CreatedAt: r.CreatedAt.UTC(),
	}
}
