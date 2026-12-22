package transit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-encryption/pkg/enctest"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-encryption/pkg/field"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-encryption/pkg/keys"
	enctransit "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-encryption/pkg/transit"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port/mocks"
)

const template = "tender-erasure-{tenant_id}"

type fixture struct {
	fake   *enctest.Transit
	client *Client
	tenant uuid.UUID
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	fake := enctest.NewTransit(t)
	tenant := uuid.New()
	fake.CreateKey("tender-erasure-"+tenant.String(), true)
	token := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(token, []byte("static"), 0o600))
	fake.AllowStaticToken("static", "company-records")
	c, err := New(enctransit.Config{
		Addr: fake.URL(), Mount: fake.Mount(), TokenFile: token, Environment: "local", HTTPClient: fake.HTTPClient(),
		KeyTemplates: map[keys.Purpose]string{keys.PurposeRecords: template}, Timeout: 5 * time.Second,
	}, nil)
	require.NoError(t, err)
	return fixture{fake: fake, client: c, tenant: tenant}
}

func (f fixture) key() string { return "tender-erasure-" + f.tenant.String() }

func TestNew_ConfigurationFailure_IsReturned(t *testing.T) {
	_, err := New(enctransit.Config{}, nil)

	assert.Error(t, err)
}

func TestNew_InvalidFieldOption_IsReturned(t *testing.T) {
	fake := enctest.NewTransit(t)
	token := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(token, []byte("static"), 0o600))
	fake.AllowStaticToken("static", "company-records")

	_, err := New(enctransit.Config{
		Addr: fake.URL(), Mount: fake.Mount(), TokenFile: token, Environment: "local", HTTPClient: fake.HTTPClient(),
		KeyTemplates: map[keys.Purpose]string{keys.PurposeRecords: template},
	}, []field.Option{field.WithMaxBatch(0)})

	assert.Error(t, err)
}

func TestRoundTrip_OpensUnderTheRowBindingOfTheLibrary(t *testing.T) {
	f := newFixture(t)
	row := uuid.New()

	ct, err := f.client.Encrypt(context.Background(), f.tenant, "client", row, []byte(`{"contacts":[]}`))
	require.NoError(t, err)
	assert.Contains(t, ct, "vault:v1:")

	out, err := f.client.Decrypt(context.Background(), f.tenant, []port.Protected{{Table: "client", RowID: row, Ciphertext: ct}})
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.JSONEq(t, `{"contacts":[]}`, string(out[0]))

	var viaLibrary struct{ Contacts []any }
	p, err := field.NewProtector(f.client.Service(), f.client.Service())
	require.NoError(t, err)
	binding, err := keys.NewBinding(f.tenant, keys.PurposeRecords, "client", row)
	require.NoError(t, err)
	require.NoError(t, p.Open(context.Background(), binding, keys.Token(ct), &viaLibrary), "the stored token is the library's token")
}

func TestDecrypt_APageKeepsItsOrder(t *testing.T) {
	f := newFixture(t)
	var items []port.Protected
	for _, body := range []string{`{"n":1}`, `{"n":2}`, `{"n":3}`} {
		row := uuid.New()
		ct, err := f.client.Encrypt(context.Background(), f.tenant, "vendor", row, []byte(body))
		require.NoError(t, err)
		items = append(items, port.Protected{Table: "vendor", RowID: row, Ciphertext: ct})
	}

	out, err := f.client.Decrypt(context.Background(), f.tenant, items)

	require.NoError(t, err)
	require.Len(t, out, 3)
	assert.JSONEq(t, `{"n":1}`, string(out[0]))
	assert.JSONEq(t, `{"n":3}`, string(out[2]))
}

func TestDecrypt_ARowTheLibraryRefusesAsABinding_FailsTheWholeBatchBeforeAnyCallAndCountsNoReason(t *testing.T) {
	f := newFixture(t)
	row := uuid.New()
	ct, err := f.client.Encrypt(context.Background(), f.tenant, "vendor", row, []byte(`{"n":1}`))
	require.NoError(t, err)
	for name, bad := range map[string]port.Protected{
		"a zero row id":        {Table: "vendor", RowID: uuid.Nil, Ciphertext: ct},
		"a table of no format": {Table: "Not A Table", RowID: row, Ciphertext: ct},
	} {
		t.Run(name, func(t *testing.T) {
			m := mocks.NewMockMetrics(gomock.NewController(t))
			good := port.Protected{Table: "vendor", RowID: row, Ciphertext: ct}

			out, err := f.client.WithMetrics(m).Decrypt(context.Background(), f.tenant, []port.Protected{good, bad})

			assert.Equal(t, errcode.ValidationFailed, codeOf(t, err))
			assert.Nil(t, out)
			assert.Zero(t, f.fake.Count(enctest.OpDecrypt))
		})
	}
}

