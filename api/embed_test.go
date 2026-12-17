package apispec

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmbeddedContractsArePresent(t *testing.T) {
	assert.Contains(t, string(OpenAPI), "openapi:")
	assert.Contains(t, string(AsyncAPI), "asyncapi:")
}

func TestOperations(t *testing.T) {
	ops, err := Operations()
	require.NoError(t, err)
	assert.Len(t, ops, 31, "the OpenAPI file holds 31 operations")
	assert.True(t, ops["GET /api/v1/clients"])
}

func TestOperationsAndMessagesReturnACopyEachCall(t *testing.T) {
	ops, err := Operations()
	require.NoError(t, err)
	delete(ops, "GET /api/v1/clients")
	ops["GET /not-in-the-spec"] = true
	again, err := Operations()
	require.NoError(t, err)
	assert.True(t, again["GET /api/v1/clients"])
	assert.False(t, again["GET /not-in-the-spec"])

	msgs, err := Messages()
	require.NoError(t, err)
	delete(msgs, "CompanyClientChanged")
	msgsAgain, err := Messages()
	require.NoError(t, err)
	assert.True(t, msgsAgain["CompanyClientChanged"])
}

func TestOperationsIgnoresPathLevelKeysAndRejectsMalformedYAML(t *testing.T) {
	ops, err := operations([]byte("paths:\n  /x:\n    parameters: []\n    get: {}\n"))
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"GET /x": true}, ops)
	_, err = operations([]byte("paths: ["))
	assert.ErrorContains(t, err, "api/openapi.yaml")
}

func TestProducedListsTheMessagesOfTheEventsChannel(t *testing.T) {
	got, err := Produced()
	require.NoError(t, err)

	assert.Equal(t, []string{"CompanyClientChanged", "CompanyVendorChanged", "CompanyLibraryItemVersioned"}, got, "file order")
	all, err := Messages()
	require.NoError(t, err)
	for _, name := range got {
		assert.True(t, all[name], "%s is a message of the components", name)
	}
}

func TestProducedRejectsMalformedYAMLAndAFileWithoutTheChannel(t *testing.T) {
	_, err := produced([]byte("channels: ["))
	assert.ErrorContains(t, err, "api/asyncapi.yaml")
	_, err = produced([]byte("channels:\n  other.events: {}\n"))
	assert.ErrorContains(t, err, EventsChannel)
}

func TestMessages(t *testing.T) {
	got, err := Messages()
	require.NoError(t, err)
	assert.True(t, got["CompanyVendorChanged"])
	_, err = messages([]byte("components: ["))
	assert.ErrorContains(t, err, "api/asyncapi.yaml")
}
