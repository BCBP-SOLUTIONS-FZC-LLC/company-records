package library

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
)

func text(s string) *string { return &s }

func codeOf(t *testing.T, err error) string {
	t.Helper()
	var e *errcode.Error
	require.ErrorAs(t, err, &e)
	return e.Code.Name()
}

func TestKindsAreTheSevenOfTheLibrary(t *testing.T) {
	for _, k := range []string{"cv", "certificate", "financial_statement", "project_sheet", "policy", "standing_qualification", "approved_answer"} {
		assert.True(t, ValidKind(k), k)
	}
	for _, k := range []string{"", "CV", "template", "approved-answer"} {
		assert.False(t, ValidKind(k), k)
	}
}

func TestWarningWindowIs90DaysForCertificatesAndFinancialStatementsAnd60ForTheRest(t *testing.T) {
	assert.Equal(t, 90, WarningDays(KindCertificate))
	assert.Equal(t, 90, WarningDays(KindFinancialStatement))
	for _, k := range []string{KindCV, KindProjectSheet, KindPolicy, KindStandingQualification, KindApprovedAnswer} {
		assert.Equal(t, 60, WarningDays(k), k)
	}
	assert.ElementsMatch(t, []string{KindCertificate, KindFinancialStatement}, LongWindowKinds())
}

func TestContentCheck(t *testing.T) {
	cases := []struct {
		name string
		kind string
		c    Content
		want string
	}{
		{"a validity end alone", KindPolicy, Content{ValidUntil: text("2031-01-01")}, ""},
		{"a review-by date alone", KindPolicy, Content{ReviewBy: text("2031-01-01")}, ""},
		{"neither date", KindPolicy, Content{}, "LIBRARY_VALIDITY_REQUIRED"},
		{"both dates", KindPolicy, Content{ValidUntil: text("2031-01-01"), ReviewBy: text("2030-01-01")}, "LIBRARY_VALIDITY_REQUIRED"},
		{"an answer on an approved answer", KindApprovedAnswer, Content{AnswerText: text("We comply."), ReviewBy: text("2031-01-01")}, ""},
		{"an answer on another kind", KindPolicy, Content{AnswerText: text("We comply."), ReviewBy: text("2031-01-01")}, "LIBRARY_FIELD_INVALID"},
		{"a field fault is named before a date fault", KindCV, Content{AnswerText: text("x")}, "LIBRARY_FIELD_INVALID"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.c.Check(c.kind)
			if c.want == "" {
				assert.NoError(t, err)
				return
			}
			assert.Equal(t, c.want, codeOf(t, err))
		})
	}
}

func TestCheckNewHoldsTheClientToStandingQualifications(t *testing.T) {
	client := uuid.New()
	dated := Content{ValidUntil: text("2031-01-01")}
	cases := []struct {
		name   string
		kind   string
		client *uuid.UUID
		want   string
	}{
		{"a standing qualification with its client", KindStandingQualification, &client, ""},
		{"a standing qualification with no client", KindStandingQualification, nil, "LIBRARY_FIELD_INVALID"},
		{"a client on another kind", KindCertificate, &client, "LIBRARY_FIELD_INVALID"},
		{"another kind with no client", KindCertificate, nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := CheckNew(c.kind, c.client, dated)
			if c.want == "" {
				assert.NoError(t, err)
				return
			}
			assert.Equal(t, c.want, codeOf(t, err))
		})
	}

	assert.Equal(t, "LIBRARY_VALIDITY_REQUIRED", codeOf(t, CheckNew(KindCV, nil, Content{})), "the content is checked too")
}

func TestItemStateChecks(t *testing.T) {
	open := Item{CurrentVersionNo: 3}
	retired := Item{CurrentVersionNo: 3, Retired: true}

	assert.NoError(t, open.CheckVersion(3))
	err := open.CheckVersion(2)
	assert.Equal(t, "OPTIMISTIC_LOCK_CONFLICT", codeOf(t, err))
	var e *errcode.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 3, e.Extensions["current_version_no"])

	assert.NoError(t, open.CheckOpen())
	assert.Equal(t, "LIBRARY_ITEM_RETIRED", codeOf(t, retired.CheckOpen()))
	assert.NoError(t, retired.CheckRetired())
	assert.Equal(t, "LIBRARY_ITEM_NOT_RETIRED", codeOf(t, open.CheckRetired()))
}

