package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-encryption/pkg/keys"
)

func apiEnv() map[string]string {
	return map[string]string{
		"APP_ENV":                          "dev",
		"OTEL_EXPORTER_OTLP_ENDPOINT":      "http://otel:4317",
		"DATABASE_URL_FILE":                "/secrets/app",
		"OUTBOX_RELAY_DATABASE_URL_FILE":   "/secrets/relay",
		"AUDIT_DATABASE_URL_FILE":          "/secrets/audit",
		"COMPANY_RECORDS_EVENTS_TOPIC_ARN": "arn:aws:sns:eu-west-1:1:companyrecords-events",
		"AWS_REGION":                       "eu-west-1",
		"OPENBAO_ADDR":                     "http://openbao:8200",
		"TRANSIT_MOUNT":                    "transit",
		"TRANSIT_ERASURE_KEY_TEMPLATE":     "tender-erasure-{tenant_id}",
		"TENDER_BASE_URL":                  "http://tender-service",
		"CATALOG_BASE_URL":                 "http://catalog",
		"CALLER_GATEWAY":                   "gateway",
		"CALLER_TENDER_SERVICE":            "tender-app/tender-service",
		"CALLER_TENDER_DEPARTURE":          "tender-app/tender-departure",
		"CALLER_METRICS_SCRAPER":           "monitoring/scraper",
	}
}

func jobsEnv() map[string]string {
	return map[string]string{
		"APP_ENV":                        "dev",
		"OTEL_EXPORTER_OTLP_ENDPOINT":    "http://otel:4317",
		"JOB_DATABASE_URL_FILE":          "/secrets/job",
		"OUTBOX_RELAY_DATABASE_URL_FILE": "/secrets/relay",
	}
}

func TestLoadAPIDefaults(t *testing.T) {
	cfg, err := Load(API, MapSource(apiEnv()))
	require.NoError(t, err)

	assert.Equal(t, "company-records", cfg.Process.ServiceName)
	assert.Equal(t, "tender_management", cfg.Process.ObservabilityDomain)
	assert.Equal(t, 8080, cfg.Process.HTTPPort)
	assert.Equal(t, 9090, cfg.Process.MetricsPort)
	assert.Equal(t, 25*time.Second, cfg.Process.ShutdownGrace)
	assert.Equal(t, 15*time.Minute, cfg.Process.FreshAuthMaxAge)
	assert.InDelta(t, 1.0, cfg.Process.TraceSampleRatio, 0, "development samples every root")
	assert.True(t, cfg.Process.IsDev())
	assert.Equal(t, 5*time.Second, cfg.Database.StatementTimeout)
	assert.True(t, cfg.Database.PGBouncerMode)
	assert.Equal(t, 2*time.Second, cfg.Transit.Encryption.Timeout, "the service sets 2 s above the library's 1 s (LLD §6.2 item 8)")
	assert.Zero(t, cfg.Transit.Encryption.Retries, "the library's default of one retry")
	assert.Equal(t, "company-records", cfg.Transit.Encryption.AuthRole)
	assert.Equal(t, map[keys.Purpose]string{keys.PurposeRecords: "tender-erasure-{tenant_id}"}, cfg.Transit.Encryption.KeyTemplates)
	assert.Equal(t, "company-records/restore-epoch", cfg.Transit.EpochKVPath)
	assert.Equal(t, uuid.Nil, cfg.Transit.ProbeTenant)
	assert.Equal(t, time.Second, cfg.Peers["TENDER"].Timeout)
	assert.Equal(t, time.Second, cfg.Peers["CATALOG"].Timeout)
	assert.Equal(t, 8*24*time.Hour, cfg.Events.OutboxPruneAfter)
	assert.Equal(t, "eu-west-1", cfg.Events.Region)
	assert.Empty(t, cfg.Events.EndpointURL, "only a local emulator sets an endpoint")
	assert.Equal(t, "company-records", cfg.Audit.SourceService, "the audit source defaults to the service")
	assert.Empty(t, cfg.Audit.BaseURL)
	assert.Equal(t, "tender-app/tender-service", cfg.Callers.TenderService)
}

func TestLoadReadsBlankValuesAsUnsetAndTrimsTheRest(t *testing.T) {
	env := apiEnv()
	env["CATALOG_BASE_URL"] = " \t "
	_, err := Load(API, MapSource(env))
	require.ErrorIs(t, err, ErrInvalid)
	assert.Contains(t, err.Error(), "CATALOG_BASE_URL", "a required variable of blank text is missing")

	env = apiEnv()
	env["LOG_LEVEL"] = "   "
	env["APP_ENV"] = " dev "
	env["PG_BOUNCER_MODE"] = " false "
	env["CATALOG_BASE_URL"] = "  http://catalog\n"
	cfg, err := Load(API, MapSource(env))
	require.NoError(t, err)
	assert.Equal(t, "info", cfg.Process.LogLevel, "a blank optional variable takes its default")
	assert.Equal(t, "dev", cfg.Process.AppEnv)
	assert.False(t, cfg.Database.PGBouncerMode)
	assert.Equal(t, "http://catalog", cfg.Peers["CATALOG"].BaseURL)
}

