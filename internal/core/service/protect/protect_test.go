package protect

import (
	"context"
	"errors"
	"fmt"
	"slices"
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

func TestFindHashesTheNormalisedAddressUnderEachKeyVersionAndReadsTheRecordsThatHoldAny(t *testing.T) {
	ctrl := gomock.NewController(t)
	crypto, finder := mocks.NewMockEncrypter(ctrl), mocks.NewMockContactFinder(ctrl)
	refs := []port.RecordRef{{Kind: port.KindClient, ID: row}}
	finder.EXPECT().KeyVersions(gomock.Any(), tenant).Return([]int{1, 3}, nil).Times(2)
	crypto.EXPECT().LatestKeyVersion(gomock.Any(), tenant).Return(3, nil)
	crypto.EXPECT().Hash(gomock.Any(), tenant, 1, "a@x.org").Return("v1:a", nil)
	crypto.EXPECT().Hash(gomock.Any(), tenant, 3, "a@x.org").Return("v3:a", nil)
	finder.EXPECT().Find(gomock.Any(), tenant, []string{"v1:a", "v3:a"}).Return(refs, nil)

	hashes, got, err := Find(context.Background(), finder, crypto, tenant, " A@X.org ")

	require.NoError(t, err)
	assert.Equal(t, []string{"v1:a", "v3:a"}, hashes)
	assert.Equal(t, refs, got)
}

// lookup is a contact lookup that holds one record's hash, which a re-hash may move between two reads.
type lookup struct {
	version int
	// before runs ahead of each search, where a committing re-hash would land.
	before func()
}

func (l *lookup) KeyVersions(context.Context, uuid.UUID) ([]int, error) { return []int{l.version}, nil }

func (l *lookup) Find(_ context.Context, _ uuid.UUID, hashes []string) ([]port.RecordRef, error) {
	l.before()
	if !slices.Contains(hashes, fmt.Sprintf("v%d:a", l.version)) {
		return nil, nil
	}
	return []port.RecordRef{{Kind: port.KindClient, ID: row}}, nil
}

func versionedHashes(t *testing.T, latest int) *mocks.MockEncrypter {
	t.Helper()
	crypto := mocks.NewMockEncrypter(gomock.NewController(t))
	crypto.EXPECT().LatestKeyVersion(gomock.Any(), tenant).Return(latest, nil)
	crypto.EXPECT().Hash(gomock.Any(), tenant, gomock.Any(), "a@x.org").DoAndReturn(
		func(_ context.Context, _ uuid.UUID, v int, _ string) (string, error) {
			return fmt.Sprintf("v%d:a", v), nil
		}).AnyTimes()
	return crypto
}

func TestFindSeesARecordRehashedToTheLatestKeyVersionBetweenItsReads(t *testing.T) {
	l := &lookup{version: 1}
	l.before = func() { l.version = 2 }

	hashes, refs, err := Find(context.Background(), l, versionedHashes(t, 2), tenant, "a@x.org")

	require.NoError(t, err)
	assert.Equal(t, []string{"v1:a", "v2:a"}, hashes, "every hash used")
	assert.Len(t, refs, 1)
}

func TestFindSearchesAgainWhenTheLookupMovesToAVersionNewerThanTheOneRead(t *testing.T) {
	l, searches := &lookup{version: 1}, 0
	l.before = func() {
		searches++
		l.version = 3
	}

	hashes, refs, err := Find(context.Background(), l, versionedHashes(t, 2), tenant, "a@x.org")

	require.NoError(t, err)
	assert.Equal(t, 2, searches)
	assert.Equal(t, []string{"v1:a", "v2:a", "v3:a"}, hashes)
	assert.Len(t, refs, 1)
}

func TestFindGivesUpWhenTheKeyVersionsKeepMoving(t *testing.T) {
	l := &lookup{version: 1}
	l.before = func() { l.version++ }

	_, _, err := Find(context.Background(), l, versionedHashes(t, 1), tenant, "a@x.org")

	e, ok := errcode.As(err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, "SERVICE_UNAVAILABLE", e.Code.Name())
}

func TestFindOfALookupWithoutHashesReadsNothing(t *testing.T) {
	ctrl := gomock.NewController(t)
	finder := mocks.NewMockContactFinder(ctrl)
	finder.EXPECT().KeyVersions(gomock.Any(), tenant).Return(nil, nil)

	hashes, got, err := Find(context.Background(), finder, mocks.NewMockEncrypter(ctrl), tenant, "a@x.org")

	require.NoError(t, err)
	assert.Empty(t, hashes)
	assert.Empty(t, got)
}

func TestFindAnswersTheFailureOfEachCall(t *testing.T) {
	for name, arrange := range map[string]func(*mocks.MockContactFinder, *mocks.MockEncrypter){
		"key versions": func(f *mocks.MockContactFinder, _ *mocks.MockEncrypter) {
			f.EXPECT().KeyVersions(gomock.Any(), gomock.Any()).Return(nil, errBoom)
		},
		"latest version": func(f *mocks.MockContactFinder, c *mocks.MockEncrypter) {
			f.EXPECT().KeyVersions(gomock.Any(), gomock.Any()).Return([]int{1}, nil)
			c.EXPECT().LatestKeyVersion(gomock.Any(), gomock.Any()).Return(0, errBoom)
		},
		"hash": func(f *mocks.MockContactFinder, c *mocks.MockEncrypter) {
			f.EXPECT().KeyVersions(gomock.Any(), gomock.Any()).Return([]int{1}, nil)
			c.EXPECT().LatestKeyVersion(gomock.Any(), gomock.Any()).Return(1, nil)
			c.EXPECT().Hash(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return("", errBoom)
		},
		"find": func(f *mocks.MockContactFinder, c *mocks.MockEncrypter) {
			f.EXPECT().KeyVersions(gomock.Any(), gomock.Any()).Return([]int{1}, nil)
			c.EXPECT().LatestKeyVersion(gomock.Any(), gomock.Any()).Return(1, nil)
			c.EXPECT().Hash(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return("v1:a", nil)
			f.EXPECT().Find(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errBoom)
		},
		"key versions again": func(f *mocks.MockContactFinder, c *mocks.MockEncrypter) {
			gomock.InOrder(
				f.EXPECT().KeyVersions(gomock.Any(), gomock.Any()).Return([]int{1}, nil),
				f.EXPECT().KeyVersions(gomock.Any(), gomock.Any()).Return(nil, errBoom),
			)
			c.EXPECT().LatestKeyVersion(gomock.Any(), gomock.Any()).Return(1, nil)
			c.EXPECT().Hash(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return("v1:a", nil)
			f.EXPECT().Find(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			finder, crypto := mocks.NewMockContactFinder(ctrl), mocks.NewMockEncrypter(ctrl)
			arrange(finder, crypto)

			_, _, err := Find(context.Background(), finder, crypto, tenant, "a@x.org")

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
