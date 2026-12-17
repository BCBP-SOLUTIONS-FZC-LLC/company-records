package contact

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNormalizeEmailTrimsAndLowerCases(t *testing.T) {
	assert.Equal(t, "ann.lee@acme.example", NormalizeEmail("  Ann.Lee@ACME.example "))
}

func TestEmailsAreNormalisedInContactOrder(t *testing.T) {
	list := []Contact{{Name: "B", Email: " B@X.org"}, {Name: "A", Email: "a@x.org"}}

	assert.Equal(t, []string{"b@x.org", "a@x.org"}, Emails(list))
	assert.Empty(t, Emails(nil))
}
