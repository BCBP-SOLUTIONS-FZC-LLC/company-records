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

func TestEmailsAreNormalisedInContactOrder(t *testing.T) {
	list := []Contact{{Name: "B", Email: " B@X.org"}, {Name: "A", Email: "a@x.org"}}

	assert.Equal(t, []string{"b@x.org", "a@x.org"}, Emails(list))
	assert.Empty(t, Emails(nil))
}
