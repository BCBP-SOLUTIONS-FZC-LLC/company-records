package vendor

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/contact"
)

var (
	idA = uuid.MustParse("00000000-0000-7000-8000-00000000000a")
	idB = uuid.MustParse("00000000-0000-7000-8000-00000000000b")
	idC = uuid.MustParse("00000000-0000-7000-8000-00000000000c")
)

func decode(t *testing.T, body string) Fields {
	t.Helper()
	var f Fields
	require.NoError(t, json.Unmarshal([]byte(body), &f))
	return f
}

func TestValidStatusAcceptsTheThreeApprovalStatusesOnly(t *testing.T) {
	for _, s := range []string{Approved, NotApproved, PendingPrequalification} {
		assert.True(t, ValidStatus(s), s)
	}
	assert.False(t, ValidStatus("APPROVED"))
	assert.False(t, ValidStatus(""))
}

func TestTradesAreHeldByIdAndSortedByNameIgnoringCaseThenId(t *testing.T) {
	trades := []TradeRef{{ID: idC, Name: "beta"}, {ID: idB, Name: "Alpha"}, {ID: idA, Name: "ALPHA"}, {ID: idA, Name: "zulu"}}

	SortTrades(trades)

	assert.Equal(t, []uuid.UUID{idA, idB, idC, idA}, Vendor{Trades: trades}.TradeIDs())
	assert.Empty(t, Vendor{}.TradeIDs())
}

func TestProtectedIsEmptyWithNoContactsAndNoNotes(t *testing.T) {
	note := "n"
	assert.True(t, Protected{}.Empty())
	assert.False(t, Protected{Notes: &note}.Empty())
	assert.False(t, Protected{Contacts: []contact.Contact{{Name: "A", Email: "a@x.example"}}}.Empty())
}

func TestProtectedEmailsAreNormalisedInContactOrder(t *testing.T) {
	p := Protected{Contacts: []contact.Contact{{Name: "A", Email: " A@X.example "}, {Name: "B", Email: "b@x.example"}}}

	assert.Equal(t, []string{"a@x.example", "b@x.example"}, p.Emails())
}

func TestProtectedChangesNameWhatDiffers(t *testing.T) {
	one, two := "one", "two"
	a := contact.Contact{Name: "A", Email: "a@x.example"}
	b := contact.Contact{Name: "B", Email: "b@x.example"}
	cases := []struct {
		name          string
		before, after Protected
		want          []string
	}{
		{"nothing", Protected{Contacts: []contact.Contact{a}, Notes: &one}, Protected{Contacts: []contact.Contact{a}, Notes: &one}, nil},
		{"contacts", Protected{Contacts: []contact.Contact{a}}, Protected{Contacts: []contact.Contact{b}}, []string{FieldContacts}},
		{"notes set", Protected{}, Protected{Notes: &one}, []string{FieldNotes}},
		{"notes cleared", Protected{Notes: &one}, Protected{}, []string{FieldNotes}},
		{"notes changed", Protected{Notes: &one}, Protected{Notes: &two}, []string{FieldNotes}},
		{"both", Protected{Contacts: []contact.Contact{a}, Notes: &one}, Protected{Notes: &two}, []string{FieldContacts, FieldNotes}},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, ProtectedChanges(c.before, c.after), c.name)
	}
}

func TestABodyFieldIsAbsentNullOrSetAndOnlyNamedFieldsApply(t *testing.T) {
	erp, until := "ERP-1", "2031-01-02"
	base := Vendor{
		Name: "Old", ERPReference: &erp, PrequalifiedUntil: &until,
		ClientApprovals: map[string]string{idA.String(): Approved}, DocumentIDs: []uuid.UUID{idA},
	}

	untouched := decode(t, `{}`).Apply(base)
	assert.Equal(t, base, untouched)

	cleared := decode(t, `{"erp_reference":null,"prequalified_until":null}`).Apply(base)
	assert.Nil(t, cleared.ERPReference)
	assert.Nil(t, cleared.PrequalifiedUntil)
	assert.Equal(t, "Old", cleared.Name)

	set := decode(t, `{"name":"New","erp_reference":"E2","prequalified_until":"2032-03-04",`+
		`"client_approvals":{"`+idB.String()+`":"not_approved"},"prequalification_document_ids":["`+idB.String()+`","`+idB.String()+`"]}`).Apply(base)
	assert.Equal(t, "New", set.Name)
	assert.Equal(t, "E2", *set.ERPReference)
	assert.Equal(t, "2032-03-04", *set.PrequalifiedUntil)
	assert.Equal(t, map[string]string{idB.String(): NotApproved}, set.ClientApprovals)
	assert.Equal(t, []uuid.UUID{idB}, set.DocumentIDs, "a repeated id is named once")
}

