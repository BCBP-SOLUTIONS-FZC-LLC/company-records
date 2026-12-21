package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-encryption/pkg/enctest"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/cmd/internal/boot"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

func localConfig(t *testing.T, addr, caFile string) (*config.Config, port.Logger) {
	t.Helper()
	env := apiEnv()
	env["APP_ENV"] = "local"
	cfg, log, ok := boot.Start(config.API, config.MapSource(env), &bytes.Buffer{})
	require.True(t, ok)
	token := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(token, []byte("static"), 0o600))
	cfg.Transit.Encryption.Addr = addr
	cfg.Transit.Encryption.CAFile = caFile
	cfg.Transit.Encryption.TokenFile = token
	return cfg, log
}

func pemOf(t *testing.T, cert *x509.Certificate) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}), 0o600))
	return path
}

func TestNewKeyService_SealsHashesAndProbesThroughTheLibrary(t *testing.T) {
	fake := enctest.NewTransit(t)
	tenant := uuid.New()
	fake.CreateKey("tender-erasure-"+tenant.String(), true)
	fake.AllowStaticToken("static", "company-records")
	cfg, log := localConfig(t, fake.URL(), fake.CAFile())
	cfg.Transit.Encryption.Mount = fake.Mount()

	ks, err := newKeyService(cfg, log, port.NopMetrics{})

	require.NoError(t, err)
	version, err := ks.crypto.LatestKeyVersion(context.Background(), tenant)
	require.NoError(t, err)
	assert.Equal(t, 1, version)
	assert.NoError(t, ks.probe(context.Background()))
}

func TestNewKeyService_ProbesTheKeyOfTheProbeTenant(t *testing.T) {
	fake := enctest.NewTransit(t)
	tenant := uuid.New()
	fake.AllowStaticToken("static", "company-records")
	cfg, log := localConfig(t, fake.URL(), fake.CAFile())
	cfg.Transit.Encryption.Mount = fake.Mount()
	cfg.Transit.ProbeTenant = tenant
	ks, err := newKeyService(cfg, log, port.NopMetrics{})
	require.NoError(t, err)

	assert.Error(t, ks.probe(context.Background()), "the probe tenant has no key")

	fake.CreateKey("tender-erasure-"+tenant.String(), true)
	assert.NoError(t, ks.probe(context.Background()))
}

func TestNewKeyService_ReadsTheEpochOverTheOpenBaoCertificates(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"data":{"epoch":3}}}`))
	}))
	t.Cleanup(srv.Close)
	cfg, log := localConfig(t, srv.URL, pemOf(t, srv.Certificate()))
	cfg.Transit.Encryption.Mount = "transit"
	cfg.Transit.RootCAs = x509.NewCertPool()
	cfg.Transit.RootCAs.AddCert(srv.Certificate())
	ks, err := newKeyService(cfg, log, port.NopMetrics{})
	require.NoError(t, err)

	got, err := ks.epoch.ReadEpoch(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 3, got)

	cfg.Transit.RootCAs = nil
	untrusting, err := newKeyService(cfg, log, port.NopMetrics{})
	require.NoError(t, err)
	_, err = untrusting.epoch.ReadEpoch(context.Background())
	assert.Error(t, err, "a certificate the system does not trust is refused")
}

func TestNewKeyService_ALibraryConfigurationFault_IsReturned(t *testing.T) {
	cfg, log := localConfig(t, "", "")

	_, err := newKeyService(cfg, log, port.NopMetrics{})

	assert.Error(t, err)
}

func TestRootTransport(t *testing.T) {
	assert.Nil(t, rootTransport(nil), "the default transport trusts the system roots")

	pool := x509.NewCertPool()
	got, ok := rootTransport(pool).(*http.Transport)
	require.True(t, ok)
	assert.Same(t, pool, got.TLSClientConfig.RootCAs)
	assert.GreaterOrEqual(t, int(got.TLSClientConfig.MinVersion), 0x0303, "TLS 1.2 at least")
}
