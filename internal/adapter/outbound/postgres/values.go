package postgres

import (
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

// Text is an optional text as the driver takes it.
func Text(s *string) pgtype.Text {
	if s == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *s, Valid: true}
}

func TextPtr(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	return &t.String
}

// Ciphertext is the sealed object of a record, absent when the record holds none.
func Ciphertext(s string) pgtype.Text { return pgtype.Text{String: s, Valid: s != ""} }

// UUIDStrings is a list of ids as the text array a query casts to uuid[]. The pool may run in PgBouncer mode, where the
// driver cannot encode a list of UUID values, and the list is never nil, which the driver would write as NULL.
func UUIDStrings(in []uuid.UUID) []string {
	out := make([]string, len(in))
	for i, id := range in {
		out[i] = id.String()
	}
	return out
}

// UUIDOf is an optional id as the driver takes it.
func UUIDOf(id *uuid.UUID) pgtype.UUID {
	if id == nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *id, Valid: true}
}

// Stamp is an optional instant as the driver takes it.
func Stamp(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: *t, Valid: true}
}

// Instant reads an optional instant in UTC.
func Instant(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	at := t.Time.UTC()
	return &at
}
