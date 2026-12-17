package port

import (
	"context"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/trade"
)

// TradeStore reads and writes the trade table (LLD §3.9). A write runs in the transaction of ctx and every query
// filters by tenant. A missing trade answers TRADE_NOT_FOUND.
type TradeStore interface {
	// Insert adds a trade. A name another trade of the tenant holds, ignoring case, answers TRADE_NAME_TAKEN.
	Insert(ctx context.Context, t trade.Trade) error
	Get(ctx context.Context, tenantID, id uuid.UUID) (trade.Trade, error)
	// Lock reads a trade and holds its row until the transaction ends.
	Lock(ctx context.Context, tenantID, id uuid.UUID) (trade.Trade, error)
	// Update writes the name and the retirement of t, whose RecordVersion is the new one; it applies only to the row
	// at the version before. A name another trade holds answers TRADE_NAME_TAKEN.
	Update(ctx context.Context, t trade.Trade) error
	// List reads one more than q.Limit trades in name order, so the caller sees whether a page follows.
	List(ctx context.Context, tenantID uuid.UUID, q trade.ListQuery) ([]trade.Entry, error)
	// Find reads the trades of the tenant among ids, in id order. An id that names no trade of the tenant is absent.
	Find(ctx context.Context, tenantID uuid.UUID, ids []uuid.UUID) ([]trade.Trade, error)
	// LockShared is Find that holds a shared lock on each row, taken in id order, until the transaction ends
	// (LLD §2.5 item 7). A retirement at the same moment waits for it or goes first.
	LockShared(ctx context.Context, tenantID uuid.UUID, ids []uuid.UUID) ([]trade.Trade, error)
}