func TestApplyLeavesTheVendorItWasGivenAlone(t *testing.T) {
	base := Vendor{ClientApprovals: map[string]string{idA.String(): Approved}, DocumentIDs: []uuid.UUID{idA}}

	got := decode(t, `{}`).Apply(base)
	got.ClientApprovals[idB.String()] = Approved
	got.DocumentIDs[0] = idB

	assert.Equal(t, map[string]string{idA.String(): Approved}, base.ClientApprovals)
	assert.Equal(t, []uuid.UUID{idA}, base.DocumentIDs)
}

func TestUniqueKeepsTheFirstOfARepeatedIdInOrder(t *testing.T) {
	assert.Equal(t, []uuid.UUID{idB, idA, idC}, Unique([]uuid.UUID{idB, idA, idB, idC, idA}))
	assert.Empty(t, Unique(nil))
}

func TestWantedTradesAreNilWhenTheBodyNamesNoListAndDeduplicatedWhenItDoes(t *testing.T) {
	assert.Nil(t, decode(t, `{}`).WantedTrades())
	assert.Equal(t, []uuid.UUID{idB, idA}, decode(t, `{"trade_ids":["`+idB.String()+`","`+idA.String()+`","`+idB.String()+`"]}`).WantedTrades())
	assert.NotNil(t, decode(t, `{"trade_ids":[]}`).WantedTrades(), "an empty list clears the trades")
}

func TestTheProtectedFieldsAreTouchedWhenTheBodyNamesContactsOrNotes(t *testing.T) {
	assert.False(t, decode(t, `{"name":"x"}`).TouchesProtected())
	assert.True(t, decode(t, `{"contacts":[]}`).TouchesProtected())
	assert.True(t, decode(t, `{"notes":null}`).TouchesProtected())
}

func TestApplyProtectedReplacesWhatTheBodyNamesWhole(t *testing.T) {
	old := "old"
	held := Protected{Contacts: []contact.Contact{{Name: "A", Email: "a@x.example"}}, Notes: &old}

	assert.Equal(t, held, decode(t, `{"name":"x"}`).ApplyProtected(held))

	cleared := decode(t, `{"contacts":null,"notes":null}`).ApplyProtected(held)
	assert.Empty(t, cleared.Contacts)
	assert.Nil(t, cleared.Notes)

	replaced := decode(t, `{"contacts":[{"name":"B","email":"b@x.example"}],"notes":"new"}`).ApplyProtected(held)
	assert.Equal(t, []contact.Contact{{Name: "B", Email: "b@x.example"}}, replaced.Contacts)
	assert.Equal(t, "new", *replaced.Notes)
	assert.Equal(t, "old", old, "the held notes are not written through")
}

func TestNewTradesAndNewDocumentsAreTheIdsTheVendorDoesNotHoldYet(t *testing.T) {
	have := []TradeRef{{ID: idA}, {ID: idB, Retired: true}}

	assert.Equal(t, []uuid.UUID{idC}, NewTrades(have, []uuid.UUID{idA, idC, idB}))
	assert.Empty(t, NewTrades(have, []uuid.UUID{idB}))
	assert.Equal(t, []uuid.UUID{idC}, NewDocuments([]uuid.UUID{idA, idB}, []uuid.UUID{idB, idC}))
	assert.Empty(t, NewDocuments([]uuid.UUID{idA}, nil))
}

func TestApprovalKeysAreWrittenAsLowerCaseUuidsAndANonUuidKeyIsReported(t *testing.T) {
	upper := "00000000-0000-7000-8000-00000000000A"

	canon, clients, invalid := CanonicalApprovals(map[string]string{upper: Approved, idB.String(): NotApproved, "nope": Approved, "also-no": Approved})

	assert.Equal(t, map[string]string{idA.String(): Approved, idB.String(): NotApproved}, canon)
	assert.Equal(t, []uuid.UUID{idA, idB}, clients)
	assert.Equal(t, []string{"also-no", "nope"}, invalid)

	collapsed, _, invalid := CanonicalApprovals(map[string]string{upper: Approved, idA.String(): NotApproved})
	assert.Equal(t, map[string]string{idA.String(): NotApproved}, collapsed, "two keys of one client in two cases collapse to the later one by sorted key")
	assert.Empty(t, invalid)
}

func TestNewClientsAreTheOnesTheVendorHeldNoStatusFor(t *testing.T) {
	have := map[string]string{idA.String(): Approved}

	got := NewClients(have, map[string]string{idA.String(): NotApproved, idC.String(): Approved, idB.String(): Approved})

	assert.Equal(t, []uuid.UUID{idB, idC}, got)
	assert.Empty(t, NewClients(have, nil))
}

func TestAnEntryPositionIsItsNameKeyAndId(t *testing.T) {
	e := Entry{Vendor: Vendor{ID: idA, Name: "Ünï"}, NameKey: "ünï"}

	assert.Equal(t, Position{NameKey: "ünï", ID: idA}, e.Position())
}