func TestDecrypt_NoItems_MakesNoCall(t *testing.T) {
	f := newFixture(t)

	out, err := f.client.Decrypt(context.Background(), f.tenant, nil)

	require.NoError(t, err)
	assert.Empty(t, out)
	assert.Zero(t, f.fake.Count(enctest.OpDecrypt))
}

func TestDecrypt_ATokenCopiedToAnotherRow_IsRefusedAndCounted(t *testing.T) {
	f := newFixture(t)
	m := mocks.NewMockMetrics(gomock.NewController(t))
	m.EXPECT().DecryptFailure("context_mismatch")
	c := f.client.WithMetrics(m)
	ct, err := c.Encrypt(context.Background(), f.tenant, "client", uuid.New(), []byte(`{}`))
	require.NoError(t, err)

	out, err := c.Decrypt(context.Background(), f.tenant, []port.Protected{{Table: "client", RowID: uuid.New(), Ciphertext: ct}})

	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err), "a ciphertext bound to another row does not open (LLD §6.2 item 2)")
	assert.Nil(t, out)
}

func TestDecrypt_ADamagedToken_IsRefusedAndCountedAsAContextFailure(t *testing.T) {
	f := newFixture(t)
	m := mocks.NewMockMetrics(gomock.NewController(t))
	m.EXPECT().DecryptFailure("context_mismatch")

	_, err := f.client.WithMetrics(m).Decrypt(context.Background(), f.tenant, []port.Protected{{Table: "client", RowID: uuid.New(), Ciphertext: "not a token"}})

	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err))
}

func TestDecrypt_OneBadItemOfAPage_ReturnsNothingAndCountsOneReason(t *testing.T) {
	f := newFixture(t)
	items := make([]port.Protected, 3)
	for i := range items {
		row := uuid.New()
		ct, err := f.client.Encrypt(context.Background(), f.tenant, "client", row, []byte(`{}`))
		require.NoError(t, err)
		items[i] = port.Protected{Table: "client", RowID: row, Ciphertext: ct}
	}
	items[1].RowID = uuid.New()
	m := mocks.NewMockMetrics(gomock.NewController(t))
	m.EXPECT().DecryptFailure("context_mismatch")

	out, err := f.client.WithMetrics(m).Decrypt(context.Background(), f.tenant, items)

	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err))
	assert.Nil(t, out)
}

func TestFailures_AreCountedByReasonAndAnswerEncryptionUnavailable(t *testing.T) {
	tests := []struct {
		name  string
		fault enctest.Fault
		want  string
	}{
		{"the engine is down", enctest.FaultOutage, "engine_unavailable"},
		{"a policy refuses the role", enctest.FaultAccessDenied, "engine_unavailable"},
		{"the tenant key is gone", enctest.FaultKeyMissing, "key_missing"},
		{"the context is refused", enctest.FaultContextMismatch, "context_mismatch"},
		{"the token fails authentication", enctest.FaultTampered, "context_mismatch"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			row := uuid.New()
			ct, err := f.client.Encrypt(context.Background(), f.tenant, "client", row, []byte(`{}`))
			require.NoError(t, err)
			m := mocks.NewMockMetrics(gomock.NewController(t))
			m.EXPECT().DecryptFailure(tt.want)
			f.fake.Inject(tt.fault, 10, enctest.OpDecrypt)

			_, err = f.client.WithMetrics(m).Decrypt(context.Background(), f.tenant, []port.Protected{{Table: "client", RowID: row, Ciphertext: ct}})

			assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err))
			assert.Equal(t, tt.want == "context_mismatch", errors.Is(err, port.ErrDamagedValue), "only a damaged value is marked as one")
		})
	}
}

