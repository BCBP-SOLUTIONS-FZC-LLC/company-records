package contact

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestContactEncodesNameAndEmailAlwaysAndPhoneAndRoleOnlyWhenSet(t *testing.T) {
	cases := []struct {
		name string
		in   Contact
		want string
	}{
		{"neither phone nor role", Contact{Name: "Ann", Email: "a@x.example"}, `{"name":"Ann","email":"a@x.example"}`},
		{"phone only", Contact{Name: "Ann", Email: "a@x.example", Phone: "123"}, `{"name":"Ann","email":"a@x.example","phone":"123"}`},
		{"role only", Contact{Name: "Ann", Email: "a@x.example", Role: "Buyer"}, `{"name":"Ann","email":"a@x.example","role":"Buyer"}`},
		{"phone and role", Contact{Name: "Ann", Email: "a@x.example", Phone: "123", Role: "Buyer"}, `{"name":"Ann","email":"a@x.example","phone":"123","role":"Buyer"}`},
		{"name and email empty", Contact{}, `{"name":"","email":""}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.in)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(raw), "the key order and the omissions are the stored form")

			var back Contact
			require.NoError(t, json.Unmarshal(raw, &back))
			assert.Equal(t, tc.in, back, "an empty phone or role comes back as absent, which is the same")
		})
	}
}

func TestNormalizeEmailTrimsAndLowerCases(t *testing.T) {
	assert.Equal(t, "ann.lee@acme.example", NormalizeEmail("  Ann.Lee@ACME.example "))
}

func TestWithoutDropsEveryContactOfTheAddressAndKeepsTheOthersInOrder(t *testing.T) {
	ann := Contact{Name: "Ann", Email: "Ann@X.org"}
	bob := Contact{Name: "Bob", Email: "bob@x.org"}
	annAgain := Contact{Name: "Ann (billing)", Email: " ann@x.org "}
	cases := []struct {
		name        string
		list        []Contact
		email       string
		want        []Contact
		wantRemoved bool
	}{
		{"one match", []Contact{bob, ann}, "ann@x.org", []Contact{bob}, true},
		{"every match", []Contact{ann, bob, annAgain}, "ANN@x.org", []Contact{bob}, true},
		{"the address is compared after trimming and lower-casing", []Contact{ann}, "  aNN@X.org", []Contact{}, true},
		{"no match", []Contact{ann, bob}, "cy@x.org", []Contact{ann, bob}, false},
		{"no contacts", nil, "ann@x.org", []Contact{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, removed := Without(tc.list, tc.email)

			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.wantRemoved, removed)
		})
	}
}

func TestWithoutLeavesTheListItWasGivenAlone(t *testing.T) {
	list := []Contact{{Name: "Ann", Email: "ann@x.org"}, {Name: "Bob", Email: "bob@x.org"}}

	_, _ = Without(list, "ann@x.org")

	assert.Equal(t, []Contact{{Name: "Ann", Email: "ann@x.org"}, {Name: "Bob", Email: "bob@x.org"}}, list)
}

func TestFindGivesTheFirstContactOfTheAddress(t *testing.T) {
	first := Contact{Name: "Ann", Email: "ann@x.org"}
	list := []Contact{{Name: "Bob", Email: "bob@x.org"}, first, {Name: "Ann 2", Email: "ANN@x.org"}}

	got, ok := Find(list, " Ann@X.org")
	assert.True(t, ok)
	assert.Equal(t, first, got)

	_, ok = Find(list, "cy@x.org")
	assert.False(t, ok)
}

func TestEmailsAreNormalisedInContactOrder(t *testing.T) {
	list := []Contact{{Name: "B", Email: " B@X.org"}, {Name: "A", Email: "a@x.org"}}

	assert.Equal(t, []string{"b@x.org", "a@x.org"}, Emails(list))
	assert.Empty(t, Emails(nil))
}
