package change

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func text(s string) *string { return &s }

func TestNoteKeepsOnlyAChangedFieldWithTheHashOfItsValue(t *testing.T) {
	c := New()
	c.Note("name", "Acme", true)
	c.Note("kind", "owner", false)

	assert.Equal(t, []string{"name"}, c.Fields)
	assert.Equal(t, map[string]string{"name": Hash("Acme")}, c.Hashes)
	assert.Len(t, Hash("Acme"), 64)
	assert.NotEqual(t, Hash("Acme"), Hash("acme"))
}

func TestHashOfAMapReadsItsKeysInSortedOrder(t *testing.T) {
	forward, backward := map[string]string{}, map[string]string{}
	keys := []string{"a", "b", "c", "d"}
	for i, k := range keys {
		forward[k] = k
		last := keys[len(keys)-1-i]
		backward[last] = last
	}
	sorted := sha256.Sum256([]byte(`{"a":"a","b":"b","c":"c","d":"d"}`))

	assert.Equal(t, hex.EncodeToString(sorted[:]), Hash(forward))
	assert.Equal(t, Hash(forward), Hash(backward))
}

func TestMetadataCopiesTheFieldsSoALaterNoteDoesNotChangeIt(t *testing.T) {
	c := New()
	c.Note("name", "Acme", true)
	meta := c.Metadata(4)
	c.Fields[0] = "other"

	assert.Equal(t, int64(4), meta["record_version"])
	assert.Equal(t, []string{"name"}, meta["fields"])
	assert.Equal(t, c.Hashes, meta["hashes"])
}

func TestVersionMetadataNamesTheVersionNumberAndCopiesTheFields(t *testing.T) {
	c := New()
	c.Note("valid_until", "2031-01-01", true)
	meta := c.VersionMetadata(3)
	c.Fields[0] = "other"

	assert.Equal(t, int64(3), meta["version_no"])
	assert.NotContains(t, meta, "record_version")
	assert.Equal(t, []string{"valid_until"}, meta["fields"])
	assert.Equal(t, c.Hashes, meta["hashes"])
}

func TestEqualTextComparesAbsentAndSetValues(t *testing.T) {
	assert.True(t, EqualText(nil, nil))
	assert.False(t, EqualText(nil, text("a")))
	assert.False(t, EqualText(text("a"), nil))
	assert.True(t, EqualText(text("a"), text("a")))
	assert.False(t, EqualText(text("a"), text("b")))
}

func TestEqualTimeComparesInstantsNotZones(t *testing.T) {
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	same := at.In(time.FixedZone("x", 3600))
	later := at.Add(time.Second)

	assert.True(t, EqualTime(nil, nil))
	assert.False(t, EqualTime(&at, nil))
	assert.False(t, EqualTime(nil, &at))
	assert.True(t, EqualTime(&at, &same))
	assert.False(t, EqualTime(&at, &later))
}