func TestLoadNamesEveryMissingVariable(t *testing.T) {
	_, err := Load(API, MapSource(map[string]string{}))

	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalid))
	for _, name := range []string{"APP_ENV", "DATABASE_URL_FILE", "OUTBOX_RELAY_DATABASE_URL_FILE", "AUDIT_DATABASE_URL_FILE",
		"COMPANY_RECORDS_EVENTS_TOPIC_ARN", "AWS_REGION", "OPENBAO_ADDR", "TRANSIT_MOUNT", "TRANSIT_ERASURE_KEY_TEMPLATE", "TENDER_BASE_URL", "CATALOG_BASE_URL", "CALLER_GATEWAY",
		"CALLER_TENDER_SERVICE", "CALLER_TENDER_DEPARTURE", "CALLER_METRICS_SCRAPER"} {
		assert.Contains(t, err.Error(), name)
	}
}

func TestLoadReportsInvalidValuesWithTheMissingOnes(t *testing.T) {
	env := apiEnv()
	delete(env, "CATALOG_BASE_URL")
	env["ENCRYPTION_TRANSIT_TIMEOUT"] = "soon"
	env["AUDIT_LOG_TIMEOUT"] = "forever"
	env["HTTP_PORT"] = "70000"
	env["LOG_LEVEL"] = "chatty"

	_, err := Load(API, MapSource(env))

	require.ErrorIs(t, err, ErrInvalid)
	for _, name := range []string{"CATALOG_BASE_URL", "ENCRYPTION_TRANSIT_TIMEOUT", "AUDIT_LOG_TIMEOUT", "HTTP_PORT", "LOG_LEVEL"} {
		assert.Contains(t, err.Error(), name)
	}
}

func TestLoadAuditSettingsComeFromThePlatformLibrary(t *testing.T) {
	env := apiEnv()
	env["AUDIT_LOG_BASE_URL"] = "http://audit-log"
	env["AUDIT_SOURCE_SERVICE"] = "company-records-eu"

	cfg, err := Load(API, MapSource(env))

	require.NoError(t, err)
	assert.Equal(t, "http://audit-log", cfg.Audit.BaseURL)
	assert.Equal(t, "company-records-eu", cfg.Audit.SourceService)
}

func TestLoadEncryptionSettingsComeFromThePlatformLibrary(t *testing.T) {
	env := apiEnv()
	env["OPENBAO_ADDR"] = "https://openbao:8200"
	env["OPENBAO_AUTH_ROLE"] = "company-records-eu"
	env["ENCRYPTION_TRANSIT_TIMEOUT"] = "3s"
	env["ENCRYPTION_TRANSIT_RETRIES"] = "2"
	env["ENCRYPTION_PROBE_TENANT_ID"] = "00000000-0000-4000-8000-0000000000b1"

	cfg, err := Load(API, MapSource(env))

	require.NoError(t, err)
	assert.Equal(t, "https://openbao:8200", cfg.Transit.Encryption.Addr)
	assert.Equal(t, "company-records-eu", cfg.Transit.Encryption.AuthRole)
	assert.Equal(t, 3*time.Second, cfg.Transit.Encryption.Timeout)
	assert.Equal(t, 2, cfg.Transit.Encryption.Retries)
	assert.Equal(t, uuid.MustParse("00000000-0000-4000-8000-0000000000b1"), cfg.Transit.ProbeTenant)
}

func TestLoadEncryptionSettingsAreRefusedByName(t *testing.T) {
	tests := map[string]map[string]string{
		"ENCRYPTION_TRANSIT_RETRIES":   {"ENCRYPTION_TRANSIT_RETRIES": "9"},
		"TRANSIT_ERASURE_KEY_TEMPLATE": {"TRANSIT_ERASURE_KEY_TEMPLATE": "tender-erasure"},
		"ENCRYPTION_PROBE_TENANT_ID":   {"ENCRYPTION_PROBE_TENANT_ID": "tenant"},
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			env := apiEnv()
			for k, v := range change {
				env[k] = v
			}

			_, err := Load(API, MapSource(env))

			require.ErrorIs(t, err, ErrInvalid)
			assert.Contains(t, err.Error(), name)
		})
	}
}

func TestLoadEncryptionSettingsAreNotReadByAJob(t *testing.T) {
	cfg, err := Load(Jobs, MapSource(jobsEnv()))

	require.NoError(t, err)
	assert.Empty(t, cfg.Transit.Encryption.Addr)
}

