package main

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port/mocks"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/rehash"
)

type fakeRehasher struct {
	res rehash.Result
	err error
}

func (f fakeRehasher) Run(context.Context) (rehash.Result, error) { return f.res, f.err }

func TestRehashContactsReportsItsCountsAndTheTenantsStillBehind(t *testing.T) {
	m := mocks.NewMockMetrics(gomock.NewController(t))
	m.EXPECT().ContactHashStale(1)

	items, err := rehashContacts(context.Background(), fakeRehasher{res: rehash.Result{Rehashed: 3, Current: 2, Closed: 1, Behind: 1}}, m)

	require.NoError(t, err)
	assert.Equal(t, map[string]int{"rehashed": 3, "current": 2, "closed": 1, "behind": 1}, items)
}

func TestRehashContactsFailsWhenATenantFailedAndStillReportsTheRun(t *testing.T) {
	tenant := uuid.MustParse("00000000-0000-7000-8000-0000000000a1")
	boom := errors.New("boom")
	m := mocks.NewMockMetrics(gomock.NewController(t))
	m.EXPECT().ContactHashStale(1)
	res := rehash.Result{Rehashed: 1, Behind: 1, Failures: []rehash.Failure{{TenantID: tenant, Err: boom}}}

	items, err := rehashContacts(context.Background(), fakeRehasher{res: res}, m)

	require.ErrorIs(t, err, boom)
	assert.Contains(t, err.Error(), tenant.String())
	assert.Equal(t, 1, items["rehashed"])
}

func TestRehashContactsOfARunThatDidNotFinishLeavesTheGaugeAlone(t *testing.T) {
	boom := errors.New("boom")
	m := mocks.NewMockMetrics(gomock.NewController(t))

	items, err := rehashContacts(context.Background(), fakeRehasher{res: rehash.Result{Rehashed: 2}, err: boom}, m)

	require.ErrorIs(t, err, boom)
	assert.Equal(t, 2, items["rehashed"], "what was done before the stop is counted")
}
