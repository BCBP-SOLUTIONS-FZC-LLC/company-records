package transit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
)

func codeOf(t *testing.T, err error) errcode.Code {
	t.Helper()
	e, ok := errcode.As(err)
	require.True(t, ok, "%v", err)
	return e.Code
}

func epochConfig() EpochConfig {
	return EpochConfig{KVMount: "secret", KVPath: "company-records/restore-epoch", Timeout: time.Second}
}

func epochReader(t *testing.T, status int, body string, path *string) *Epoch {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if path != nil {
			*path = r.URL.Path
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	e := NewEpoch(peer.New("openbao", srv.URL, nil), epochConfig())
	e.login = func(context.Context) (string, time.Duration, error) { return "t", time.Hour, nil }
	return e
}

func TestReadEpoch_ReadsTheEntryOfTheKeyValueStore(t *testing.T) {
	var path string

	got, err := epochReader(t, http.StatusOK, `{"data":{"data":{"epoch":4}}}`, &path).ReadEpoch(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 4, got)
	assert.Equal(t, "/v1/secret/data/company-records/restore-epoch", path)
}

func TestReadEpoch_MissingEntry_IsRefused(t *testing.T) {
	_, err := epochReader(t, http.StatusNotFound, "", nil).ReadEpoch(context.Background())

	assert.ErrorIs(t, err, ErrNoEpoch, "a lost entry would hide a database restored too far back")
}

func TestReadEpoch_AnEntryWithNoEpochField_IsAnErrorAndNeverZero(t *testing.T) {
	for name, body := range map[string]string{
		"an empty entry":      `{"data":{"data":{}}}`,
		"an entry of no data": `{"data":{}}`,
		"an epoch of zero":    `{"data":{"data":{"epoch":0}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := epochReader(t, http.StatusOK, body, nil).ReadEpoch(context.Background())

			assert.ErrorIs(t, err, ErrNoEpoch, "an epoch of 0 would switch the restore guard off")
		})
	}
}

func TestReadEpoch_EngineDown_AnswersEncryptionUnavailable(t *testing.T) {
	_, err := epochReader(t, http.StatusServiceUnavailable, "", nil).ReadEpoch(context.Background())

	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err))
}

func TestReadEpoch_SendsTheTokenOfItsOwnLogin(t *testing.T) {
	var token string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token = r.Header.Get("X-Vault-Token")
		_, _ = w.Write([]byte(`{"data":{"data":{"epoch":1}}}`))
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(path, []byte("dev-root-token\n"), 0o600))
	cfg := epochConfig()
	cfg.TokenFile = path

	_, err := NewEpoch(peer.New("openbao", srv.URL, nil), cfg).ReadEpoch(context.Background())

	require.NoError(t, err)
	assert.Equal(t, "dev-root-token", token)
}

func TestLoginIsReusedUntilTwoThirdsOfItsLease(t *testing.T) {
	e := epochReader(t, http.StatusOK, `{"data":{"data":{"epoch":1}}}`, nil)
	now := time.Now()
	logins := 0
	e.now = func() time.Time { return now }
	e.login = func(context.Context) (string, time.Duration, error) {
		logins++
		return "k8s-token", time.Hour, nil
	}
	read := func() {
		_, err := e.ReadEpoch(context.Background())
		require.NoError(t, err)
	}

	for range 3 {
		read()
	}
	assert.Equal(t, 1, logins)
	now = now.Add(39 * time.Minute)
	read()
	assert.Equal(t, 1, logins, "within the lease")
	now = now.Add(2 * time.Minute)
	read()
	assert.Equal(t, 2, logins, "after two thirds of the lease")
}

func TestReadEpoch_LoginFailures_AnswerEncryptionUnavailable(t *testing.T) {
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer down.Close()

	cfg := epochConfig()
	cfg.TokenFile = filepath.Join(t.TempDir(), "absent")
	_, err := NewEpoch(peer.New("openbao", down.URL, nil), cfg).ReadEpoch(context.Background())
	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err), "no token file")

	k8s := NewEpoch(peer.New("openbao", down.URL, nil), epochConfig())
	k8s.saToken = filepath.Join(t.TempDir(), "absent")
	_, err = k8s.ReadEpoch(context.Background())
	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err), "no service account token outside a pod")
}

func TestKubernetesLoginExchangesTheServiceAccountToken(t *testing.T) {
	var got map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/auth/kubernetes/login" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&got))
		_, _ = w.Write([]byte(`{"auth":{"client_token":"k8s-token","lease_duration":3600}}`))
	}))
	defer srv.Close()
	jwt := filepath.Join(t.TempDir(), "jwt")
	require.NoError(t, os.WriteFile(jwt, []byte("service-account-jwt\n"), 0o600))
	cfg := epochConfig()
	cfg.AuthRole = "company-records"
	e := NewEpoch(peer.New("openbao", srv.URL, nil), cfg)
	e.saToken = jwt

	token, ttl, err := e.kubernetesLogin(context.Background())

	require.NoError(t, err)
	assert.Equal(t, "k8s-token", token)
	assert.Equal(t, time.Hour, ttl)
	assert.Equal(t, map[string]string{"role": "company-records", "jwt": "service-account-jwt"}, got)
}

func TestKubernetesLoginFailures(t *testing.T) {
	refuse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer refuse.Close()
	jwt := filepath.Join(t.TempDir(), "jwt")
	require.NoError(t, os.WriteFile(jwt, []byte("jwt"), 0o600))
	e := NewEpoch(peer.New("openbao", refuse.URL, nil), epochConfig())

	e.saToken = filepath.Join(t.TempDir(), "absent")
	_, _, err := e.kubernetesLogin(context.Background())
	assert.ErrorContains(t, err, "read service account token")

	e.saToken = jwt
	_, _, err = e.kubernetesLogin(context.Background())
	assert.ErrorContains(t, err, "epoch login")
	_, err = e.ReadEpoch(context.Background())
	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err), "a refused login is an unavailable key service")
}
