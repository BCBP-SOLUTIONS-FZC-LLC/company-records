package client

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func str(s string) *string { return &s }

func decode(t *testing.T, body string) Fields {
	t.Helper()
	var f Fields
	require.NoError(t, json.Unmarshal([]byte(body), &f))
	return f
}

func TestFieldTellsAbsentFromNullFromSet(t *testing.T) {
	f := decode(t, `{"name":"Acme","sector":null}`)

	assert.True(t, f.Name.Present)
	assert.Equal(t, "Acme", *f.Name.Value)
	assert.True(t, f.Sector.Present, "null is a field that is present")
	assert.Nil(t, f.Sector.Value)
	assert.False(t, f.Region.Present)
	assert.Nil(t, f.Region.Value)
}

func TestFieldRefusesAWrongTypeAndAnUnknownKeyInsideAContact(t *testing.T) {
	var f Fields

	assert.Error(t, json.Unmarshal([]byte(`{"name":5}`), &f))
	assert.Error(t, json.Unmarshal([]byte(`{"contacts":[{"name":"A","email":"a@x.org","fax":"1"}]}`), &f), "a contact holds no other key")
	assert.NoError(t, json.Unmarshal([]byte(`{"contacts":[{"name":"A","email":"a@x.org","phone":"1","role":"r"}]}`), &f))
}

func TestApplySetsOnlyTheFieldsTheBodyNames(t *testing.T) {
	before := Client{ID: uuid.New(), Name: "Acme", Kind: KindOwner, Sector: str("energy"), Region: str("north"), PortalURL: str("https://acme.example/portal")}

	after, err := decode(t, `{"name":"Acme Ltd","region":null,"portal_url":"https://acme.example/new"}`).Apply(before)

	require.NoError(t, err)
	assert.Equal(t, "Acme Ltd", after.Name)
	assert.Equal(t, KindOwner, after.Kind)
	assert.Equal(t, "energy", *after.Sector)
	assert.Nil(t, after.Region, "null clears the field")
	assert.Equal(t, "https://acme.example/new", *after.PortalURL)
	assert.Equal(t, "Acme", before.Name, "the client given is left as it was")
}

func TestApplyStoresARuleSetInItsCanonicalFormAndNullClearsIt(t *testing.T) {
	f := decode(t, `{"packaging_rules":{"max_file_bytes":2097152,"entries":[{"format":"pdf","source":"deliverable:forms"}]}}`)

	set, err := f.Apply(Client{})
	require.NoError(t, err)
	assert.JSONEq(t, `{"entries":[{"source":"deliverable:forms","format":"pdf"}],"max_file_bytes":2097152}`, string(set.PackagingRules))

	cleared, err := decode(t, `{"packaging_rules":null}`).Apply(set)
	require.NoError(t, err)
	assert.Nil(t, cleared.PackagingRules)
}

func TestApplyRefusesARuleSetOutsideTheSchema(t *testing.T) {
	_, err := decode(t, `{"packaging_rules":{"colour":"red"}}`).Apply(Client{})

	assert.Equal(t, "rules", rulesPath(t, err))
	_, err = decode(t, `{"packaging_rules":[1]}`).Apply(Client{})
	assert.Equal(t, "rules", rulesPath(t, err))
}

func TestProtectedFieldsAreAppliedWholeAndEachListOnItsOwn(t *testing.T) {
	was := Protected{Contacts: []Contact{{Name: "Ann", Email: "ann@acme.example"}}, CorrespondenceAddresses: []string{"1 High Street"}}

	onlyContacts := decode(t, `{"contacts":[{"name":"Bob","email":"bob@acme.example"}]}`)
	now := onlyContacts.ApplyProtected(was)
	assert.Equal(t, []Contact{{Name: "Bob", Email: "bob@acme.example"}}, now.Contacts, "the list is replaced, not merged")
	assert.Equal(t, was.CorrespondenceAddresses, now.CorrespondenceAddresses)
	assert.True(t, onlyContacts.TouchesProtected())

	cleared := decode(t, `{"correspondence_addresses":[]}`).ApplyProtected(was)
	assert.Empty(t, cleared.CorrespondenceAddresses)
	assert.Equal(t, was.Contacts, cleared.Contacts)

	assert.False(t, decode(t, `{"name":"Acme"}`).TouchesProtected())
	assert.Equal(t, was, decode(t, `{"name":"Acme"}`).ApplyProtected(was))
}

func TestProtectedEmptyAndItsChangedFields(t *testing.T) {
	assert.True(t, Protected{}.Empty())
	assert.False(t, Protected{CorrespondenceAddresses: []string{"a"}}.Empty())

	a := Protected{Contacts: []Contact{{Name: "Ann", Email: "ann@x.org"}}, CorrespondenceAddresses: []string{"a"}}
	b := Protected{Contacts: []Contact{{Name: "Ann", Email: "ann@x.org"}}, CorrespondenceAddresses: []string{"b"}}

	assert.Equal(t, []string{FieldAddresses}, ProtectedChanges(a, b))
	assert.Equal(t, []string{FieldContacts, FieldAddresses}, ProtectedChanges(Protected{}, a))
	assert.Empty(t, ProtectedChanges(a, a))
}

func TestNormalizeEmailTrimsAndLowerCases(t *testing.T) {
	assert.Equal(t, "ann.lee@acme.example", NormalizeEmail("  Ann.Lee@ACME.example "))
}

func TestProtectedEmailsAreNormalisedAndInOrder(t *testing.T) {
	p := Protected{Contacts: []Contact{{Email: "B@x.org"}, {Email: " a@x.org"}}}

	assert.Equal(t, []string{"b@x.org", "a@x.org"}, p.Emails())
}
