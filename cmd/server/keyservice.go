package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-encryption/pkg/encryption"
	enctransit "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-encryption/pkg/transit"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/transit"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

// keyService is the service's use of OpenBao: the encryption library behind the encryption port, the restore epoch
// entry and the library's reachability check (LLD §6.2, §8.1).
type keyService struct {
	crypto *transit.Client
	epoch  *transit.Epoch
	probe  func(ctx context.Context) error
}

func newKeyService(cfg *config.Config, log port.Logger, m port.Metrics, opts ...peer.Option) (keyService, error) {
	enc := cfg.Transit.Encryption
	tc := enc.Transit()
	tc.Environment = cfg.Process.AppEnv
	crypto, err := transit.New(tc, enc.FieldOptions(), enctransit.WithLogger(log))
	if err != nil {
		return keyService{}, err
	}
	crypto.WithMetrics(m)
	epoch := transit.NewEpoch(peer.New("openbao", enc.Addr, rootTransport(cfg.Transit.RootCAs), opts...), transit.EpochConfig{
		AuthRole: enc.AuthRole, TokenFile: enc.TokenFile, Timeout: enc.Timeout,
		KVMount: cfg.Transit.EpochKVMount, KVPath: cfg.Transit.EpochKVPath,
	})
	probe := func(ctx context.Context) error {
		_, err := encryption.Probe(ctx, encryption.ProbeTargets{
			Transit: crypto.Service(), ProbeTenant: cfg.Transit.ProbeTenant, Mode: encryption.RoundTrip,
		})
		return err
	}
	return keyService{crypto: crypto, epoch: epoch, probe: probe}, nil
}

// rootTransport trusts the given roots for OpenBao. Without any the default transport trusts the system roots.
func rootTransport(pool *x509.CertPool) http.RoundTripper {
	if pool == nil {
		return nil
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return t
}
