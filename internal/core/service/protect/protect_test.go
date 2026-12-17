package protect

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port/mocks"
)

var (
	tenant  = uuid.MustParse("00000000-0000-7000-8000-0000000000a1")
	row     = uuid.MustParse("00000000-0000-7000-8000-0000000000b1")
	errBoom = errors.New("the key service failed")
)

func TestSealEncryptsTheObjectThenHashesEachAddressUnderTheLatestKeyVersion(t *testing.T) {
	crypto := mocks.NewMockEncrypter(gomock.NewController(t))
	gomock.InOrder(
		crypto.EXPECT().Encrypt(gomock.Any(), tenant, "vendor", row, []byte(`{"a":1}`)).Return("ct", nil),
		crypto.EXPECT().LatestKeyVersion(gomock.Any(), tenant).Return(3, nil),
		crypto.EXPECT().Hash(gomock.Any(), tenant, 3, "a@x.org").Return("v3:a", nil),
		crypto.EXPECT().Hash(gomock.Any(), tenant, 3, "b@x.org").Return("v3:b", nil),
	)

	got, err := Seal(context.Background(), crypto, tenant, "vendor", row, []byte(`{"a":1}`), []string{"a@x.org", "b@x.org"})

	require.NoError(t, err)
	assert.Equal(t, Sealed{Ciphertext: "ct", Hashes: []string{"v3:a", "v3:b"}}, got)
}

func TestSealOfNothingCallsNoKeyService(t *testing.T) {
	crypto := mocks.NewMockEncrypter(gomock.NewController(t))

	got, err := Seal(context.Background(), crypto, tenant, "vendor", row, nil, nil)

	require.NoError(t, err)
	assert.Equal(t, Sealed{Hashes: []string{}}, got)
}

func TestSealAnswersTheFailureOfEachKeyServiceCall(t *testing.T) {
	for name, arrange := range map[string]func(*mocks.MockEncrypter){
		"encrypt": func(c *mocks.MockEncrypter) {
			c.EXPECT().Encrypt(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return("", errBoom)
		},
		"version": func(c *mocks.MockEncrypter) {
			c.EXPECT().Encrypt(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return("ct", nil)
			c.EXPECT().LatestKeyVersion(gomock.Any(), gomock.Any()).Return(0, errBoom)
		},
		"hash": func(c *mocks.MockEncrypter) {
			c.EXPECT().Encrypt(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return("ct", nil)
			c.EXPECT().LatestKeyVersion(gomock.Any(), gomock.Any()).Return(1, nil)
			c.EXPECT().Hash(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return("", errBoom)
		},
	} {
		t.Run(name, func(t *testing.T) {
			crypto := mocks.NewMockEncrypter(gomock.NewController(t))
			arrange(crypto)

			_, err := Seal(context.Background(), crypto, tenant, "vendor", row, []byte(`{}`), []string{"a@x.org"})

			assert.ErrorIs(t, err, errBoom)
		})
	}
}

func TestOpenReadsTheObjectBoundToItsRowAndLeavesARowWithoutOneAsItWas(t *testing.T) {
	crypto := mocks.NewMockEncrypter(gomock.NewController(t))
	crypto.EXPECT().Decrypt(gomock.Any(), tenant, []port.Protected{{Table: "vendor", RowID: row, Ciphertext: "ct"}}).Return([][]byte{[]byte(`{"n":"x"}`)}, nil)
	var got struct{ N string }

	require.NoError(t, Open(context.Background(), crypto, tenant, "vendor", row, "ct", &got))
	assert.Equal(t, "x", got.N)

	got.N = "kept"
	require.NoError(t, Open(context.Background(), crypto, tenant, "vendor", row, "", &got))
	assert.Equal(t, "kept", got.N)
}

func TestOpenRefusesWhatTheKeyServiceCannotGiveBack(t *testing.T) {
	for name, tc := range map[string]struct {
		plain [][]byte
		err   error
		code  string
	}{
		"decrypt fails": {err: errBoom},
		"wrong count":   {plain: [][]byte{}, code: "INTERNAL_ERROR"},
		"not an object": {plain: [][]byte{[]byte(`[1]`)}, code: "INTERNAL_ERROR"},
	} {
		t.Run(name, func(t *testing.T) {
			crypto := mocks.NewMockEncrypter(gomock.NewController(t))
			crypto.EXPECT().Decrypt(gomock.Any(), tenant, gomock.Any()).Return(tc.plain, tc.err)
			var got struct{ N string }

			err := Open(context.Background(), crypto, tenant, "vendor", row, "ct", &got)

			require.Error(t, err)
			if tc.err != nil {
				assert.ErrorIs(t, err, tc.err)
				return
			}
			e, ok := errcode.As(err)
			require.True(t, ok)
			assert.Equal(t, tc.code, e.Code.Name())
		})
	}
}
