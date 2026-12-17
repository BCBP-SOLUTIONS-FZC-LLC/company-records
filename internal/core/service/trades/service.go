// Package trades runs the operations of the trade list (LLD §2.8, §4.7). Each write is one transaction holding the
// trade and its audit entry; a trade has no event (LLD §5.1).
package trades

import (
	"context"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/access"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/change"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/idempotency"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/trade"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/admit"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

type Deps struct {
	Run         *write.Runner
	Store       port.TradeStore
	Epoch       port.RestoreEpoch
	Audit       port.AuditTrail
	Departments port.Departments
	Clock       port.Clock
}

type Service struct {
	d     Deps
	newID func() uuid.UUID
}

func New(d Deps) *Service {
	return &Service{d: d, newID: func() uuid.UUID { return uuid.Must(uuid.NewV7()) }}
}

// Result is a trade as its caller sees it.
type Result struct {
	Trade    trade.Trade
	Replayed bool
}

// Page is a page of the list.
type Page struct {
	Items []trade.Trade
	Next  *trade.Position
}

// List asks the store for one row more than the page, which tells whether another page follows. Every member reads
// the list (LLD §2.8 item 1).
func (s *Service) List(ctx context.Context, id identity.Identity, q trade.ListQuery) (Page, error) {
	entries, err := s.d.Store.List(ctx, id.TenantID, q)
	if err != nil {
		return Page{}, err
	}
	var page Page
	if len(entries) > q.Limit {
		entries = entries[:q.Limit]
		last := entries[len(entries)-1].Position()
		page.Next = &last
	}
	for _, e := range entries {
		page.Items = append(page.Items, e.Trade)
	}
	return page, nil
}

// Create answers a repeat of its key with the trade as it stands now (LLD §4.3 item 3).
func (s *Service) Create(ctx context.Context, id identity.Identity, key *write.Key, name string) (Result, error) {
	if err := s.maintainer(ctx, id); err != nil {
		return Result{}, err
	}
	rowID, now := s.newID(), s.now()
	t := trade.Trade{ID: rowID, TenantID: id.TenantID, Name: name, RecordVersion: 1, CreatedAt: now, UpdatedAt: now}
	effect := func(ctx context.Context) (idempotency.Result, error) {
		if err := s.d.Store.Insert(ctx, t); err != nil {
			return idempotency.Result{}, err
		}
		return idempotency.Result{Status: 201, ID: rowID}, s.record(ctx, id, trade.ActionCreated, t, trade.Changes(trade.Trade{}, t), now)
	}
	res, replayed, err := s.d.Run.Local(ctx, id.TenantID, key, effect)
	if key != nil && nameTaken(err) {
		// A request that repeats the key while the first is still running meets the first one's name before it can
		// meet its key. The first has committed by now, so the key answers (LLD §4.3 item 4).
		res, replayed, err = s.d.Run.Local(ctx, id.TenantID, key, effect)
	}
	if err != nil {
		return Result{}, err
	}
	if !replayed {
		return Result{Trade: t}, nil
	}
	current, err := s.d.Store.Get(ctx, id.TenantID, res.ID)
	if err != nil {
		return Result{}, err
	}
	return Result{Trade: current, Replayed: true}, nil
}

func nameTaken(err error) bool {
	e, ok := errcode.As(err)
	return ok && e.Code == errcode.TradeNameTaken
}

// Update renames a trade, a retired one included (LLD §2.8 item 3).
func (s *Service) Update(ctx context.Context, id identity.Identity, tradeID uuid.UUID, version int64, name string) (Result, error) {
	return s.change(ctx, id, tradeID, version, plan{
		action: trade.ActionRenamed,
		apply:  func(t trade.Trade) trade.Trade { t.Name = name; return t },
	})
}

func (s *Service) Retire(ctx context.Context, id identity.Identity, tradeID uuid.UUID, version int64) (Result, error) {
	return s.change(ctx, id, tradeID, version, plan{
		action: trade.ActionRetired,
		check: func(t trade.Trade) error {
			if t.Retired() {
				return errcode.New(errcode.TradeRetired, "The trade is already retired.")
			}
			return nil
		},
		apply: func(t trade.Trade) trade.Trade {
			at := s.now()
			t.RetiredAt = &at
			return t
		},
	})
}

func (s *Service) Restore(ctx context.Context, id identity.Identity, tradeID uuid.UUID, version int64) (Result, error) {
	return s.change(ctx, id, tradeID, version, plan{
		action: trade.ActionReturned,
		check: func(t trade.Trade) error {
			if !t.Retired() {
				return errcode.New(errcode.TradeNotRetired, "The trade is not retired.")
			}
			return nil
		},
		apply: func(t trade.Trade) trade.Trade {
			t.RetiredAt = nil
			return t
		},
	})
}

// plan is what one change does to the trade it read. check refuses by state and may be nil.
type plan struct {
	action string
	check  func(trade.Trade) error
	apply  func(trade.Trade) trade.Trade
}

// admit refuses a trade that is not at the version the caller read, then one the operation does not fit. The version
// comes first, so a caller who is behind is told to read again (LLD §4.3 item 5).
func (p plan) admit(t trade.Trade, version int64) error {
	if t.RecordVersion != version {
		return errcode.New(errcode.OptimisticLockConflict, "The trade changed since it was read.").
			With("current_record_version", t.RecordVersion)
	}
	if p.check != nil {
		return p.check(t)
	}
	return nil
}

// change reads the trade, then locks the row and writes it if it is still at the version read. A change that alters
// nothing writes nothing (LLD §10.2).
func (s *Service) change(ctx context.Context, id identity.Identity, tradeID uuid.UUID, version int64, p plan) (Result, error) {
	if err := s.maintainer(ctx, id); err != nil {
		return Result{}, err
	}
	cur, err := s.d.Store.Get(ctx, id.TenantID, tradeID)
	if err != nil {
		return Result{}, err
	}
	if err := p.admit(cur, version); err != nil {
		return Result{}, err
	}
	next := p.apply(cur)
	ch := trade.Changes(cur, next)
	if len(ch.Fields) == 0 {
		return Result{Trade: cur}, nil
	}
	now := s.now()
	next.RecordVersion, next.UpdatedAt = version+1, now

	_, _, err = s.d.Run.Local(ctx, id.TenantID, nil, func(ctx context.Context) (idempotency.Result, error) {
		locked, err := s.d.Store.Lock(ctx, id.TenantID, tradeID)
		if err != nil {
			return idempotency.Result{}, err
		}
		if err := p.admit(locked, version); err != nil {
			return idempotency.Result{}, err
		}
		if err := s.d.Store.Update(ctx, next); err != nil {
			return idempotency.Result{}, err
		}
		return idempotency.Result{}, s.record(ctx, id, p.action, next, ch, now)
	})
	if err != nil {
		return Result{}, err
	}
	return Result{Trade: next}, nil
}

// record writes the audit entry of a change in the caller's transaction (LLD §2.6).
func (s *Service) record(ctx context.Context, id identity.Identity, action string, t trade.Trade, ch change.Change, at time.Time) error {
	epoch, err := s.d.Epoch.Current(ctx)
	if err != nil {
		return err
	}
	return s.d.Audit.Record(ctx, port.AuditEntry{
		TenantID: id.TenantID, Action: action, ActorID: id.UserID, TargetKind: trade.Table, TargetID: t.ID.String(),
		KeyParts:   []string{t.ID.String(), strconv.FormatInt(epoch, 10), strconv.FormatInt(t.RecordVersion, 10)},
		OccurredAt: at, Metadata: ch.Metadata(t.RecordVersion),
	})
}

// now is the instant of a write, cut to the microseconds the database keeps.
func (s *Service) now() time.Time { return s.d.Clock.Now().UTC().Truncate(time.Microsecond) }

// maintainer admits a Procurement approver or a Tenant Admin. The role decides first (LLD §7.3).
func (s *Service) maintainer(ctx context.Context, id identity.Identity) error {
	ok, err := admit.Decide(ctx, s.d.Departments, id, access.MaintainsTradesByRole, access.SystemDepartments.MaintainsTrades)
	if err != nil {
		return err
	}
	if !ok {
		return errcode.New(errcode.RoleInsufficient, "Only a Procurement approver or a Tenant Admin changes the trade list.")
	}
	return nil
}
