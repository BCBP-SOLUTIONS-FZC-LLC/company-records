package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestReaderRejectsMalformedNumbersAndFlags(t *testing.T) {
	r := &reader{src: MapSource(map[string]string{
		"A_INT": "x", "B_NEG": "-1", "C_COUNT": "0", "D_FLOAT": "NaN", "E_FLOAT": "-1", "F_FLOAT": "abc",
		"G_BOOL": "maybe", "H_DUR": "-5s", "I_DUR": "soon",
	})}

	assert.Equal(t, int64(7), r.integer("A_INT", 7))
	assert.Equal(t, int64(7), r.integer("B_NEG", 7))
	assert.Equal(t, int64(3), r.count("C_COUNT", 3))
	assert.Equal(t, 1.5, r.float("D_FLOAT", 1.5))
	assert.Equal(t, 1.5, r.float("E_FLOAT", 1.5))
	assert.Equal(t, 1.5, r.float("F_FLOAT", 1.5))
	assert.True(t, r.boolean("G_BOOL", true))
	assert.Equal(t, int64(0), r.integer("UNSET", 0))
	assert.Equal(t, 1.5, r.float("UNSET", 1.5))
	assert.False(t, r.boolean("UNSET", false))
	r.duration("H_DUR", 0)
	r.duration("I_DUR", 0)

	err := r.err()
	assert.ErrorIs(t, err, ErrInvalid)
	for _, name := range []string{"A_INT", "B_NEG", "C_COUNT", "D_FLOAT", "E_FLOAT", "F_FLOAT", "G_BOOL", "H_DUR", "I_DUR"} {
		assert.Contains(t, err.Error(), name)
	}
}

func TestReaderReadsValidValues(t *testing.T) {
	r := &reader{src: MapSource(map[string]string{"N": "4", "F": "0.25", "B": "true", "C": "2"})}

	assert.Equal(t, int64(4), r.integer("N", 0))
	assert.Equal(t, 0.25, r.float("F", 0))
	assert.True(t, r.boolean("B", false))
	assert.Equal(t, int64(2), r.count("C", 1))
	assert.NoError(t, r.err())
}

func TestOSSourceReadsTheEnvironment(t *testing.T) {
	t.Setenv("COMPANY_RECORDS_TEST_VARIABLE", "set")

	v, ok := OSSource()("COMPANY_RECORDS_TEST_VARIABLE")

	assert.True(t, ok)
	assert.Equal(t, "set", v)
}
