package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/peer"
)

func epoch(n int, err error) func(context.Context) (int, error) {
	return func(context.Context) (int, error) { return n, err }
}

func TestCheckEpoch(t *testing.T) {
	ctx := context.Background()

	assert.NoError(t, checkEpoch(ctx, epoch(3, nil), epoch(3, nil)), "equal epochs start")
	assert.NoError(t, checkEpoch(ctx, epoch(3, nil), epoch(4, nil)), "a database above the entry starts")
	assert.ErrorIs(t, checkEpoch(ctx, epoch(4, nil), epoch(3, nil)), ErrEpochBehind, "a database below the entry refuses")
	assert.ErrorContains(t, checkEpoch(ctx, epoch(0, errors.New("sealed")), epoch(3, nil)), "restore epoch entry")
	assert.ErrorContains(t, checkEpoch(ctx, epoch(3, nil), epoch(0, errors.New("down"))), "service_state")
}

func TestPeerProbeReportsThePeersLivenessAnswer(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/healthz", r.URL.Path)
		w.WriteHeader(status)
	}))
	defer srv.Close()
	probe := peerProbe(peer.New("tender", srv.URL, nil))

	require.NoError(t, probe(context.Background()))

	status = http.StatusServiceUnavailable
	assert.Error(t, probe(context.Background()))
}
