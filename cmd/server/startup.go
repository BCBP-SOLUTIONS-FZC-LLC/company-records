package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/peer"
)

var ErrEpochBehind = errors.New("restore epoch of the database is below the highest published epoch")

// checkEpoch refuses to start while service_state.restore_epoch is below the epoch entry of the key service
// (LLD §8.1 item 2).
func checkEpoch(ctx context.Context, published func(context.Context) (int, error), stored func(context.Context) (int, error)) error {
	highest, err := published(ctx)
	if err != nil {
		return fmt.Errorf("read the restore epoch entry: %w", err)
	}
	current, err := stored(ctx)
	if err != nil {
		return fmt.Errorf("read service_state: %w", err)
	}
	if current < highest {
		return fmt.Errorf("%w: database %d, published %d", ErrEpochBehind, current, highest)
	}
	return nil
}

func storedEpoch(pool *pgcommon.Pool) func(context.Context) (int, error) {
	return func(ctx context.Context) (int, error) {
		var epoch int
		err := pool.WithConn(ctx, func(ctx context.Context, conn *pgxpool.Conn) error {
			return conn.QueryRow(ctx, `SELECT restore_epoch FROM service_state WHERE id = 1`).Scan(&epoch)
		})
		return epoch, err
	}
}

const peerProbeTimeout = time.Second

// peerProbe asks a peer's liveness path. The answer is reported by /readyz and never gates it (LLD §8.1 item 1).
func peerProbe(p *peer.Client) func(context.Context) error {
	return func(ctx context.Context) error {
		return p.Do(ctx, peer.Call{Method: http.MethodGet, Path: "/healthz", Caller: peer.Workload, Timeout: peerProbeTimeout, Operation: "health_probe"})
	}
}
