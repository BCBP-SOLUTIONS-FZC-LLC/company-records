package field

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type body struct {
	Name Field[string]  `json:"name"`
	Item Field[element] `json:"item"`
}

type element struct {
	Key string `json:"key"`
}

func TestAFieldIsAbsentNullOrSet(t *testing.T) {
	var absent, null, set body
	require.NoError(t, json.Unmarshal([]byte(`{}`), &absent))
	require.NoError(t, json.Unmarshal([]byte(`{"name":null}`), &null))
	require.NoError(t, json.Unmarshal([]byte(`{"name":"Acme"}`), &set))

	assert.False(t, absent.Name.Present)
	assert.True(t, null.Name.Present)
	assert.Nil(t, null.Name.Value)
	assert.True(t, set.Name.Present)
	assert.Equal(t, "Acme", *set.Name.Value)
}

func TestASetValueRefusesAKeyOutsideItsShape(t *testing.T) {
	var b body

	assert.NoError(t, json.Unmarshal([]byte(`{"item":{"key":"a"}}`), &b))
	assert.Error(t, json.Unmarshal([]byte(`{"item":{"key":"a","other":1}}`), &b))
}
