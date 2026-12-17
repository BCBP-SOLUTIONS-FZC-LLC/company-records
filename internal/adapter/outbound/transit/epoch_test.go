package transit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
)

func epochClient(t *testing.T, status int, body string, path *string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if path != nil {
			*path = r.URL.Path
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c := New(peer.New("openbao", srv.URL, nil), Config{EpochKVMount: "secret", EpochKVPath: "company-records/restore-epoch", Timeout: time.Second})
	c.login = func(context.Context) (string, time.Duration, error) { return "t", time.Hour, nil }
	return c
}

func TestReadEpoch_ReadsTheEntryOfTheKeyValueStore(t *testing.T) {
	var path string

	got, err := epochClient(t, http.StatusOK, `{"data":{"data":{"epoch":4}}}`, &path).ReadEpoch(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 4, got)
	assert.Equal(t, "/v1/secret/data/company-records/restore-epoch", path)
}

func TestReadEpoch_MissingEntry_IsRefused(t *testing.T) {
	_, err := epochClient(t, http.StatusNotFound, "", nil).ReadEpoch(context.Background())

	assert.ErrorIs(t, err, ErrNoEpoch, "a lost entry would hide a database restored too far back")
}

func TestReadEpoch_EngineDown_AnswersEncryptionUnavailable(t *testing.T) {
	_, err := epochClient(t, http.StatusServiceUnavailable, "", nil).ReadEpoch(context.Background())

	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err))
}
