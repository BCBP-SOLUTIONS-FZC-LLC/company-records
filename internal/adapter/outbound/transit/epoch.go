package transit

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
)

const serviceAccountToken = "/var/run/secrets/kubernetes.io/serviceaccount/token"

// ErrNoEpoch marks an entry that is missing or holds no epoch; it is seeded at 1 before the first deployment
// (LLD §8.1 item 2), and reading it as 0 would switch the restore guard off (LLD §9.1).
var ErrNoEpoch = errors.New("the restore epoch entry is missing or holds no epoch")

type EpochConfig struct {
	AuthRole string
	// TokenFile holds a static token for the local dev server; empty means Kubernetes auth.
	TokenFile string
	Timeout   time.Duration
	KVMount   string
	KVPath    string
}

// Epoch reads the restore epoch entry of the key-value store with its own login. The library offers no key-value read.
type Epoch struct {
	peer *peer.Client
	cfg  EpochConfig
	now  func() time.Time
	// login gives a token and its lease.
	login func(ctx context.Context) (string, time.Duration, error)
	// saToken is the path of the pod's ServiceAccount token.
	saToken string

	mu      sync.Mutex
	token   string
	renewAt time.Time
}

func NewEpoch(p *peer.Client, cfg EpochConfig) *Epoch {
	e := &Epoch{peer: p, cfg: cfg, now: time.Now, saToken: serviceAccountToken}
	e.login = e.kubernetesLogin
	if cfg.TokenFile != "" {
		e.login = e.fileToken
	}
	return e
}

// ReadEpoch reads the highest restore epoch ever published (LLD §9.1 step 3).
func (e *Epoch) ReadEpoch(ctx context.Context) (int, error) {
	token, err := e.currentToken(ctx)
	if err != nil {
		return 0, unavailable(err)
	}
	var resp struct {
		Data struct {
			Data struct {
				Epoch *int `json:"epoch"`
			} `json:"data"`
		} `json:"data"`
	}
	err = e.peer.Do(ctx, peer.Call{
		Method: http.MethodGet, Path: fmt.Sprintf("/v1/%s/data/%s", url.PathEscape(e.cfg.KVMount), strings.Trim(e.cfg.KVPath, "/")),
		Caller: peer.Workload, Header: http.Header{"X-Vault-Token": {token}}, Timeout: e.cfg.Timeout, Retries: 1, Operation: "restore_epoch_read", Response: &resp,
		KeepErrorBody: true,
	})
	var se *peer.StatusError
	switch {
	case errors.As(err, &se) && se.Status == http.StatusNotFound:
		return 0, ErrNoEpoch
	case err != nil:
		return 0, unavailable(err)
	}
	if got := resp.Data.Data.Epoch; got != nil && *got >= 1 {
		return *got, nil
	}
	return 0, ErrNoEpoch
}

func (e *Epoch) currentToken(ctx context.Context) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.token != "" && e.now().Before(e.renewAt) {
		return e.token, nil
	}
	token, ttl, err := e.login(ctx)
	if err != nil {
		return "", err
	}
	e.token, e.renewAt = token, e.now().Add(ttl*2/3)
	return token, nil
}

func (e *Epoch) fileToken(context.Context) (string, time.Duration, error) {
	raw, err := os.ReadFile(e.cfg.TokenFile)
	if err != nil {
		return "", 0, fmt.Errorf("read epoch token: %w", err)
	}
	return strings.TrimSpace(string(raw)), time.Minute, nil
}

func (e *Epoch) kubernetesLogin(ctx context.Context) (string, time.Duration, error) {
	jwt, err := os.ReadFile(e.saToken)
	if err != nil {
		return "", 0, fmt.Errorf("read service account token: %w", err)
	}
	var resp struct {
		Auth struct {
			ClientToken   string `json:"client_token"`
			LeaseDuration int    `json:"lease_duration"`
		} `json:"auth"`
	}
	err = e.peer.Do(ctx, peer.Call{
		Method: http.MethodPost, Path: "/v1/auth/kubernetes/login", Caller: peer.Workload,
		Body:    map[string]string{"role": e.cfg.AuthRole, "jwt": strings.TrimSpace(string(jwt))},
		Timeout: e.cfg.Timeout, Retries: 1, Operation: "kubernetes_login", Response: &resp,
	})
	if err != nil {
		return "", 0, fmt.Errorf("epoch login: %w", err)
	}
	return resp.Auth.ClientToken, time.Duration(resp.Auth.LeaseDuration) * time.Second, nil
}

func unavailable(err error) error {
	return errcode.Wrap(errcode.EncryptionUnavailable, "", err)
}
