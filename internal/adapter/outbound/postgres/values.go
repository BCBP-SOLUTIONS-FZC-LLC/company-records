package postgres

import (
	"time"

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
