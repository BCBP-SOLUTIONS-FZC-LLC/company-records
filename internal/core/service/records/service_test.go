package records

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port/mocks"
)

var (
	tenant = uuid.MustParse("00000000-0000-7000-8000-0000000000a1")
	start  = time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)
)

// stepClock reads a fixed instant that only the test moves.
type stepClock struct{ at time.Time }

func (c *stepClock) Now() time.Time { return c.at }

func (c *stepClock) advance(d time.Duration) { c.at = c.at.Add(d) }

// rid makes a recognisable id.
func rid(n byte) uuid.UUID { return uuid.UUID{15: n} }

type fix struct {
	finder   *mocks.MockContactFinder
	crypto   *mocks.MockEncrypter
	clients  *mocks.MockClientStore
	cpages   *mocks.MockClientPager
	vpages   *mocks.MockVendorPager
	lpages   *mocks.MockLibraryVersionPager
	snapshot *mocks.MockSnapshotter
	epoch    *mocks.MockRestoreEpoch
	run      *mocks.MockTransactor
	deletion *mocks.MockTenantDeletion
	audit    *mocks.MockAuditTrail
	clock    *stepClock
	svc      *Service
}

// newFix builds the service over mocks, with a page of three items, a batch of two rows and a budget of 8 s.
func newFix(t *testing.T) *fix {
	t.Helper()
	ctrl := gomock.NewController(t)
	f := &fix{
		finder: mocks.NewMockContactFinder(ctrl), crypto: mocks.NewMockEncrypter(ctrl), clients: mocks.NewMockClientStore(ctrl),
		cpages: mocks.NewMockClientPager(ctrl), vpages: mocks.NewMockVendorPager(ctrl), lpages: mocks.NewMockLibraryVersionPager(ctrl),
		snapshot: mocks.NewMockSnapshotter(ctrl), epoch: mocks.NewMockRestoreEpoch(ctrl), run: mocks.NewMockTransactor(ctrl),
		deletion: mocks.NewMockTenantDeletion(ctrl), audit: mocks.NewMockAuditTrail(ctrl), clock: &stepClock{at: start},
	}
	f.svc = New(Deps{
		Finder: f.finder, Crypto: f.crypto, Clients: f.clients, ClientPages: f.cpages, VendorPages: f.vpages, LibraryPages: f.lpages,
		Snapshot: f.snapshot, Epoch: f.epoch, Run: f.run, Deletion: f.deletion, Audit: f.audit, Clock: f.clock,
		PageSize: 3, BatchSize: 2, Budget: 8 * time.Second,
	})
	return f
}

func TestNewTakesTheSizesOfTheDesignWhenNoneIsGiven(t *testing.T) {
	s := New(Deps{})

	assert.Equal(t, 500, s.d.PageSize)
	assert.Equal(t, 1000, s.d.BatchSize)
	assert.Equal(t, 8*time.Second, s.d.Budget)

	s = New(Deps{PageSize: 3, BatchSize: 2, Budget: time.Second})

	assert.Equal(t, 3, s.d.PageSize)
	assert.Equal(t, 2, s.d.BatchSize)
	assert.Equal(t, time.Second, s.d.Budget)
}
