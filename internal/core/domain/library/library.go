package library

import (
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
)

const (
	// Table names the version table, which the encrypted object of a version is bound to; ItemTable is the audit target.
	Table     = "library_item_version"
	ItemTable = "library_item"

	MaxTitle      = 300
	MaxSummary    = 2000
	MaxAnswerText = 50000
	MaxDocuments  = 20
)

const (
	KindCV                    = "cv"
	KindCertificate           = "certificate"
	KindFinancialStatement    = "financial_statement"
	KindProjectSheet          = "project_sheet"
	KindPolicy                = "policy"
	KindStandingQualification = "standing_qualification"
	KindApprovedAnswer        = "approved_answer"
)

const (
	LongWindowDays  = 90
	ShortWindowDays = 60
)

const (
	FieldTitle      = "title"
	FieldSummary    = "summary"
	FieldAnswerText = "answer_text"
	FieldValidUntil = "valid_until"
	FieldReviewBy   = "review_by"
	FieldDocuments  = "document_version_ids"
	FieldRetired    = "retired"
)

const (
	ActionVersioned = "library.versioned"
	ActionRetired   = "library.retired"
	ActionReturned  = "library.returned"
	ActionPromoted  = "library.promoted"
)

const DateLayout = "2006-01-02"

func ValidKind(kind string) bool {
	switch kind {
	case KindCV, KindCertificate, KindFinancialStatement, KindProjectSheet, KindPolicy,
		KindStandingQualification, KindApprovedAnswer:
		return true
	}
	return false
}

func WarningDays(kind string) int {
	if slices.Contains(LongWindowKinds(), kind) {
		return LongWindowDays
	}
	return ShortWindowDays
}

func LongWindowKinds() []string { return []string{KindCertificate, KindFinancialStatement} }

type Item struct {
	ID                     uuid.UUID
	TenantID               uuid.UUID
	Kind                   string
	OwningDepartmentID     uuid.UUID
	ClientID               *uuid.UUID
	SourceContentVersionID *uuid.UUID
	SourceTenderID         *uuid.UUID
	CurrentVersionNo       int
	Retired                bool
	ExpiresOn              string
	CreatedAt              time.Time
	UpdatedAt              time.Time
}

type Version struct {
	ID          uuid.UUID
	TenantID    uuid.UUID
	ItemID      uuid.UUID
	No          int
	Title       string
	ValidUntil  *string
	ReviewBy    *string
	DocumentIDs []uuid.UUID
	Retired     bool
	RecordedBy  uuid.UUID
	Ciphertext  string
	CreatedAt   time.Time
}

type Protected struct {
	Summary    *string `json:"summary"`
	AnswerText *string `json:"answer_text"`
}

type Content struct {
	Title       string
	Summary     *string
	AnswerText  *string
	ValidUntil  *string
	ReviewBy    *string
	DocumentIDs []uuid.UUID
}

func (p Protected) Empty() bool { return p.Summary == nil && p.AnswerText == nil }

func (v Version) ExpiresOn() string {
	if v.ValidUntil != nil {
		return *v.ValidUntil
	}
	if v.ReviewBy != nil {
		return *v.ReviewBy
	}
	return ""
}

func (v Version) Content() Content {
	return Content{Title: v.Title, ValidUntil: v.ValidUntil, ReviewBy: v.ReviewBy, DocumentIDs: v.DocumentIDs}
}

func (c Content) Protected() Protected {
	return Protected{Summary: c.Summary, AnswerText: c.AnswerText}
}

func (c Content) Check(kind string) error {
	if c.AnswerText != nil && kind != KindApprovedAnswer {
		return errcode.New(errcode.LibraryFieldInvalid, "Only an approved answer carries answer text.")
	}
	if (c.ValidUntil == nil) == (c.ReviewBy == nil) {
		return errcode.New(errcode.LibraryValidityRequired, "Give exactly one of valid_until and review_by.")
	}
	return nil
}

func CheckNew(kind string, clientID *uuid.UUID, c Content) error {
	standing := kind == KindStandingQualification
	if standing && clientID == nil {
		return errcode.New(errcode.LibraryFieldInvalid, "A standing qualification names its client.")
	}
	if !standing && clientID != nil {
		return errcode.New(errcode.LibraryFieldInvalid, "Only a standing qualification names a client.")
	}
	return c.Check(kind)
}

func (i Item) CheckVersion(expected int) error {
	if i.CurrentVersionNo != expected {
		return errcode.New(errcode.OptimisticLockConflict, "The library item changed since it was read.").
			With("current_version_no", i.CurrentVersionNo)
	}
	return nil
}

func (i Item) CheckOpen() error {
	if i.Retired {
		return errcode.New(errcode.LibraryItemRetired, "The library item is retired; restore it first.")
	}
	return nil
}

func (i Item) CheckRetired() error {
	if !i.Retired {
		return errcode.New(errcode.LibraryItemNotRetired, "The library item is not retired.")
	}
	return nil
}

func (v Version) Following(id, by uuid.UUID, at time.Time, retired bool) Version {
	return Version{
		ID: id, TenantID: v.TenantID, ItemID: v.ItemID, No: v.No + 1, Title: v.Title,
		ValidUntil: v.ValidUntil, ReviewBy: v.ReviewBy, DocumentIDs: slices.Clone(v.DocumentIDs),
		Retired: retired, RecordedBy: by, CreatedAt: at,
	}
}

func Expired(expiresOn string, today time.Time) bool {
	return expiresOn < today.UTC().Format(DateLayout)
}

func Unique(ids []uuid.UUID) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

func NewDocuments(have, want []uuid.UUID) []uuid.UUID {
	var out []uuid.UUID
	for _, id := range want {
		if !slices.Contains(have, id) {
			out = append(out, id)
		}
	}
	return out
}

type ListQuery struct {
	Kind           string
	DepartmentID   *uuid.UUID
	ClientID       *uuid.UUID
	TitlePrefix    string
	ExpiringBefore *string
	IncludeRetired bool
	After          *uuid.UUID
	Limit          int
}

type Entry struct {
	Item    Item
	Version Version
}

type VersionQuery struct {
	After *int
	Limit int
}

type ExpiryPosition struct {
	ExpiresOn string
	ItemID    uuid.UUID
}

type ExpiryQuery struct {
	Departments []uuid.UUID
	Today       string
	After       *ExpiryPosition
	Limit       int
}

func (e Entry) Position() uuid.UUID { return e.Item.ID }

func (e Entry) ExpiryPosition() ExpiryPosition {
	return ExpiryPosition{ExpiresOn: e.Item.ExpiresOn, ItemID: e.Item.ID}
}
