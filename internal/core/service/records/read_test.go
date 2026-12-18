package records

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/library"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/vendor"
)

const epoch = int64(7)

type snapKey struct{}

// inSnapshot makes the snapshot run its function once, with a marker in the context that every read must carry.
func (f *fix) inSnapshot() {
	f.snapshot.EXPECT().RunInSnapshot(gomock.Any(), tenant, gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ uuid.UUID, fn func(context.Context) error) error {
			return fn(context.WithValue(ctx, snapKey{}, true))
		})
	f.epoch.EXPECT().Current(inSnap()).Return(epoch, nil)
}

// inSnap matches a context that carries the snapshot marker.
func inSnap() gomock.Matcher {
	return gomock.Cond(func(ctx context.Context) bool { v, _ := ctx.Value(snapKey{}).(bool); return v })
}

func clients(ns ...byte) []client.Client {
	out := make([]client.Client, len(ns))
	for i, n := range ns {
		out[i] = client.Client{ID: rid(n), RecordVersion: int64(n)}
	}
	return out
}

func vendors(ns ...byte) []vendor.Vendor {
	out := make([]vendor.Vendor, len(ns))
	for i, n := range ns {
		out[i] = vendor.Vendor{ID: rid(n), RecordVersion: int64(n)}
	}
	return out
}

func versions(ns ...byte) []library.Entry {
	out := make([]library.Entry, len(ns))
	for i, n := range ns {
		out[i] = library.Entry{Item: library.Item{ID: rid(n + 100), Kind: library.KindApprovedAnswer}, Version: library.Version{ID: rid(n), No: 1}}
	}
	return out
}

func clientItem(n byte) Item {
	return Item{Type: "CompanyClientChanged", Payload: client.Payload(client.Client{ID: rid(n), RecordVersion: int64(n)}, epoch)}
}

func vendorItem(n byte) Item {
	return Item{Type: "CompanyVendorChanged", Payload: vendor.Payload(vendor.Vendor{ID: rid(n), RecordVersion: int64(n)}, epoch)}
}

func versionItem(n byte) Item {
	e := versions(n)[0]
	return Item{Type: "CompanyLibraryItemVersioned", Payload: library.Payload(e.Item, e.Version, epoch)}
}

func TestReadFillsAPageWithClientsThenVendorsAndEndsItAtItsLastItem(t *testing.T) {
	f := newFix(t)
	f.inSnapshot()
	f.cpages.EXPECT().ListAfter(inSnap(), tenant, nil, 4).Return(clients(1, 2), nil)
	f.vpages.EXPECT().ListAfter(inSnap(), tenant, nil, 2).Return(vendors(3, 4), nil)

	page, err := f.svc.Read(context.Background(), tenant, Position{})

	require.NoError(t, err)
	assert.Equal(t, []Item{clientItem(1), clientItem(2), vendorItem(3)}, page.Items)
	assert.Equal(t, &Position{Kind: KindVendor, After: rid(3)}, page.Next)
	assert.Equal(t, epoch, page.RestoreEpoch)
}

func TestReadContinuesAfterTheCursorThroughTheLibraryVersionsToTheLastPage(t *testing.T) {
	f := newFix(t)
	f.inSnapshot()
	after := rid(3)
	f.vpages.EXPECT().ListAfter(inSnap(), tenant, &after, 4).Return(vendors(4), nil)
	f.lpages.EXPECT().VersionsAfter(inSnap(), tenant, nil, 3).Return(versions(5, 6), nil)

	page, err := f.svc.Read(context.Background(), tenant, Position{Kind: KindVendor, After: rid(3)})

	require.NoError(t, err)
	assert.Equal(t, []Item{vendorItem(4), versionItem(5), versionItem(6)}, page.Items)
	assert.Nil(t, page.Next, "a page that ends short of its size is the last")
}