func TestVersionExpiresOnItsValidityEndOrElseItsReviewDate(t *testing.T) {
	assert.Equal(t, "2031-01-01", Version{ValidUntil: text("2031-01-01")}.ExpiresOn())
	assert.Equal(t, "2030-06-30", Version{ReviewBy: text("2030-06-30")}.ExpiresOn())
}

func TestExpiredIsStrictlyBeforeTodayInUTC(t *testing.T) {
	today := time.Date(2030, 5, 6, 23, 59, 59, 0, time.UTC)

	assert.True(t, Expired("2030-05-05", today))
	assert.False(t, Expired("2030-05-06", today), "a day that is today has not passed")
	assert.False(t, Expired("2030-05-07", today))
	east := time.Date(2030, 5, 6, 1, 0, 0, 0, time.FixedZone("east", 3*3600))
	assert.False(t, Expired("2030-05-05", east), "the instant is read in UTC, where it is still 5 May")
	assert.True(t, Expired("2030-05-04", east))
}

func TestFollowingCarriesTheContentForwardUnderANewIdAndNumber(t *testing.T) {
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	doc := uuid.New()
	prev := Version{
		ID: uuid.New(), TenantID: uuid.New(), ItemID: uuid.New(), No: 4, Title: "Policy", ValidUntil: text("2031-01-01"),
		DocumentIDs: []uuid.UUID{doc}, RecordedBy: uuid.New(), Ciphertext: "ct", CreatedAt: at.Add(-time.Hour),
	}
	id, by := uuid.New(), uuid.New()

	next := prev.Following(id, by, at, true)

	assert.Equal(t, Version{
		ID: id, TenantID: prev.TenantID, ItemID: prev.ItemID, No: 5, Title: "Policy", ValidUntil: text("2031-01-01"),
		DocumentIDs: []uuid.UUID{doc}, Retired: true, RecordedBy: by, CreatedAt: at,
	}, next, "the ciphertext is bound to its row and is sealed again by the caller")

	require.Len(t, next.DocumentIDs, 1)
	next.DocumentIDs[0] = uuid.New()
	assert.Equal(t, doc, prev.DocumentIDs[0], "the two versions share no list")
}

func TestContentOfAVersionAndItsProtectedObject(t *testing.T) {
	v := Version{Title: "T", ValidUntil: text("2031-01-01"), DocumentIDs: []uuid.UUID{uuid.New()}}
	c := v.Content()

	assert.Equal(t, Content{Title: "T", ValidUntil: v.ValidUntil, DocumentIDs: v.DocumentIDs}, c)
	assert.True(t, c.Protected().Empty())
	assert.Equal(t, Protected{Summary: text("s"), AnswerText: text("a")}, Content{Summary: text("s"), AnswerText: text("a")}.Protected())
	assert.False(t, Protected{Summary: text("s")}.Empty())
	assert.False(t, Protected{AnswerText: text("a")}.Empty())
}

func TestUniqueKeepsTheFirstOfARepeatedId(t *testing.T) {
	a, b := uuid.New(), uuid.New()

	assert.Equal(t, []uuid.UUID{a, b}, Unique([]uuid.UUID{a, b, a, b, b}))
	assert.NotNil(t, Unique(nil))
	assert.Empty(t, Unique(nil))
}

func TestNewDocumentsAreTheIdsTheVersionDidNotName(t *testing.T) {
	a, b, c := uuid.New(), uuid.New(), uuid.New()

	assert.Equal(t, []uuid.UUID{b, c}, NewDocuments([]uuid.UUID{a}, []uuid.UUID{a, b, c}))
	assert.Empty(t, NewDocuments([]uuid.UUID{a, b}, []uuid.UUID{b}))
	assert.Equal(t, []uuid.UUID{a}, NewDocuments(nil, []uuid.UUID{a}))
}

func TestEntryPositionsNameTheLastRowOfAPage(t *testing.T) {
	id := uuid.New()
	e := Entry{Item: Item{ID: id, ExpiresOn: "2030-06-01"}}

	assert.Equal(t, id, e.Position())
	assert.Equal(t, ExpiryPosition{ExpiresOn: "2030-06-01", ItemID: id}, e.ExpiryPosition())
}
