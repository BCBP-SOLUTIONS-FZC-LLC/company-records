package contact

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseKeyVersionsReadsTheNumbersInNumericOrder(t *testing.T) {
	got, err := parseKeyVersions([]string{"v10", "v2", "v1"})

	require.NoError(t, err)
	assert.Equal(t, []int{1, 2, 10}, got)

	none, err := parseKeyVersions(nil)

	require.NoError(t, err)
	assert.Empty(t, none)
}

func TestParseKeyVersionsRefusesAPrefixThatIsNoNumber(t *testing.T) {
	for _, prefix := range []string{"v", "vx", "", "v1.5"} {
		_, err := parseKeyVersions([]string{"v1", prefix})

		assert.Error(t, err, prefix)
	}
}
