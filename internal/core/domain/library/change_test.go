package library

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/change"
)

func TestChangesOfAFirstVersionNameEveryFieldItSets(t *testing.T) {
	doc := uuid.New()
	after := Version{Title: "Policy", ValidUntil: text("2031-01-01"), DocumentIDs: []uuid.UUID{doc}}

	ch := Changes(Version{}, after, []string{FieldSummary})

	assert.Equal(t, []string{FieldTitle, FieldValidUntil, FieldDocuments, FieldSummary}, ch.Fields)
	assert.Equal(t, map[string]string{
		FieldValidUntil: change.Hash("2031-01-01"),
		FieldDocuments:  change.Hash([]uuid.UUID{doc}),
	}, ch.Hashes, "a clear date or list carries the hash of its new value; a title and an encrypted field carry a name only")
}

func TestChangesOfARetirementNameTheFlagOnly(t *testing.T) {
	before := Version{Title: "Policy", ReviewBy: text("2031-01-01")}
	after := before
	after.Retired = true

	ch := Changes(before, after, nil)

	assert.Equal(t, []string{FieldRetired}, ch.Fields)
	assert.Equal(t, change.Hash(true), ch.Hashes[FieldRetired])
}

func TestChangesOfAnUnchangedVersionAreEmpty(t *testing.T) {
	v := Version{Title: "Policy", ReviewBy: text("2031-01-01"), DocumentIDs: []uuid.UUID{uuid.New()}}

	assert.Empty(t, Changes(v, v, nil).Fields)
}

func TestChangesNameAMovedDateAndTheListOfDocuments(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	before := Version{Title: "P", ValidUntil: text("2030-01-01"), DocumentIDs: []uuid.UUID{a}}
	after := Version{Title: "P", ReviewBy: text("2031-01-01"), DocumentIDs: []uuid.UUID{a, b}}

	ch := Changes(before, after, nil)

	assert.Equal(t, []string{FieldValidUntil, FieldReviewBy, FieldDocuments}, ch.Fields)
	assert.Equal(t, change.Hash([]uuid.UUID{a, b}), ch.Hashes[FieldDocuments])
}

func TestProtectedChangesNameTheSummaryAndTheAnswer(t *testing.T) {
	assert.Empty(t, ProtectedChanges(Protected{Summary: text("s")}, Protected{Summary: text("s")}))
	assert.Equal(t, []string{FieldSummary}, ProtectedChanges(Protected{}, Protected{Summary: text("s")}))
	assert.Equal(t, []string{FieldSummary, FieldAnswerText}, ProtectedChanges(Protected{Summary: text("a")}, Protected{Summary: text("b"), AnswerText: text("t")}))
	assert.Equal(t, []string{FieldAnswerText}, ProtectedChanges(Protected{AnswerText: text("t")}, Protected{}))
}

func TestPayloadCarriesTheVersionAndNoText(t *testing.T) {
	client, doc := uuid.New(), uuid.New()
	item := Item{ID: uuid.New(), Kind: KindStandingQualification, ClientID: &client}
	v := Version{ID: uuid.New(), No: 2, ReviewBy: text("2031-01-01"), DocumentIDs: []uuid.UUID{doc}, Retired: true, CreatedAt: time.Now()}

	p := Payload(item, v, 7)

	assert.Equal(t, VersionedPayload{
		ItemID: item.ID, VersionID: v.ID, VersionNo: 2, RestoreEpoch: 7, Kind: KindStandingQualification, ClientID: &client,
		ReviewBy: text("2031-01-01"), DocumentIDs: []uuid.UUID{doc}, Retired: true,
	}, p)
	assert.NotNil(t, Payload(item, Version{ID: v.ID, No: 1, ValidUntil: text("2031-01-01")}, 1).DocumentIDs, "the list is never null")
}
