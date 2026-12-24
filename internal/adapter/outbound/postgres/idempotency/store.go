// Package idempotency is the PostgreSQL store of the Idempotency-Key rows of LLD §3.8.
package idempotency

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/idempotency/sqlcgen"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/idempotency"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

var ErrNotInFlight = errors.New("idempotency key is not in flight")

type Store struct {
	pool  *pgcommon.Pool
	clock port.Clock
}

var _ port.IdempotencyStore = (*Store)(nil)

// NewStore reads and writes through the transaction of the context. The pool serves only the prune job's claim.
func NewStore(pool *pgcommon.Pool, clock port.Clock) *Store {
	return &Store{pool: pool, clock: clock}
}

type row struct {
	Fingerprint    string
	ResponseStatus pgtype.Int2
	ResultID       pgtype.UUID
	LeaseUntil     pgtype.Timestamptz
}

func (s *Store) Find(ctx context.Context, tenantID uuid.UUID, key string) (*idempotency.Record, error) {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return nil, postgres.ErrNoTx
	}
	r, err := sqlcgen.New(tx).GetIdempotencyKey(ctx, sqlcgen.GetIdempotencyKeyParams{TenantID: tenantID, IdempotencyKey: key, Now: s.clock.Now()})
	return recordOf(row(r), err, "read")
}

func (s *Store) Lock(ctx context.Context, tenantID uuid.UUID, key string) (*idempotency.Record, error) {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return nil, postgres.ErrNoTx
	}
	r, err := sqlcgen.New(tx).LockIdempotencyKey(ctx, sqlcgen.LockIdempotencyKeyParams{TenantID: tenantID, IdempotencyKey: key})
	return recordOf(row(r), err, "lock")
}

func recordOf(r row, err error, what string) (*idempotency.Record, error) {
	if errors.Is(err, pgcommon.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s idempotency key: %w", what, err)
	}
	rec := &idempotency.Record{Fingerprint: r.Fingerprint}
	if r.LeaseUntil.Valid {
		lease := r.LeaseUntil.Time
		rec.LeaseUntil = &lease
	}
	if r.ResponseStatus.Valid {
		rec.Result = &idempotency.Result{Status: int(r.ResponseStatus.Int16)}
		if r.ResultID.Valid {
			rec.Result.ID = r.ResultID.Bytes
		}
	}
	return rec, nil
}

func (s *Store) Lease(ctx context.Context, tenantID uuid.UUID, key, fingerprint string, leaseUntil time.Time) (*idempotency.Record, error) {
	return s.insert(ctx, sqlcgen.InsertIdempotencyKeyParams{
		TenantID: tenantID, IdempotencyKey: key, Fingerprint: fingerprint,
		LeaseUntil: pgtype.Timestamptz{Time: leaseUntil, Valid: true},
	})
}

func (s *Store) InsertCompleted(ctx context.Context, tenantID uuid.UUID, key, fingerprint string, result idempotency.Result) (*idempotency.Record, error) {
	return s.insert(ctx, sqlcgen.InsertIdempotencyKeyParams{
		TenantID: tenantID, IdempotencyKey: key, Fingerprint: fingerprint,
		ResponseStatus: status(result), ResultID: resultID(result),
	})
}

func (s *Store) insert(ctx context.Context, p sqlcgen.InsertIdempotencyKeyParams) (*idempotency.Record, error) {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return nil, postgres.ErrNoTx
	}
	p.Now = s.clock.Now()
	p.ExpiresAt = p.Now.Add(idempotency.TTL)
	q := sqlcgen.New(tx)
	if _, err := q.InsertIdempotencyKey(ctx, p); err == nil {
		return nil, nil
	} else if !errors.Is(err, pgcommon.ErrNoRows) {
		return nil, fmt.Errorf("insert idempotency key: %w", err)
	}
	existing, err := q.LockIdempotencyKey(ctx, sqlcgen.LockIdempotencyKeyParams{TenantID: p.TenantID, IdempotencyKey: p.IdempotencyKey})
	return recordOf(row(existing), err, "read")
}

func (s *Store) TakeOver(ctx context.Context, tenantID uuid.UUID, key string, leaseUntil time.Time) error {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return postgres.ErrNoTx
	}
	n, err := sqlcgen.New(tx).TakeOverIdempotencyKey(ctx, sqlcgen.TakeOverIdempotencyKeyParams{
		LeaseUntil: pgtype.Timestamptz{Time: leaseUntil, Valid: true}, TenantID: tenantID, IdempotencyKey: key,
	})
	if err != nil {
		return fmt.Errorf("take over idempotency key: %w", err)
	}
	if n == 0 {
		return ErrNotInFlight
	}
	return nil
}

func (s *Store) Complete(ctx context.Context, tenantID uuid.UUID, key string, result idempotency.Result) error {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return postgres.ErrNoTx
	}
	n, err := sqlcgen.New(tx).CompleteIdempotencyKey(ctx, sqlcgen.CompleteIdempotencyKeyParams{
		ResponseStatus: status(result), ResultID: resultID(result), TenantID: tenantID, IdempotencyKey: key,
	})
	if err != nil {
		return fmt.Errorf("complete idempotency key: %w", err)
	}
	if n == 0 {
		return ErrNotInFlight
	}
	return nil
}

func (s *Store) Release(ctx context.Context, tenantID uuid.UUID, key string) error {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return postgres.ErrNoTx
	}
	if err := sqlcgen.New(tx).ReleaseIdempotencyKey(ctx, sqlcgen.ReleaseIdempotencyKeyParams{TenantID: tenantID, IdempotencyKey: key}); err != nil {
		return fmt.Errorf("release idempotency key: %w", err)
	}
	return nil
}

func status(r idempotency.Result) pgtype.Int2 {
	return pgtype.Int2{Int16: int16(r.Status), Valid: true} //nolint:gosec // an HTTP status fits
}

func resultID(r idempotency.Result) pgtype.UUID {
	return pgtype.UUID{Bytes: r.ID, Valid: r.ID != uuid.Nil}
}

// Expired is the keys a claim returned for one tenant.
type Expired struct {
	TenantID uuid.UUID
	Keys     []string
}

// ClaimExpired lists up to batch keys past their expiry across tenants, grouped by tenant in the order first seen.
func (s *Store) ClaimExpired(ctx context.Context, batch int32) ([]Expired, error) {
	var rows []sqlcgen.ClaimExpiredIdempotencyKeysRow
	err := postgres.Exec(ctx, s.pool, func(db postgres.DBTX) error {
		var err error
		rows, err = sqlcgen.New(db).ClaimExpiredIdempotencyKeys(ctx, batch)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("claim expired idempotency keys: %w", err)
	}
	var out []Expired
	index := map[uuid.UUID]int{}
	for _, r := range rows {
		i, ok := index[r.TenantID]
		if !ok {
			i = len(out)
			index[r.TenantID] = i
			out = append(out, Expired{TenantID: r.TenantID})
		}
		out[i].Keys = append(out[i].Keys, r.IdempotencyKey)
	}
	return out, nil
}

// Delete removes the listed keys of one tenant that are still expired, in the transaction of ctx.
func (s *Store) Delete(ctx context.Context, tenantID uuid.UUID, keys []string) (int64, error) {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return 0, postgres.ErrNoTx
	}
	n, err := sqlcgen.New(tx).DeleteIdempotencyKeys(ctx, sqlcgen.DeleteIdempotencyKeysParams{TenantID: tenantID, Keys: keys})
	if err != nil {
		return 0, fmt.Errorf("delete idempotency keys: %w", err)
	}
	return n, nil
}
