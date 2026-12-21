package trade

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

var (
	id = uuid.MustParse("00000000-0000-7000-8000-0000000000b1")
	at = time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)
)

func TestChangesNameTheFieldsThatDifferAndHashTheirNewValues(t *testing.T) {
	before := Trade{ID: id, Name: "Civil"}

	renamed := Changes(before, Trade{ID: id, Name: "Civil works"})
	retired := Changes(before, Trade{ID: id, Name: "Civil", RetiredAt: &at})
	returned := Changes(Trade{ID: id, Name: "Civil", RetiredAt: &at}, before)

	assert.Equal(t, []string{FieldName}, renamed.Fields)
	assert.Contains(t, renamed.Hashes, FieldName)
	assert.Equal(t, []string{FieldRetiredAt}, retired.Fields)
	assert.Equal(t, []string{FieldRetiredAt}, returned.Fields)
	assert.Empty(t, Changes(before, before).Fields, "a change that alters nothing names no field")
}

func TestACreatedTradeNamesItsNameOnly(t *testing.T) {
	assert.Equal(t, []string{FieldName}, Changes(Trade{}, Trade{ID: id, Name: "Civil", RecordVersion: 1}).Fields)
}

func TestRetiredFollowsTheRetirementTime(t *testing.T) {
	assert.False(t, Trade{}.Retired())
	assert.True(t, Trade{RetiredAt: &at}.Retired())
}

func TestAnEntryEndsAPageAtItsNameKeyAndId(t *testing.T) {
	e := Entry{Trade: Trade{ID: id, Name: "Civil"}, NameKey: "civil"}

	assert.Equal(t, Position{NameKey: "civil", ID: id}, e.Position())
}
