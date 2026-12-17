// Package trade holds the trade list's rules: the fields of a trade and their limit (LLD §2.8, §3.9), the changes an
// audit entry names and the page of the list.
package trade

import (
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/change"
)

// MaxName is the longest name of a trade, in characters (LLD §2.8 item 2).
const MaxName = 100

// The audit actions of the trade list (LLD §2.6 item 3).
const (
	ActionCreated  = "trade.created"
	ActionRenamed  = "trade.renamed"
	ActionRetired  = "trade.retired"
	ActionReturned = "trade.returned"
)

// Table is the audit target kind of a trade.
const Table = "trade"

// The field names an audit entry carries (LLD §2.6 item 2).
const (
	FieldName      = "name"
	FieldRetiredAt = "retired_at"
)

// Trade is a row of the trade table.
type Trade struct {
	ID            uuid.UUID
	TenantID      uuid.UUID
	Name          string
	RetiredAt     *time.Time
	RecordVersion int64
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (t Trade) Retired() bool { return t.RetiredAt != nil }

// Changes compares two states of a trade.
func Changes(before, after Trade) change.Change {
	ch := change.New()
	ch.Note(FieldName, after.Name, before.Name != after.Name)
	ch.Note(FieldRetiredAt, after.RetiredAt, !change.EqualTime(before.RetiredAt, after.RetiredAt))
	return ch
}

// ListQuery is a page of the trade list (LLD §4.4, §4.7).
type ListQuery struct {
	IncludeRetired bool
	After          *Position
	Limit          int
}

// Position is where a name-ordered page ends: the lower-cased name as the database gives it, and the id.
type Position struct {
	NameKey string
	ID      uuid.UUID
}

// Entry is a listed trade with its sort key.
type Entry struct {
	Trade
	NameKey string
}

func (e Entry) Position() Position { return Position{NameKey: e.NameKey, ID: e.ID} }
