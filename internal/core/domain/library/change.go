package library

import (
	"slices"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/change"
)

const EventVersioned = "CompanyLibraryItemVersioned"

// Changes lists what a version changed. The title is named only; the dates, the documents and the flag also carry the
// hash of their new value. The protected names are those of the encrypted fields that changed.
func Changes(before, after Version, protected []string) change.Change {
	c := change.New()
	if before.Title != after.Title {
		c.Fields = append(c.Fields, FieldTitle)
	}
	c.Note(FieldValidUntil, after.ValidUntil, !change.EqualText(before.ValidUntil, after.ValidUntil))
	c.Note(FieldReviewBy, after.ReviewBy, !change.EqualText(before.ReviewBy, after.ReviewBy))
	c.Note(FieldDocuments, Unique(after.DocumentIDs), !slices.Equal(before.DocumentIDs, after.DocumentIDs))
	c.Note(FieldRetired, after.Retired, before.Retired != after.Retired)
	c.Fields = append(c.Fields, protected...)
	return c
}

func ProtectedChanges(before, after Protected) []string {
	var names []string
	if !change.EqualText(before.Summary, after.Summary) {
		names = append(names, FieldSummary)
	}
	if !change.EqualText(before.AnswerText, after.AnswerText) {
		names = append(names, FieldAnswerText)
	}
	return names
}

type VersionedPayload struct {
	ItemID       uuid.UUID   `json:"item_id"`
	VersionID    uuid.UUID   `json:"version_id"`
	VersionNo    int         `json:"version_no"`
	RestoreEpoch int64       `json:"restore_epoch"`
	Kind         string      `json:"kind"`
	ClientID     *uuid.UUID  `json:"client_id"`
	ValidUntil   *string     `json:"valid_until"`
	ReviewBy     *string     `json:"review_by"`
	DocumentIDs  []uuid.UUID `json:"document_version_ids"`
	Retired      bool        `json:"retired"`
}

func Payload(item Item, v Version, epoch int64) VersionedPayload {
	return VersionedPayload{
		ItemID: item.ID, VersionID: v.ID, VersionNo: v.No, RestoreEpoch: epoch, Kind: item.Kind,
		ClientID: item.ClientID, ValidUntil: v.ValidUntil, ReviewBy: v.ReviewBy,
		DocumentIDs: Unique(v.DocumentIDs), Retired: v.Retired,
	}
}
