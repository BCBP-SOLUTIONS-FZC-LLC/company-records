// Package vendor holds the vendor register's rules: the fields of a vendor and their limits (LLD §2.2, §3.4, §4.7),
// the encrypted object, the changes an audit entry names and the change event.
package vendor

import (
	"bytes"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/contact"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/field"
)

const (
	// Table is the table name in the derivation context of the encrypted object (LLD §6.2 item 2).
	Table = "vendor"

	MaxName      = 200
	MaxERP       = 100
	MaxTrades    = 50
	MaxDocuments = 20
	MaxContacts  = 50
	MaxNotes     = 4000
)

// The approval statuses of a vendor for a client (LLD §2.2 item 5).
const (
	Approved                = "approved"
	NotApproved             = "not_approved"
	PendingPrequalification = "pending_prequalification"
)

// ValidStatus reports whether s is one of the three approval statuses.
func ValidStatus(s string) bool {
	return s == Approved || s == NotApproved || s == PendingPrequalification
}

// The field names an audit entry carries (LLD §2.6 item 2).
const (
	FieldName              = "name"
	FieldERPReference      = "erp_reference"
	FieldTrades            = "trades"
	FieldClientApprovals   = "client_approvals"
	FieldPrequalifiedUntil = "prequalified_until"
	FieldDocuments         = "prequalification_document_ids"
	FieldContacts          = "contacts"
	FieldNotes             = "notes"
	FieldArchivedAt        = "archived_at"
)

// The audit actions of the vendor register (LLD §2.6 item 3).
const (
	ActionCreated  = "vendor.created"
	ActionUpdated  = "vendor.updated"
	ActionArchived = "vendor.archived"
	ActionRestored = "vendor.restored"
)

// DateLayout is the form of a date in a body and in the event.
const DateLayout = "2006-01-02"

// TradeRef is a trade a vendor names, by name. Retired tells that the trade has left use since.
type TradeRef struct {
	ID      uuid.UUID
	Name    string
	Retired bool
}

// Vendor is a row of the vendor table with its trades. Ciphertext is the encrypted Protected object, empty when none
// is held. ClientApprovals is keyed by the canonical client id.
type Vendor struct {
	ID                uuid.UUID
	TenantID          uuid.UUID
	Name              string
	ERPReference      *string
	Trades            []TradeRef
	ClientApprovals   map[string]string
	PrequalifiedUntil *string
	DocumentIDs       []uuid.UUID
	ArchivedAt        *time.Time
	Ciphertext        string
	RecordVersion     int64
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// TradeIDs are the ids of the vendor's trades, in the order of Trades.
func (v Vendor) TradeIDs() []uuid.UUID {
	out := make([]uuid.UUID, len(v.Trades))
	for i, t := range v.Trades {
		out[i] = t.ID
	}
	return out
}

// SortTrades puts trades in the order the register lists them: by lower-cased name, then id.
func SortTrades(trades []TradeRef) {
	slices.SortFunc(trades, func(a, b TradeRef) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return bytes.Compare(a.ID[:], b.ID[:])
	})
}

// Protected is the encrypted object of a vendor (LLD §2.2 item 8).
type Protected struct {
	Contacts []contact.Contact `json:"contacts"`
	Notes    *string           `json:"notes"`
}

func (p Protected) Empty() bool { return len(p.Contacts) == 0 && p.Notes == nil }

// Emails are the normalised contact addresses, in contact order.
func (p Protected) Emails() []string { return contact.Emails(p.Contacts) }

// ProtectedChanges names the encrypted fields that differ.
func ProtectedChanges(before, after Protected) []string {
	var out []string
	if !slices.Equal(before.Contacts, after.Contacts) {
		out = append(out, FieldContacts)
	}
	if !equalNotes(before.Notes, after.Notes) {
		out = append(out, FieldNotes)
	}
	return out
}

