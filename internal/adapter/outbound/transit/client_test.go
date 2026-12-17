package transit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port/mocks"
)

const template = "tender-erasure-{tenant_id}"

// fakeTransit "encrypts" by joining plaintext and context, so a round trip checks both.
func fakeTransit(t *testing.T, tenant uuid.UUID) *httptest.Server {
	t.Helper()
	key := "tender-erasure-" + tenant.String()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.NotEmpty(t, r.Header.Get("X-Vault-Token"))
		assert.Empty(t, r.Header.Get("x-user-id"), "transit gets the workload identity only")
		var body map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/v1/transit/encrypt/" + key:
			var pt, ctx string
			_ = json.Unmarshal(body["plaintext"], &pt)
			_ = json.Unmarshal(body["context"], &ctx)
			_, _ = w.Write([]byte(`{"data":{"ciphertext":"vault:v1:` + pt + `.` + ctx + `"}}`))
		case "/v1/transit/decrypt/" + key:
			var in []struct{ Ciphertext, Context string }
			_ = json.Unmarshal(body["batch_input"], &in)
			var out []map[string]string
			for _, it := range in {
				pt, ctx, _ := strings.Cut(strings.TrimPrefix(it.Ciphertext, "vault:v1:"), ".")
				if ctx != it.Context {
					out = append(out, map[string]string{"error": "cipher: message authentication failed"})
					continue
				}
				out = append(out, map[string]string{"plaintext": pt})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"batch_results": out}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func tokenFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(path, []byte("dev-root-token\n"), 0o600))
	return path
}

func fileClient(t *testing.T, url string) *Client {
	t.Helper()
	return New(peer.New("openbao", url, nil), Config{Mount: "transit", ErasureKeyTemplate: template, TokenFile: tokenFile(t), Timeout: time.Second})
}

func codeOf(t *testing.T, err error) errcode.Code {
	t.Helper()
	e, ok := errcode.As(err)
	require.True(t, ok, "%v", err)
	return e.Code
}

