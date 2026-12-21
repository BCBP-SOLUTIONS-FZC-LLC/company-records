package vendor

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/change"
)

func vendorAt() Vendor {
	erp, until := "ERP-1", "2031-01-02"
	return Vendor{
		ID: idA, Name: "Acme", ERPReference: &erp, PrequalifiedUntil: &until,
		Trades:          []TradeRef{{ID: idA, Name: "a"}, {ID: idB, Name: "b"}},
		ClientApprovals: map[string]string{idC.String(): Approved}, DocumentIDs: []uuid.UUID{idA}, RecordVersion: 3,
	}
}

func TestNothingChangedNamesNoField(t *testing.T) {
	before := vendorAt()
	after := vendorAt()
	after.Trades = []TradeRef{{ID: idB, Name: "b"}, {ID: idA, Name: "a"}}

	assert.Empty(t, Changes(before, after, nil).Fields, "the trades are a set")
}

func TestEachFieldThatDiffersIsNamedWithTheHashOfItsNewValue(t *testing.T) {
	archived := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	other, until := "ERP-2", "2032-01-01"
	cases := []struct {
		name  string
		edit  func(*Vendor)
		field string
		value any
	}{
		{"name", func(v *Vendor) { v.Name = "Acme 2" }, FieldName, "Acme 2"},
		{"erp", func(v *Vendor) { v.ERPReference = &other }, FieldERPReference, &other},
		{"erp cleared", func(v *Vendor) { v.ERPReference = nil }, FieldERPReference, (*string)(nil)},
		{"trades", func(v *Vendor) { v.Trades = []TradeRef{{ID: idC}} }, FieldTrades, []string{idC.String()}},
		{"approvals", func(v *Vendor) { v.ClientApprovals = map[string]string{idC.String(): NotApproved} }, FieldClientApprovals, map[string]string{idC.String(): NotApproved}},
		{"approvals added", func(v *Vendor) { v.ClientApprovals[idA.String()] = Approved }, FieldClientApprovals, map[string]string{idC.String(): Approved, idA.String(): Approved}},
		{"approvals cleared", func(v *Vendor) { v.ClientApprovals = nil }, FieldClientApprovals, map[string]string{}},
		{"until", func(v *Vendor) { v.PrequalifiedUntil = &until }, FieldPrequalifiedUntil, &until},
		{"documents", func(v *Vendor) { v.DocumentIDs = []uuid.UUID{idB} }, FieldDocuments, []uuid.UUID{idB}},
		{"documents cleared", func(v *Vendor) { v.DocumentIDs = nil }, FieldDocuments, []uuid.UUID{}},
		{"archived", func(v *Vendor) { v.ArchivedAt = &archived }, FieldArchivedAt, &archived},
	}
	for _, c := range cases {
		after := vendorAt()
		c.edit(&after)

		got := Changes(vendorAt(), after, nil)

		assert.Equal(t, []string{c.field}, got.Fields, c.name)
		assert.Equal(t, change.Hash(c.value), got.Hashes[c.field], c.name)
	}
}

func TestAnEncryptedFieldIsNamedAndNeverHashed(t *testing.T) {
	got := Changes(vendorAt(), vendorAt(), []string{FieldContacts, FieldNotes})

	assert.Equal(t, []string{FieldContacts, FieldNotes}, got.Fields)
	assert.Empty(t, got.Hashes)
}

func TestTheEventCarriesTheContractFieldsAndNoContactNoteOrTrade(t *testing.T) {
	v := vendorAt()
	v.RecordVersion = 5

	raw, err := json.Marshal(Payload(v, 2))

	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.Equal(t, map[string]any{
		"vendor_id": idA.String(), "record_version": float64(5), "restore_epoch": float64(2), "name": "Acme",
		"client_approvals": map[string]any{idC.String(): "approved"}, "prequalified_until": "2031-01-02",
		"prequalification_document_ids": []any{idA.String()}, "archived_at": nil,
	}, got)
}

func TestTheEventNamesEmptyListsAndMapsNotNull(t *testing.T) {
	raw, err := json.Marshal(Payload(Vendor{ID: idA, Name: "x"}, 1))

	require.NoError(t, err)
	assert.Contains(t, string(raw), `"client_approvals":{}`)
	assert.Contains(t, string(raw), `"prequalification_document_ids":[]`)
}
