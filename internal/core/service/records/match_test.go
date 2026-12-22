package records

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

const address = "Ann@Acme.example"

var errKeyService = errors.New("the key service failed")

// holds makes the lookup of the tenant name these records for the address.
func (f *fix) holds(refs ...port.RecordRef) {
	f.finder.EXPECT().KeyVersions(gomock.Any(), tenant).Return([]int{2}, nil).Times(2)
	f.crypto.EXPECT().LatestKeyVersion(gomock.Any(), tenant).Return(2, nil)
	f.crypto.EXPECT().Hash(gomock.Any(), tenant, 2, "ann@acme.example").Return("v2:ann", nil)
	f.finder.EXPECT().Find(gomock.Any(), tenant, []string{"v2:ann"}).Return(refs, nil)
}

func clientRef(n byte) port.RecordRef { return port.RecordRef{Kind: port.KindClient, ID: rid(n)} }

func (f *fix) clientIs(n byte, archivedAt *time.Time) {
	f.clients.EXPECT().Get(gomock.Any(), tenant, rid(n)).Return(client.Client{ID: rid(n), ArchivedAt: archivedAt}, nil)
}

func TestMatchListsTheFirstTwoActiveClientsThatHoldTheAddress(t *testing.T) {
	f := newFix(t)
	archived := start
	f.holds(port.RecordRef{Kind: port.KindVendor, ID: rid(9)}, clientRef(1), clientRef(2), clientRef(3), clientRef(4))
	f.clientIs(1, nil)
	f.clientIs(2, &archived)
	f.clientIs(3, nil)

	ids, err := f.svc.Match(context.Background(), tenant, address)

	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{rid(1), rid(3)}, ids, "a vendor, an archived client and a third match are not listed")
}

func TestMatchSkipsAClientThatLeftBetweenTheLookupAndTheRead(t *testing.T) {
	f := newFix(t)
	f.holds(clientRef(1), clientRef(2))
	f.clients.EXPECT().Get(gomock.Any(), tenant, rid(1)).Return(client.Client{}, errcode.New(errcode.ClientNotFound, ""))
	f.clientIs(2, nil)

	ids, err := f.svc.Match(context.Background(), tenant, address)

	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{rid(2)}, ids)
}

func TestMatchOfAnAddressNoClientHoldsIsAnEmptyList(t *testing.T) {
	f := newFix(t)
	f.holds()

	ids, err := f.svc.Match(context.Background(), tenant, address)

	require.NoError(t, err)
	assert.NotNil(t, ids)
	assert.Empty(t, ids)
}

func TestMatchAnswersTheFailureOfItsReads(t *testing.T) {
	f := newFix(t)
	f.holds(clientRef(1))
	f.clients.EXPECT().Get(gomock.Any(), tenant, rid(1)).Return(client.Client{}, errKeyService)

	_, err := f.svc.Match(context.Background(), tenant, address)

	assert.ErrorIs(t, err, errKeyService)

	f = newFix(t)
	f.finder.EXPECT().KeyVersions(gomock.Any(), tenant).Return(nil, errKeyService)

	_, err = f.svc.Match(context.Background(), tenant, address)

	assert.ErrorIs(t, err, errKeyService)
}
