package transit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port/mocks"
)

func TestKeyNameFollowsTheTemplate(t *testing.T) {
	tenant := uuid.New()
	c := New(nil, Config{ErasureKeyTemplate: template})

	assert.Equal(t, "tender-erasure-"+tenant.String(), c.KeyName(tenant))
}

func TestHash_AsksTheEngineForTheGivenKeyVersionAndWritesItsPrefix(t *testing.T) {
	tenant := uuid.New()
	var path string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = w.Write([]byte(`{"data":{"hmac":"vault:v2:abc123="}}`))
	}))
	defer srv.Close()

	got, err := fileClient(t, srv.URL).Hash(context.Background(), tenant, 2, "a@b.example")

	require.NoError(t, err)
	assert.Equal(t, "v2:abc123=", got)
	assert.Equal(t, "/v1/transit/hmac/tender-erasure-"+tenant.String(), path)
	assert.Equal(t, base64.StdEncoding.EncodeToString([]byte("a@b.example")), body["input"])
	assert.EqualValues(t, 2, body["key_version"])
	assert.Equal(t, "sha2-256", body["algorithm"])
}

func TestHash_Failures_AnswerEncryptionUnavailable(t *testing.T) {
	tests := map[string]*Client{
		"engine down":                  answering(t, http.StatusServiceUnavailable, ""),
		"another key version answered": answering(t, http.StatusOK, `{"data":{"hmac":"vault:v1:abc"}}`),
		"no digest":                    answering(t, http.StatusOK, `{"data":{"hmac":"vault:v2:"}}`),
	}
	for name, c := range tests {
		_, err := c.Hash(context.Background(), uuid.New(), 2, "x")
		assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err), name)
	}
}

func TestLatestKeyVersion(t *testing.T) {
	tenant := uuid.New()
	var path, method string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, method = r.URL.Path, r.Method
		_, _ = w.Write([]byte(`{"data":{"latest_version":3}}`))
	}))
	defer srv.Close()

	got, err := fileClient(t, srv.URL).LatestKeyVersion(context.Background(), tenant)

	require.NoError(t, err)
	assert.Equal(t, 3, got)
	assert.Equal(t, http.MethodGet, method)
	assert.Equal(t, "/v1/transit/keys/tender-erasure-"+tenant.String(), path)
}

func TestLatestKeyVersion_Failures(t *testing.T) {
	_, err := answering(t, http.StatusOK, `{"data":{"latest_version":0}}`).LatestKeyVersion(context.Background(), uuid.New())
	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err), "no version")

	_, err = answering(t, http.StatusServiceUnavailable, "").LatestKeyVersion(context.Background(), uuid.New())
	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err))
}

func TestLatestKeyVersion_AbsentKey_IsCountedAsMissing(t *testing.T) {
	m := mocks.NewMockMetrics(gomock.NewController(t))
	m.EXPECT().DecryptFailure(reasonKeyMissing)

	_, err := answering(t, http.StatusNotFound, "").WithMetrics(m).LatestKeyVersion(context.Background(), uuid.New())

	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err))
}