func TestLoadEncryptionSettingsAreReadByAJobThatSetsTheAddress(t *testing.T) {
	env := jobsEnv()
	env["OPENBAO_ADDR"] = "https://openbao:8200"
	env["TRANSIT_MOUNT"] = "transit"
	env["TRANSIT_ERASURE_KEY_TEMPLATE"] = "tender-erasure-{tenant_id}"
	env["ENCRYPTION_PROBE_TENANT_ID"] = "00000000-0000-4000-8000-0000000000b1"

	cfg, err := Load(Jobs, MapSource(env))

	require.NoError(t, err)
	assert.Equal(t, "https://openbao:8200", cfg.Transit.Encryption.Addr)
	assert.Equal(t, "company-records", cfg.Transit.Encryption.AuthRole)
	assert.Equal(t, 2*time.Second, cfg.Transit.Encryption.Timeout)
	assert.Equal(t, map[keys.Purpose]string{keys.PurposeRecords: "tender-erasure-{tenant_id}"}, cfg.Transit.Encryption.KeyTemplates)
	assert.Equal(t, uuid.MustParse("00000000-0000-4000-8000-0000000000b1"), cfg.Transit.ProbeTenant)
}

func TestLoadEncryptionSettingsOfAJobAreCompleteOrNamedMissing(t *testing.T) {
	env := jobsEnv()
	env["OPENBAO_ADDR"] = "https://openbao:8200"

	_, err := Load(Jobs, MapSource(env))

	require.ErrorIs(t, err, ErrInvalid)
	assert.Contains(t, err.Error(), "TRANSIT_MOUNT")
	assert.Contains(t, err.Error(), "TRANSIT_ERASURE_KEY_TEMPLATE")
}

func TestLoadEncryptionSettingsOfAJobThatThePlatformLibraryRefusesNameTheVariable(t *testing.T) {
	env := jobsEnv()
	env["OPENBAO_ADDR"] = "https://openbao:8200"
	env["TRANSIT_MOUNT"] = "transit"
	env["TRANSIT_ERASURE_KEY_TEMPLATE"] = "tender-erasure-{tenant_id}"
	env["ENCRYPTION_TRANSIT_RETRIES"] = "many"

	_, err := Load(Jobs, MapSource(env))

	require.ErrorIs(t, err, ErrInvalid)
	assert.Contains(t, err.Error(), "ENCRYPTION_TRANSIT_RETRIES")
	assert.Contains(t, err.Error(), "refused by the platform encryption library")
}

func TestLoadLocalEnvironment(t *testing.T) {
	env := apiEnv()
	env["APP_ENV"] = "local"

	cfg, err := Load(API, MapSource(env))

	require.NoError(t, err)
	assert.True(t, cfg.Process.IsDev(), "a local stack runs as development")
	assert.InDelta(t, 1.0, cfg.Process.TraceSampleRatio, 0)
}

