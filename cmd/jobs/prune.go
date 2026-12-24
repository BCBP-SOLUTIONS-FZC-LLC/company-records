package main

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	pgidem "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres/idempotency"
)

// idempotencyBatch is the number of expired keys one run claims (LLD §7.1).
const idempotencyBatch = 5000

// outboxBatch is the number of published events one delete removes.
const outboxBatch = 1000

type keyStore interface {
	ClaimExpired(ctx context.Context, batch int32) ([]pgidem.Expired, error)
	Delete(ctx context.Context, tenantID uuid.UUID, keys []string) (int64, error)
}

type tenantTx interface {
	RunInTenantTx(ctx context.Context, tenantID uuid.UUID, fn func(ctx context.Context) error) error
}

// pruneIdempotency deletes the keys one claim lists, a transaction per tenant under that tenant's setting (LLD §7.1
// item 2).
func pruneIdempotency(ctx context.Context, store keyStore, tx tenantTx) (map[string]int, error) {
	claimed, err := store.ClaimExpired(ctx, idempotencyBatch)
	if err != nil {
		return nil, fmt.Errorf("claim expired keys: %w", err)
	}
	deleted := 0
	for _, group := range claimed {
		// The function runs again after a deadlock, so the count is added only once the delete has committed.
		var n int64
		err := tx.RunInTenantTx(ctx, group.TenantID, func(ctx context.Context) (err error) {
			n, err = store.Delete(ctx, group.TenantID, group.Keys)
			return err
		})
		if err != nil {
			return map[string]int{"deleted": deleted}, fmt.Errorf("delete expired keys of tenant %s: %w", group.TenantID, err)
		}
		deleted += int(n)
	}
	return map[string]int{"deleted": deleted}, nil
}

type outboxPruner func(ctx context.Context, olderThan time.Duration, limit int) (int64, error)

// pruneOutbox deletes published events older than after, a batch at a time, until a batch comes back short.
func pruneOutbox(ctx context.Context, prune outboxPruner, after time.Duration) (map[string]int, error) {
	deleted := 0
	for {
		n, err := prune(ctx, after, outboxBatch)
		deleted += int(n)
		if err != nil {
			return map[string]int{"deleted": deleted}, fmt.Errorf("prune published events: %w", err)
		}
		if n < outboxBatch {
			return map[string]int{"deleted": deleted}, nil
		}
		if err := ctx.Err(); err != nil {
			return map[string]int{"deleted": deleted}, err
		}
	}
}