func TestRoundTripWithTokenFile(t *testing.T) {
	tenant, row := uuid.New(), uuid.New()
	srv := fakeTransit(t, tenant)
	defer srv.Close()
	c := fileClient(t, srv.URL)

	ct, err := c.Encrypt(context.Background(), tenant, "client", row, []byte(`{"contacts":[]}`))
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(ct, "vault:v1:"))

	out, err := c.Decrypt(context.Background(), tenant, []port.Protected{{Table: "client", RowID: row, Ciphertext: ct}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"contacts":[]}`, string(out[0]))

	_, err = c.Decrypt(context.Background(), tenant, []port.Protected{{Table: "client", RowID: uuid.New(), Ciphertext: ct}})
	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err), "a ciphertext bound to another row does not decrypt (LLD §6.2 item 2)")

	none, err := c.Decrypt(context.Background(), tenant, nil)
	require.NoError(t, err)
	assert.Nil(t, none)
}

func TestLoginIsReusedUntilTwoThirdsOfItsLease(t *testing.T) {
	tenant := uuid.New()
	srv := fakeTransit(t, tenant)
	defer srv.Close()
	c := New(peer.New("openbao", srv.URL, nil), Config{Mount: "transit", ErasureKeyTemplate: template, Timeout: time.Second})
	now := time.Now()
	logins := 0
	c.now = func() time.Time { return now }
	c.login = func(context.Context) (string, time.Duration, error) {
		logins++
		return "k8s-token", time.Hour, nil
	}
	encrypt := func() {
		_, err := c.Encrypt(context.Background(), tenant, "client", uuid.New(), []byte("x"))
		require.NoError(t, err)
	}

	for range 3 {
		encrypt()
	}
	assert.Equal(t, 1, logins)
	now = now.Add(39 * time.Minute)
	encrypt()
	assert.Equal(t, 1, logins, "within the lease")
	now = now.Add(2 * time.Minute)
	encrypt()
	assert.Equal(t, 2, logins, "after two thirds of the lease")
}

func TestEncryptFailuresAnswerEncryptionUnavailable(t *testing.T) {
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer down.Close()

	_, err := fileClient(t, down.URL).Encrypt(context.Background(), uuid.New(), "client", uuid.New(), []byte("x"))
	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err))

	missing := New(peer.New("openbao", down.URL, nil), Config{TokenFile: filepath.Join(t.TempDir(), "absent"), Timeout: time.Second})
	_, err = missing.Encrypt(context.Background(), uuid.New(), "client", uuid.New(), []byte("x"))
	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err), "no token file")

	k8s := New(peer.New("openbao", down.URL, nil), Config{Timeout: time.Second})
	k8s.saToken = filepath.Join(t.TempDir(), "absent")
	_, err = k8s.Encrypt(context.Background(), uuid.New(), "client", uuid.New(), []byte("x"))
	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err), "no service account token outside a pod")
}

func answering(t *testing.T, status int, body string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c := New(peer.New("openbao", srv.URL, nil), Config{Mount: "transit", ErasureKeyTemplate: template, Timeout: time.Second})
	c.login = func(context.Context) (string, time.Duration, error) { return "t", time.Hour, nil }
	return c
}

func TestDecryptRefusals(t *testing.T) {
	items := []port.Protected{{Table: "t", RowID: uuid.New(), Ciphertext: "vault:v1:a"}, {Table: "t", RowID: uuid.New(), Ciphertext: "vault:v1:b"}}
	for name, c := range map[string]*Client{
		"transit down":             answering(t, http.StatusServiceUnavailable, ""),
		"fewer results than items": answering(t, http.StatusOK, `{"data":{"batch_results":[{"plaintext":"AAAA"}]}}`),
		"plaintext not base64":     answering(t, http.StatusOK, `{"data":{"batch_results":[{"plaintext":"AAAA"},{"plaintext":"!!"}]}}`),
		"an item transit refused":  answering(t, http.StatusOK, `{"data":{"batch_results":[{"plaintext":"AAAA"},{"error":"bad context"}]}}`),
	} {
		out, err := c.Decrypt(context.Background(), uuid.New(), items)
		assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err), name)
		assert.Nil(t, out, name)
	}
}

// The bodies are the engine's refusals. A refusal carries no error code, so the text decides.
func TestDecryptReason(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"a key that is gone", 400, `{"errors":["encryption key not found"]}`, reasonKeyMissing},
		{"a token that fails authentication", 400, `{"errors":["cipher: message authentication failed"]}`, reasonContextMismatch},
		{"no context for a derived key", 400, `{"errors":["missing 'context' for key derivation; the key was created using a derived key"]}`, reasonContextMismatch},
		{"a context that is not base64", 400, `{"errors":["illegal base64 data at input byte 0"]}`, reasonContextMismatch},
		{"a key version that policy refuses", 400, `{"errors":["ciphertext or signature version is disallowed by policy (too old)"]}`, reasonUnavailable},
		{"a policy that denies the role", 403, `{"errors":["permission denied"]}`, reasonUnavailable},
		{"a refusal that is not 400 and names a missing key", 404, `{"errors":["encryption key not found"]}`, reasonUnavailable},
		{"a body that is not the engine's", 400, `<html>bad gateway</html>`, reasonUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := &peer.StatusError{Peer: "openbao", Status: tt.status, Body: []byte(tt.body)}
			assert.Equal(t, tt.want, decryptReason(err))
		})
	}
	assert.Equal(t, reasonUnavailable, decryptReason(peer.ErrUnavailable), "an outage or a timeout")
	assert.Equal(t, reasonKeyMissing, reasonOfText("encryption key not found"), "the text of a batch item")
	assert.Equal(t, reasonUnavailable, reasonOfText(""))
}

// A failed decrypt is counted once by its reason and still answers 503 ENCRYPTION_UNAVAILABLE (LLD §6.2 item 6).
func TestFailedDecryptsAreCountedByReason(t *testing.T) {
	item := []port.Protected{{Table: "t", RowID: uuid.New(), Ciphertext: "vault:v1:a"}}
	tests := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"a batch refused whole, key gone", 400, `{"errors":["encryption key not found"]}`, reasonKeyMissing},
		{"an item that fails authentication", 200, `{"data":{"batch_results":[{"error":"cipher: message authentication failed"}]}}`, reasonContextMismatch},
		{"an item of another cause", 200, `{"data":{"batch_results":[{"error":"internal error"}]}}`, reasonUnavailable},
		{"fewer results than items", 200, `{"data":{"batch_results":[]}}`, reasonUnavailable},
		{"plaintext that is not base64", 200, `{"data":{"batch_results":[{"plaintext":"!!"}]}}`, reasonUnavailable},
		{"transit down", 503, ``, reasonUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := mocks.NewMockMetrics(gomock.NewController(t))
			m.EXPECT().DecryptFailure(tt.want)
			c := answering(t, tt.status, tt.body).WithMetrics(m)

			_, err := c.Decrypt(context.Background(), uuid.New(), item)
			assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err))
		})
	}
}

func TestEncryptFailuresAreNotDecryptFailures(t *testing.T) {
	m := mocks.NewMockMetrics(gomock.NewController(t))
	c := answering(t, http.StatusBadRequest, `{"errors":["encryption key not found"]}`).WithMetrics(m)

	_, err := c.Encrypt(context.Background(), uuid.New(), "t", uuid.New(), []byte("x"))

	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err))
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
	c := New(peer.New("openbao", srv.URL, nil), Config{Mount: "transit", AuthRole: "company-records", Timeout: time.Second})
	c.saToken = jwt

	token, ttl, err := c.kubernetesLogin(context.Background())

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
	c := New(peer.New("openbao", refuse.URL, nil), Config{Mount: "transit", Timeout: time.Second})

	c.saToken = filepath.Join(t.TempDir(), "absent")
	_, _, err := c.kubernetesLogin(context.Background())
	assert.ErrorContains(t, err, "read service account token")

	c.saToken = jwt
	_, _, err = c.kubernetesLogin(context.Background())
	assert.ErrorContains(t, err, "transit login")
	_, err = c.Encrypt(context.Background(), uuid.New(), "t", uuid.New(), []byte("x"))
	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err), "a refused login is an unavailable key service")
}