func equalNotes(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// Fields is the body of a create or an update: each field is absent, null or set (LLD §4.7).
type Fields struct {
	Name              field.Field[string]            `json:"name"`
	ERPReference      field.Field[string]            `json:"erp_reference"`
	TradeIDs          field.Field[[]uuid.UUID]       `json:"trade_ids"`
	ClientApprovals   field.Field[map[string]string] `json:"client_approvals"`
	PrequalifiedUntil field.Field[string]            `json:"prequalified_until"`
	DocumentIDs       field.Field[[]uuid.UUID]       `json:"prequalification_document_ids"`
	Contacts          field.Field[[]contact.Contact] `json:"contacts"`
	Notes             field.Field[string]            `json:"notes"`
}

// Apply returns v with the clear fields the body names set, but not its trades, which the caller resolves by name. A
// list or a map the body names is a copy, so v and the result share none.
func (f Fields) Apply(v Vendor) Vendor {
	v.ClientApprovals = maps(v.ClientApprovals)
	v.DocumentIDs = slices.Clone(v.DocumentIDs)
	if f.Name.Value != nil {
		v.Name = *f.Name.Value
	}
	if f.ERPReference.Present {
		v.ERPReference = f.ERPReference.Value
	}
	if f.ClientApprovals.Value != nil {
		v.ClientApprovals = maps(*f.ClientApprovals.Value)
	}
	if f.PrequalifiedUntil.Present {
		v.PrequalifiedUntil = f.PrequalifiedUntil.Value
	}
	if f.DocumentIDs.Value != nil {
		v.DocumentIDs = Unique(*f.DocumentIDs.Value)
	}
	return v
}

func maps(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, s := range m {
		out[k] = s
	}
	return out
}

// Unique drops an id that an earlier one repeats. The schema does not forbid a repeat, and a vendor names a trade or a
// document version once.
func Unique(ids []uuid.UUID) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// CanonicalApprovals writes each key of a client_approvals map as the lower-case form of its UUID, so one client has
// one key. It returns the client ids in the order of the map's sorted keys and the keys that are no UUID.
func CanonicalApprovals(in map[string]string) (canon map[string]string, clients []uuid.UUID, invalid []string) {
	canon = make(map[string]string, len(in))
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		id, err := uuid.Parse(k)
		if err != nil {
			invalid = append(invalid, k)
			continue
		}
		canon[id.String()] = in[k]
		clients = append(clients, id)
	}
	return canon, clients, invalid
}

// NewClients are the clients of approvals that the vendor held no status for.
func NewClients(have, want map[string]string) []uuid.UUID {
	var out []uuid.UUID
	for k := range want {
		if _, ok := have[k]; !ok {
			out = append(out, uuid.MustParse(k))
		}
	}
	slices.SortFunc(out, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	return out
}

// WantedTrades are the trade ids the vendor holds after the body, in the body's order, or nil when the body names no
// trade list.
func (f Fields) WantedTrades() []uuid.UUID {
	if f.TradeIDs.Value == nil {
		return nil
	}
	return Unique(*f.TradeIDs.Value)
}

// TouchesProtected reports whether the body names the contacts or the notes.
func (f Fields) TouchesProtected() bool { return f.Contacts.Present || f.Notes.Present }

// ApplyProtected returns p with each field the body names replaced whole.
func (f Fields) ApplyProtected(p Protected) Protected {
	if f.Contacts.Present {
		p.Contacts = nil
		if f.Contacts.Value != nil {
			p.Contacts = slices.Clone(*f.Contacts.Value)
		}
	}
	if f.Notes.Present {
		p.Notes = f.Notes.Value
	}
	return p
}

// NewTrades are the ids of want that the vendor does not hold yet.
func NewTrades(have []TradeRef, want []uuid.UUID) []uuid.UUID {
	var out []uuid.UUID
	for _, id := range want {
		if !slices.ContainsFunc(have, func(t TradeRef) bool { return t.ID == id }) {
			out = append(out, id)
		}
	}
	return out
}

// NewDocuments are the ids of want that the vendor does not name yet.
func NewDocuments(have, want []uuid.UUID) []uuid.UUID {
	var out []uuid.UUID
	for _, id := range want {
		if !slices.Contains(have, id) {
			out = append(out, id)
		}
	}
	return out
}

// ListQuery is a page of the vendor list (LLD §4.4, §4.7).
type ListQuery struct {
	Prefix          string
	TradeID         *uuid.UUID
	ClientID        *uuid.UUID
	Approval        string
	IncludeArchived bool
	After           *Position
	Limit           int
}

// Position is where a name-ordered page ends: the lower-cased name as the database gives it, and the id.
type Position struct {
	NameKey string
	ID      uuid.UUID
}

// Entry is a listed vendor with its sort key.
type Entry struct {
	Vendor
	NameKey string
}

func (e Entry) Position() Position { return Position{NameKey: e.NameKey, ID: e.ID} }