func TestLoadRequiresPerWorkload(t *testing.T) {
	_, err := Load(Jobs, MapSource(map[string]string{}))
	require.Error(t, err)
	for _, name := range []string{"JOB_DATABASE_URL_FILE", "OUTBOX_RELAY_DATABASE_URL_FILE"} {
		assert.Contains(t, err.Error(), name)
	}
	assert.NotContains(t, err.Error(), "CALLER_GATEWAY", "a job takes no mesh caller")

	cfg, err := Load(Jobs, MapSource(jobsEnv()))
	require.NoError(t, err)
	assert.Equal(t, SecretFile("/secrets/job"), cfg.Database.JobURLFile)

	_, err = Load(Migrate, MapSource(map[string]string{"APP_ENV": "dev"}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "MIGRATION_DATABASE_URL_FILE")

	cfg, err = Load(Migrate, MapSource(map[string]string{"APP_ENV": "dev", "MIGRATION_DATABASE_URL_FILE": "/secrets/migrate"}))
	require.NoError(t, err)
	assert.Equal(t, SecretFile("/secrets/migrate"), cfg.Database.MigrationURLFile)
}

func TestLoadRestorePointIsReadAsAnRFC3339Time(t *testing.T) {
	env := jobsEnv()
	env["RESTORE_POINT"] = "2030-05-06T07:08:09.5+02:00"

	cfg, err := Load(Jobs, MapSource(env))

	require.NoError(t, err)
	assert.True(t, time.Date(2030, 5, 6, 5, 8, 9, 500_000_000, time.UTC).Equal(cfg.RestorePoint), cfg.RestorePoint)
}

func TestLoadRestorePointIsOptionalAndRefusedByNameWhenMalformed(t *testing.T) {
	cfg, err := Load(Jobs, MapSource(jobsEnv()))
	require.NoError(t, err)
	assert.True(t, cfg.RestorePoint.IsZero())

	env := jobsEnv()
	env["RESTORE_POINT"] = "yesterday"
	_, err = Load(Jobs, MapSource(env))

	require.ErrorIs(t, err, ErrInvalid)
	assert.Contains(t, err.Error(), "RESTORE_POINT")
}

func TestLoadAuditSettingsAreReadByAJobForItsEntriesAndItsRead(t *testing.T) {
	env := jobsEnv()
	env["AUDIT_LOG_BASE_URL"] = "http://audit-log"
	env["AUDIT_LOG_TIMEOUT"] = "7s"

	cfg, err := Load(Jobs, MapSource(env))

	require.NoError(t, err)
	assert.Equal(t, "http://audit-log", cfg.Audit.BaseURL)
	assert.Equal(t, 7*time.Second, cfg.Audit.Timeout)
	assert.Equal(t, "company-records", cfg.Audit.SourceService)
}

func TestLoadUnknownWorkload(t *testing.T) {
	_, err := Load(Workload("cron"), MapSource(apiEnv()))
	require.ErrorIs(t, err, ErrInvalid)
}

func TestLoadJobSchedule(t *testing.T) {
	env := jobsEnv()
	env["JOB_INTERVAL_SECONDS"] = "3600"
	env["JOB_STALE_AFTER_SECONDS"] = "7200"
	env["PROMETHEUS_PUSHGATEWAY_URL"] = "http://pushgateway:9091"

	cfg, err := Load(Jobs, MapSource(env))

	require.NoError(t, err)
	assert.Equal(t, time.Hour, cfg.Process.JobInterval)
	assert.Equal(t, 2*time.Hour, cfg.Process.JobStaleAfter)
	assert.Equal(t, "http://pushgateway:9091", cfg.Process.PushgatewayURL)
}

func TestLoadProcessRules(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(map[string]string)
		wantErr string
	}{
		{name: "unknown environment", mutate: func(e map[string]string) { e["APP_ENV"] = "moon" }, wantErr: "APP_ENV"},
		{name: "debug in production", mutate: func(e map[string]string) { e["APP_ENV"] = "prod"; e["LOG_LEVEL"] = "debug" }, wantErr: "LOG_LEVEL"},
		{name: "sample ratio above one", mutate: func(e map[string]string) { e["OTEL_TRACES_SAMPLER_ARG"] = "2" }, wantErr: "OTEL_TRACES_SAMPLER_ARG"},
		{name: "zero statement timeout", mutate: func(e map[string]string) { e["PG_STATEMENT_TIMEOUT"] = "0s" }, wantErr: "PG_STATEMENT_TIMEOUT"},
		{name: "pool of zero", mutate: func(e map[string]string) { e["DB_MAX_CONNS"] = "0" }, wantErr: "DB_MAX_CONNS"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := apiEnv()
			tt.mutate(env)
			_, err := Load(API, MapSource(env))
			require.ErrorIs(t, err, ErrInvalid)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}

	env := apiEnv()
	env["APP_ENV"] = " prod "
	cfg, err := Load(API, MapSource(env))
	require.NoError(t, err)
	assert.InDelta(t, 0.1, cfg.Process.TraceSampleRatio, 0)
	assert.False(t, cfg.Process.IsDev())
}

func selfSignedPEM(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"}, IsCA: true,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestLoadOpenBaoRootCAs(t *testing.T) {
	t.Run("a PEM file is read", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "ca.pem")
		require.NoError(t, os.WriteFile(path, selfSignedPEM(t), 0o600))
		env := apiEnv()
		env["OPENBAO_CA_FILE"] = path
		cfg, err := Load(API, MapSource(env))
		require.NoError(t, err)
		require.NotNil(t, cfg.Transit.RootCAs)
	})
	for name, content := range map[string][]byte{"empty": {}, "not PEM": []byte("plain text")} {
		t.Run(name+" file is refused", func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "ca.pem")
			require.NoError(t, os.WriteFile(path, content, 0o600))
			env := apiEnv()
			env["OPENBAO_CA_FILE"] = path
			_, err := Load(API, MapSource(env))
			require.ErrorIs(t, err, ErrInvalid)
			assert.Contains(t, err.Error(), "OPENBAO_CA_FILE")
		})
	}
	t.Run("an unreadable file is refused", func(t *testing.T) {
		env := apiEnv()
		env["OPENBAO_CA_FILE"] = filepath.Join(t.TempDir(), "missing.pem")
		_, err := Load(API, MapSource(env))
		require.ErrorIs(t, err, ErrInvalid)
		assert.Contains(t, err.Error(), "OPENBAO_CA_FILE")
	})
}
