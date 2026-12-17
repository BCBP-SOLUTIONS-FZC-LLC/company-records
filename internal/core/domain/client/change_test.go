package client

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestChangesNameTheChangedFieldsInOrderAndHashClearValuesOnly(t *testing.T) {
	before := Client{Name: "Acme", Kind: KindOwner, Sector: str("energy"), PackagingRules: json.RawMessage(`{ "max_file_bytes": 2097152 }`)}
	after := before
	after.Name = "Acme Ltd"
	after.Sector = nil
	after.Region = str("north")
	after.PackagingRules = json.RawMessage(`{"max_file_bytes":3145728}`)

	ch := Changes(before, after, []string{FieldContacts})

	assert.Equal(t, []string{FieldName, FieldSector, FieldRegion, FieldPackagingRules, FieldContacts}, ch.Fields)
	assert.Equal(t, map[string]string{
		FieldName:           sha(`"Acme Ltd"`),
		FieldSector:         sha(`null`),
		FieldRegion:         sha(`"north"`),
		FieldPackagingRules: sha(`{"max_file_bytes":3145728}`),
	}, ch.Hashes, "an encrypted field has a name and no hash")
}

func TestChangesSeeNoChangeInARuleSetReadBackFromJSONB(t *testing.T) {
	a := Client{Name: "Acme", Kind: KindOwner, PackagingRules: json.RawMessage(`{"entries":[{"source":"deliverable:a"}],"max_file_bytes":2097152}`)}
	b := a
	b.PackagingRules = json.RawMessage(`{"entries": [{"source": "deliverable:a"}], "max_file_bytes": 2097152}`)

	assert.Empty(t, Changes(a, b, nil).Fields)
}

func TestChangesOfAnArchiveAndARestoreNameArchivedAt(t *testing.T) {
	at := time.Date(2030, 5, 6, 7, 8, 9, 123456000, time.UTC)
	active := Client{Name: "Acme", Kind: KindOwner}
	archived := active
	archived.ArchivedAt = &at

	archive := Changes(active, archived, nil)
	restore := Changes(archived, active, nil)

	assert.Equal(t, []string{FieldArchivedAt}, archive.Fields)
	assert.Equal(t, sha(`"2030-05-06T07:08:09.123456Z"`), archive.Hashes[FieldArchivedAt])
	assert.Equal(t, []string{FieldArchivedAt}, restore.Fields)
	assert.Equal(t, sha(`null`), restore.Hashes[FieldArchivedAt])
}

func TestChangesOfACreationListEveryFieldGiven(t *testing.T) {
	created := Client{Name: "Acme", Kind: KindConsultant, PortalURL: str("https://acme.example/p")}

	ch := Changes(Client{}, created, []string{FieldAddresses})

	assert.Equal(t, []string{FieldName, FieldKind, FieldPortalURL, FieldAddresses}, ch.Fields)
}

func TestMetadataCarriesTheVersionTheFieldsAndTheHashes(t *testing.T) {
	ch := Change{Fields: []string{FieldName}, Hashes: map[string]string{FieldName: "abc"}}

	assert.Equal(t, map[string]any{"record_version": int64(3), "fields": []string{FieldName}, "hashes": map[string]string{FieldName: "abc"}}, ch.Metadata(3))
}

func TestPayloadIsTheEventOfTheAsyncAPI(t *testing.T) {
	id := uuid.New()
	at := time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)
	c := Client{ID: id, Name: "Acme", Kind: KindOwner, Sector: str("energy"), RecordVersion: 4, ArchivedAt: &at,
		PackagingRules: json.RawMessage(`{ "max_file_bytes": 2097152 }`), Ciphertext: "vault:v1:secret"}

	raw, err := json.Marshal(Payload(c, 7))

	require.NoError(t, err)
	assert.JSONEq(t, `{"client_id":"`+id.String()+`","record_version":4,"restore_epoch":7,"name":"Acme","kind":"owner","sector":"energy","region":null,
		"packaging_rules":{"max_file_bytes":2097152},"archived_at":"2030-05-06T07:08:09Z"}`, string(raw))
	assert.NotContains(t, string(raw), "secret", "the event carries no contact")
}

func TestPayloadOfAClientWithoutRulesCarriesNull(t *testing.T) {
	raw, err := json.Marshal(Payload(Client{Name: "Acme", Kind: KindOwner}, 1))

	require.NoError(t, err)
	assert.Contains(t, string(raw), `"packaging_rules":null`)
	assert.Contains(t, string(raw), `"archived_at":null`)
}

func TestEntryPositionIsTheKeysetOfTheList(t *testing.T) {
	id := uuid.New()

	assert.Equal(t, Position{NameKey: "acme", ID: id}, Entry{Client: Client{ID: id, Name: "ACME"}, NameKey: "acme"}.Position())
}
