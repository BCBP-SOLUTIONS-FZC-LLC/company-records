// Package client is the PostgreSQL store of the client table (LLD §3.2).
package client

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/client/sqlcgen"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

// nameIndex is the unique index of LLD §3.2 that holds the case-insensitive name rule.
const nameIndex = "client_name_uq"

// Store reads through the transaction of the context when there is one, and through the pool otherwise. It writes only
// in a transaction.
type Store struct {
	pool *pgcommon.Pool
}

var _ port.ClientStore = (*Store)(nil)

func NewStore(pool *pgcommon.Pool) *Store { return &Store{pool: pool} }

func (s *Store) Insert(ctx context.Context, c client.Client) error {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return postgres.ErrNoTx
	}
	err := sqlcgen.New(tx).InsertClient(ctx, sqlcgen.InsertClientParams{
		ID: c.ID, TenantID: c.TenantID, Name: c.Name, Kind: c.Kind, Sector: text(c.Sector), Region: text(c.Region),
		PortalUrl: text(c.PortalURL), PackagingRules: c.PackagingRules, ArchivedAt: stamp(c.ArchivedAt),
		Protected: ciphertext(c.Ciphertext), RecordVersion: c.RecordVersion, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	})
	return failed("insert client", err)
}

func (s *Store) Get(ctx context.Context, tenantID, id uuid.UUID) (client.Client, error) {
	var row sqlcgen.Client
	err := postgres.Exec(ctx, s.pool, func(db postgres.DBTX) (err error) {
		row, err = sqlcgen.New(db).GetClient(ctx, sqlcgen.GetClientParams{TenantID: tenantID, ID: id})
		return err
	})
	return of(row), failed("read client", err)
}

func (s *Store) Lock(ctx context.Context, tenantID, id uuid.UUID) (client.Client, error) {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return client.Client{}, postgres.ErrNoTx
	}
	row, err := sqlcgen.New(tx).LockClient(ctx, sqlcgen.LockClientParams{TenantID: tenantID, ID: id})
	return of(row), failed("lock client", err)
}

func (s *Store) LockShared(ctx context.Context, tenantID, id uuid.UUID) (client.Client, error) {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return client.Client{}, postgres.ErrNoTx
	}
	row, err := sqlcgen.New(tx).LockClientShared(ctx, sqlcgen.LockClientSharedParams{TenantID: tenantID, ID: id})
	return of(row), failed("lock client", err)
}

func (s *Store) Update(ctx context.Context, c client.Client) error {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return postgres.ErrNoTx
	}
	n, err := sqlcgen.New(tx).UpdateClient(ctx, sqlcgen.UpdateClientParams{
		TenantID: c.TenantID, ID: c.ID, Name: c.Name, Kind: c.Kind, Sector: text(c.Sector), Region: text(c.Region),
		PortalUrl: text(c.PortalURL), PackagingRules: c.PackagingRules, ArchivedAt: stamp(c.ArchivedAt),
		Protected: ciphertext(c.Ciphertext), RecordVersion: c.RecordVersion, UpdatedAt: c.UpdatedAt, PreviousVersion: c.RecordVersion - 1,
	})
	if err != nil {
		return failed("update client", err)
	}
	if n == 0 {
		return errcode.New(errcode.OptimisticLockConflict, "The client changed since it was read.")
	}
	return nil
}

func (s *Store) List(ctx context.Context, tenantID uuid.UUID, q client.ListQuery) ([]client.Entry, error) {
	p := sqlcgen.ListClientsParams{
		TenantID: tenantID, IncludeArchived: q.IncludeArchived, Kind: pgtype.Text{String: q.Kind, Valid: q.Kind != ""},
		Prefix: pgtype.Text{String: q.Prefix, Valid: q.Prefix != ""}, RowLimit: int32(q.Limit) + 1, //nolint:gosec // the limit is 1 to 100
	}
	if q.After != nil {
		p.AfterName = pgtype.Text{String: q.After.NameKey, Valid: true}
		p.AfterID = pgtype.UUID{Bytes: q.After.ID, Valid: true}
	}
	var rows []sqlcgen.ListClientsRow
	err := postgres.Exec(ctx, s.pool, func(db postgres.DBTX) (err error) {
		rows, err = sqlcgen.New(db).ListClients(ctx, p)
		return err
	})
	if err != nil {
		return nil, failed("list clients", err)
	}
	out := make([]client.Entry, len(rows))
	for i, r := range rows {
		out[i] = client.Entry{Client: of(listed(r)), NameKey: r.NameKey}
	}
	return out, nil
}

var _ port.ClientPager = (*Store)(nil)

func (s *Store) ListAfter(ctx context.Context, tenantID uuid.UUID, after *uuid.UUID, limit int) ([]client.Client, error) {
	p := sqlcgen.ListClientsAfterParams{TenantID: tenantID, AfterID: postgres.UUIDOf(after), RowLimit: int32(limit)} //nolint:gosec // the limit is a page size
	var rows []sqlcgen.Client
	err := postgres.Exec(ctx, s.pool, func(db postgres.DBTX) (err error) {
		rows, err = sqlcgen.New(db).ListClientsAfter(ctx, p)
		return err
	})
	if err != nil {
		return nil, failed("list clients after", err)
	}
	out := make([]client.Client, len(rows))
	for i, r := range rows {
		out[i] = of(r)
	}
	return out, nil
}

// failed gives a database error its catalogue code where it has one.
func failed(what string, err error) error {
	var pe *pgconn.PgError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, pgcommon.ErrNoRows):
		return errcode.Wrap(errcode.ClientNotFound, "", err)
	case errors.As(err, &pe) && pe.ConstraintName == nameIndex && pgcommon.IsUniqueViolation(err):
		return errcode.Wrap(errcode.ClientNameTaken, "", err)
	}
	return fmt.Errorf("%s: %w", what, err)
}

func listed(r sqlcgen.ListClientsRow) sqlcgen.Client {
	return sqlcgen.Client{
		ID: r.ID, TenantID: r.TenantID, Name: r.Name, Kind: r.Kind, Sector: r.Sector, Region: r.Region, PortalUrl: r.PortalUrl,
		PackagingRules: r.PackagingRules, ArchivedAt: r.ArchivedAt, Protected: r.Protected, RecordVersion: r.RecordVersion,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func of(r sqlcgen.Client) client.Client {
	return client.Client{
		ID: r.ID, TenantID: r.TenantID, Name: r.Name, Kind: r.Kind, Sector: textPtr(r.Sector), Region: textPtr(r.Region),
		PortalURL: textPtr(r.PortalUrl), PackagingRules: r.PackagingRules, ArchivedAt: instant(r.ArchivedAt),
		Ciphertext: r.Protected.String, RecordVersion: r.RecordVersion, CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC(),
	}
}

func text(s *string) pgtype.Text {
	if s == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *s, Valid: true}
}

func textPtr(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	return &t.String
}

func ciphertext(s string) pgtype.Text { return pgtype.Text{String: s, Valid: s != ""} }

func stamp(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: *t, Valid: true}
}

func instant(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	at := t.Time.UTC()
	return &at
}
