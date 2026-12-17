// Package client holds the client register's rules: the fields of a client and their limits (LLD §2.1, §4.6), the
// packaging rule set, the changes an audit entry names and the change event.
package client

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	// Table is the table name in the derivation context of the encrypted object (LLD §6.2 item 2).
	Table          = "client"
	KindOwner      = "owner"
	KindConsultant = "consultant"
	MaxContacts    = 50
	MaxAddresses   = 10
)

// The field names an audit entry carries (LLD §2.6 item 2).
const (
	FieldName           = "name"
	FieldKind           = "kind"
	FieldSector         = "sector"
	FieldRegion         = "region"
	FieldPortalURL      = "portal_url"
	FieldPackagingRules = "packaging_rules"
	FieldContacts       = "contacts"
	FieldAddresses      = "correspondence_addresses"
	FieldArchivedAt     = "archived_at"
)

type Contact struct {
	Name  string `json:"name"`
	Email string `json:"email"`
	Phone string `json:"phone,omitempty"`
	Role  string `json:"role,omitempty"`
}

// Protected is the encrypted object of a client (LLD §2.1 item 6).
type Protected struct {
	Contacts                []Contact `json:"contacts"`
	CorrespondenceAddresses []string  `json:"correspondence_addresses"`
}

func (p Protected) Empty() bool { return len(p.Contacts) == 0 && len(p.CorrespondenceAddresses) == 0 }

// Emails are the normalised contact addresses, in contact order.
func (p Protected) Emails() []string {
	out := make([]string, len(p.Contacts))
	for i, c := range p.Contacts {
		out[i] = NormalizeEmail(c.Email)
	}
	return out
}

// NormalizeEmail is the form a contact address is hashed and compared in (LLD §2.3 item 1).
func NormalizeEmail(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// ProtectedChanges names the encrypted fields that differ.
func ProtectedChanges(before, after Protected) []string {
	var out []string
	if !slices.Equal(before.Contacts, after.Contacts) {
		out = append(out, FieldContacts)
	}
	if !slices.Equal(before.CorrespondenceAddresses, after.CorrespondenceAddresses) {
		out = append(out, FieldAddresses)
	}
	return out
}

// Client is a row of the client table. Ciphertext is the encrypted Protected object, empty when none is held.
type Client struct {
	ID             uuid.UUID
	TenantID       uuid.UUID
	Name           string
	Kind           string
	Sector         *string
	Region         *string
	PortalURL      *string
	PackagingRules json.RawMessage
	ArchivedAt     *time.Time
	Ciphertext     string
	RecordVersion  int64
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Field is a body field that is absent, null or set.
type Field[T any] struct {
	Present bool
	Value   *T
}

// UnmarshalJSON reads a set value strictly, so a key outside a contact's schema is refused as it is at the top level.
func (f *Field[T]) UnmarshalJSON(b []byte) error {
	f.Present = true
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		f.Value = nil
		return nil
	}
	f.Value = new(T)
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	return dec.Decode(f.Value)
}

// Fields is the body of a create or an update: each field is absent, null or set (LLD §4.6).
type Fields struct {
	Name                    Field[string]          `json:"name"`
	Kind                    Field[string]          `json:"kind"`
	Sector                  Field[string]          `json:"sector"`
	Region                  Field[string]          `json:"region"`
	PortalURL               Field[string]          `json:"portal_url"`
	PackagingRules          Field[json.RawMessage] `json:"packaging_rules"`
	Contacts                Field[[]Contact]       `json:"contacts"`
	CorrespondenceAddresses Field[[]string]        `json:"correspondence_addresses"`
}

// Apply returns c with the fields the body names set. A rule set is checked and stored in its canonical form.
func (f Fields) Apply(c Client) (Client, error) {
	if f.Name.Value != nil {
		c.Name = *f.Name.Value
	}
	if f.Kind.Value != nil {
		c.Kind = *f.Kind.Value
	}
	if f.Sector.Present {
		c.Sector = f.Sector.Value
	}
	if f.Region.Present {
		c.Region = f.Region.Value
	}
	if f.PortalURL.Present {
		c.PortalURL = f.PortalURL.Value
	}
	if f.PackagingRules.Present {
		c.PackagingRules = nil
		if f.PackagingRules.Value != nil {
			rules, err := ParseRules(*f.PackagingRules.Value)
			if err != nil {
				return Client{}, err
			}
			c.PackagingRules = rules
		}
	}
	return c, nil
}

// TouchesProtected reports whether the body names a contact list or an address list.
func (f Fields) TouchesProtected() bool {
	return f.Contacts.Present || f.CorrespondenceAddresses.Present
}

// ApplyProtected returns p with each list the body names replaced whole.
func (f Fields) ApplyProtected(p Protected) Protected {
	if f.Contacts.Present {
		p.Contacts = nil
		if f.Contacts.Value != nil {
			p.Contacts = *f.Contacts.Value
		}
	}
	if f.CorrespondenceAddresses.Present {
		p.CorrespondenceAddresses = nil
		if f.CorrespondenceAddresses.Value != nil {
			p.CorrespondenceAddresses = *f.CorrespondenceAddresses.Value
		}
	}
	return p
}

// ListQuery is a page of the client list (LLD §4.4, §4.6).
type ListQuery struct {
	Prefix          string
	Kind            string
	IncludeArchived bool
	After           *Position
	Limit           int
}

// Position is where a name-ordered page ends: the lower-cased name as the database gives it, and the id.
type Position struct {
	NameKey string
	ID      uuid.UUID
}

// Entry is a listed client with its sort key.
type Entry struct {
	Client
	NameKey string
}

func (e Entry) Position() Position { return Position{NameKey: e.NameKey, ID: e.ID} }
