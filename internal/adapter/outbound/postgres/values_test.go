package postgres

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCiphertextOfAnEmptyStringIsNullAndOfAnyOtherIsValid(t *testing.T) {
	assert.Equal(t, pgtype.Text{}, Ciphertext(""))
	assert.False(t, Ciphertext("").Valid)

	got := Ciphertext("abc")

	assert.True(t, got.Valid)
	assert.Equal(t, "abc", got.String)
}

func TestInstantOfANonUTCTimestampIsTheSameMomentInUTCAndNullIsNil(t *testing.T) {
	zone := time.FixedZone("plus-five", 5*3600)
	local := time.Date(2030, 5, 6, 12, 8, 9, 123000, zone)

	got := Instant(pgtype.Timestamptz{Time: local, Valid: true})

	require.NotNil(t, got)
	assert.True(t, got.Equal(local), "the same moment")
	assert.Equal(t, time.UTC, got.Location())
	assert.Equal(t, time.Date(2030, 5, 6, 7, 8, 9, 123000, time.UTC), *got)
	assert.Nil(t, Instant(pgtype.Timestamptz{}))
}

func TestUUIDStringsOfNoIdsIsAnEmptyListThatIsNeverNilAndAListKeepsItsOrderInCanonicalForm(t *testing.T) {
	assert.NotNil(t, UUIDStrings(nil))
	assert.Empty(t, UUIDStrings(nil))
	assert.NotNil(t, UUIDStrings([]uuid.UUID{}))
	assert.Empty(t, UUIDStrings([]uuid.UUID{}))

	b := uuid.MustParse("00000000-0000-7000-8000-0000000000b2")
	a := uuid.MustParse("00000000-0000-7000-8000-0000000000A1")

	assert.Equal(t, []string{"00000000-0000-7000-8000-0000000000b2", "00000000-0000-7000-8000-0000000000a1"}, UUIDStrings([]uuid.UUID{b, a}))
}