func TestReadOfAPageThatIsExactlyFullIsTheLastWhenNothingFollows(t *testing.T) {
	f := newFix(t)
	f.inSnapshot()
	f.cpages.EXPECT().ListAfter(inSnap(), tenant, nil, 4).Return(clients(1, 2, 3), nil)
	f.vpages.EXPECT().ListAfter(inSnap(), tenant, nil, 1).Return(nil, nil)
	f.lpages.EXPECT().VersionsAfter(inSnap(), tenant, nil, 1).Return(nil, nil)

	page, err := f.svc.Read(context.Background(), tenant, Position{})

	require.NoError(t, err)
	assert.Len(t, page.Items, 3)
	assert.Nil(t, page.Next)
}

func TestReadOfALibraryPageEndsAtTheLastVersion(t *testing.T) {
	f := newFix(t)
	f.inSnapshot()
	after := rid(4)
	f.lpages.EXPECT().VersionsAfter(inSnap(), tenant, &after, 4).Return(versions(5, 6, 7, 8), nil)

	page, err := f.svc.Read(context.Background(), tenant, Position{Kind: KindLibrary, After: rid(4)})

	require.NoError(t, err)
	assert.Equal(t, []Item{versionItem(5), versionItem(6), versionItem(7)}, page.Items)
	assert.Equal(t, &Position{Kind: KindLibrary, After: rid(7)}, page.Next)
}

func TestReadOfATenantWithNoRecordsIsOneEmptyPage(t *testing.T) {
	f := newFix(t)
	f.inSnapshot()
	f.cpages.EXPECT().ListAfter(inSnap(), tenant, nil, 4).Return(nil, nil)
	f.vpages.EXPECT().ListAfter(inSnap(), tenant, nil, 4).Return(nil, nil)
	f.lpages.EXPECT().VersionsAfter(inSnap(), tenant, nil, 4).Return(nil, nil)

	page, err := f.svc.Read(context.Background(), tenant, Position{})

	require.NoError(t, err)
	assert.NotNil(t, page.Items)
	assert.Empty(t, page.Items)
	assert.Nil(t, page.Next)
}

func TestReadAnswersTheFailureOfEachRead(t *testing.T) {
	for name, arrange := range map[string]func(*fix){
		"snapshot": func(f *fix) {
			f.snapshot.EXPECT().RunInSnapshot(gomock.Any(), tenant, gomock.Any()).Return(errKeyService)
		},
		"epoch": func(f *fix) {
			f.snapshot.EXPECT().RunInSnapshot(gomock.Any(), tenant, gomock.Any()).DoAndReturn(
				func(ctx context.Context, _ uuid.UUID, fn func(context.Context) error) error { return fn(ctx) })
			f.epoch.EXPECT().Current(gomock.Any()).Return(int64(0), errKeyService)
		},
		"clients": func(f *fix) {
			f.inSnapshot()
			f.cpages.EXPECT().ListAfter(gomock.Any(), tenant, nil, 4).Return(nil, errKeyService)
		},
		"vendors": func(f *fix) {
			f.inSnapshot()
			f.cpages.EXPECT().ListAfter(gomock.Any(), tenant, nil, 4).Return(nil, nil)
			f.vpages.EXPECT().ListAfter(gomock.Any(), tenant, nil, 4).Return(nil, errKeyService)
		},
		"library": func(f *fix) {
			f.inSnapshot()
			f.cpages.EXPECT().ListAfter(gomock.Any(), tenant, nil, 4).Return(nil, nil)
			f.vpages.EXPECT().ListAfter(gomock.Any(), tenant, nil, 4).Return(nil, nil)
			f.lpages.EXPECT().VersionsAfter(gomock.Any(), tenant, nil, 4).Return(nil, errKeyService)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFix(t)
			arrange(f)

			_, err := f.svc.Read(context.Background(), tenant, Position{})

			assert.ErrorIs(t, err, errKeyService)
		})
	}
}
