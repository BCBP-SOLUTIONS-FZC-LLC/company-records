package contact

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/contact/sqlcgen"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

// StaleStore reads the records the contact re-hash works on and locks the one it replaces the hashes of (LLD §7.1
// item 3). Every call runs in the transaction of its context.
type StaleStore struct{}

var _ port.StaleRecordStore = (*StaleStore)(nil)

func NewStaleStore() *StaleStore { return &StaleStore{} }

// StaleRecords reads the records whose hashes do not all carry keyVersion, in id order.
func (s *StaleStore) StaleRecords(ctx context.Context, tenantID uuid.UUID, kind string, keyVersion int, after *uuid.UUID, limit int) ([]port.StaleRecord, error) {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return nil, postgres.ErrNoTx
	}
	q := sqlcgen.New(tx)
	prefix := fmt.Sprintf("v%d:", keyVersion)
	var cursor pgtype.UUID
	if after != nil {
		cursor = pgtype.UUID{Bytes: *after, Valid: true}
	}
	pageSize := int32(limit) //nolint:gosec // a page size is small
	switch kind {
	case port.KindClient:
		rows, err := q.ListStaleClients(ctx, sqlcgen.ListStaleClientsParams{TenantID: tenantID, Prefix: prefix, After: cursor, PageSize: pageSize})
		if err != nil {
			return nil, fmt.Errorf("list stale clients: %w", err)
		}
		out := make([]port.StaleRecord, len(rows))
		for i, r := range rows {
			out[i] = port.StaleRecord{Ref: port.RecordRef{Kind: kind, ID: r.ID}, RecordVersion: r.RecordVersion, Ciphertext: r.Protected.String}
		}
		return out, nil
	case port.KindVendor:
		rows, err := q.ListStaleVendors(ctx, sqlcgen.ListStaleVendorsParams{TenantID: tenantID, Prefix: prefix, After: cursor, PageSize: pageSize})
		if err != nil {
			return nil, fmt.Errorf("list stale vendors: %w", err)
		}
		out := make([]port.StaleRecord, len(rows))
		for i, r := range rows {
			out[i] = port.StaleRecord{Ref: port.RecordRef{Kind: kind, ID: r.ID}, RecordVersion: r.RecordVersion, Ciphertext: r.Protected.String}
		}
		return out, nil
	}
	return nil, fmt.Errorf("stale records of kind %q", kind)
}

// LockVersion locks the record's row and reads its record version.
func (s *StaleStore) LockVersion(ctx context.Context, tenantID uuid.UUID, ref port.RecordRef) (int64, bool, error) {
	tx, ok := postgres.TxFrom(ctx)
	if !ok {
		return 0, false, postgres.ErrNoTx
	}
	q := sqlcgen.New(tx)
	var version int64
	var err error
	switch ref.Kind {
	case port.KindClient:
		version, err = q.LockClientVersion(ctx, sqlcgen.LockClientVersionParams{TenantID: tenantID, ID: ref.ID})
	case port.KindVendor:
		version, err = q.LockVendorVersion(ctx, sqlcgen.LockVendorVersionParams{TenantID: tenantID, ID: ref.ID})
	default:
		return 0, false, fmt.Errorf("lock a record of kind %q", ref.Kind)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("lock %s %s: %w", ref.Kind, ref.ID, err)
	}
	return version, true, nil
}