func TestEncrypt_Outage_AnswersEncryptionUnavailableWithoutACount(t *testing.T) {
	f := newFixture(t)
	f.fake.Inject(enctest.FaultOutage, 10, enctest.OpEncrypt)
	m := mocks.NewMockMetrics(gomock.NewController(t))

	_, err := f.client.WithMetrics(m).Encrypt(context.Background(), f.tenant, "client", uuid.New(), []byte(`{}`))

	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err))
}

func TestEncrypt_ARefusedInput_AnswersAValidationError(t *testing.T) {
	f := newFixture(t)

	_, err := f.client.Encrypt(context.Background(), f.tenant, "client", uuid.New(), []byte(`not json`))

	assert.Equal(t, errcode.ValidationFailed, codeOf(t, err))
}

func TestLatestKeyVersion_ATenantWithoutAKey_IsCountedAsMissing(t *testing.T) {
	f := newFixture(t)
	other := uuid.New()
	m := mocks.NewMockMetrics(gomock.NewController(t))
	m.EXPECT().DecryptFailure("key_missing")

	_, err := f.client.WithMetrics(m).LatestKeyVersion(context.Background(), other)

	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err))
}

func TestHash_WritesTheVersionPrefixAndKeepsTheVersionAsked(t *testing.T) {
	f := newFixture(t)
	require.Equal(t, 2, f.fake.Rotate(f.key()))

	first, err := f.client.Hash(context.Background(), f.tenant, 1, "a@b.example")
	require.NoError(t, err)
	second, err := f.client.Hash(context.Background(), f.tenant, 2, "a@b.example")
	require.NoError(t, err)
	again, err := f.client.Hash(context.Background(), f.tenant, 2, "a@b.example")
	require.NoError(t, err)

	assert.Regexp(t, `^v1:`, first)
	assert.Regexp(t, `^v2:`, second)
	assert.Equal(t, second, again, "the hash of one address under one version is stable")
	assert.NotEqual(t, first[3:], second[3:], "another key version gives another digest")
}

func TestHash_Failures_AnswerEncryptionUnavailable(t *testing.T) {
	f := newFixture(t)
	f.fake.Inject(enctest.FaultOutage, 10, enctest.OpHMAC)

	_, err := f.client.Hash(context.Background(), f.tenant, 1, "a@b.example")
	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err))
	f.fake.ClearFaults()

	_, err = f.client.Hash(context.Background(), f.tenant, 0, "a@b.example")
	assert.Equal(t, errcode.ValidationFailed, codeOf(t, err), "the library refuses a version below 1")
	_, err = f.client.Hash(context.Background(), f.tenant, 1, "")
	assert.Equal(t, errcode.ValidationFailed, codeOf(t, err), "an empty address is never hashed")
}

func TestLatestKeyVersion_FollowsARotation(t *testing.T) {
	f := newFixture(t)

	before, err := f.client.LatestKeyVersion(context.Background(), f.tenant)
	require.NoError(t, err)
	f.fake.Rotate(f.key())
	after, err := f.client.LatestKeyVersion(context.Background(), f.tenant)
	require.NoError(t, err)

	assert.Equal(t, 1, before)
	assert.Equal(t, 2, after)
}

func TestLatestKeyVersion_Outage_AnswersEncryptionUnavailable(t *testing.T) {
	f := newFixture(t)
	f.fake.Inject(enctest.FaultOutage, 10, enctest.OpKeyRead)

	_, err := f.client.LatestKeyVersion(context.Background(), f.tenant)

	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err))
}

func TestLatestKeyVersion_AMisconfiguredKey_AnswersEncryptionUnavailable(t *testing.T) {
	f := newFixture(t)
	other := uuid.New()
	f.fake.CreateMisconfiguredKey("tender-erasure-"+other.String(), "exportable")

	_, err := f.client.LatestKeyVersion(context.Background(), other)

	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, err), "a key that may be exported is refused")
}

func TestUnexpectedError_AnswersEncryptionUnavailable(t *testing.T) {
	assert.Equal(t, errcode.EncryptionUnavailable, codeOf(t, (&Client{}).failed(assert.AnError)))
}

func TestConfigurationError_AnswersInternalError(t *testing.T) {
	_, err := New(enctransit.Config{}, nil)
	require.Error(t, err)

	assert.Equal(t, errcode.InternalError, codeOf(t, (&Client{}).failed(err)))
}
