// Package write runs the idempotent write of LLD §4.3: a command's effect with its Idempotency-Key.
package write

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/idempotency"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

type Key struct {
	Value       string
	Fingerprint string
}

type Runner struct {
	tx      port.Transactor
	keys    port.IdempotencyStore
	clock   port.Clock
	metrics port.Metrics
}

func NewRunner(tx port.Transactor, keys port.IdempotencyStore, clock port.Clock) *Runner {
	return &Runner{tx: tx, keys: keys, clock: clock, metrics: port.NopMetrics{}}
}

func (r *Runner) WithMetrics(m port.Metrics) *Runner {
	r.metrics = m
	return r
}

func (r *Runner) ForTenant(ctx context.Context, tenantID uuid.UUID) context.Context {
	return r.tx.ForTenant(ctx, tenantID)
}

// errConcurrent rolls back an effect whose key another request completed first.
var errConcurrent = errors.New("the idempotency key was completed by another request")

// Local runs a route that calls no peer. The key row is inserted completed in the effect's transaction, so a
// concurrent repeat waits for it and then replays (LLD §4.3 items 2 and 4). A nil key runs the effect alone.
func (r *Runner) Local(ctx context.Context, tenantID uuid.UUID, key *Key, effect func(ctx context.Context) (idempotency.Result, error)) (res idempotency.Result, replayed bool, err error) {
	if key == nil {
		err = r.tx.RunInTx(ctx, func(ctx context.Context) error {
			res, err = effect(ctx)
			return err
		})
		return res, false, err
	}
	defer func() { r.observe(replayed, false, err) }()
	var winner *idempotency.Record
	err = r.tx.RunInTx(ctx, func(ctx context.Context) error {
		replayed, winner = false, nil
		existing, err := r.keys.Find(ctx, tenantID, key.Value)
		if err != nil {
			return err
		}
		if existing != nil {
			res, err = r.answer(*existing, key.Fingerprint)
			replayed = err == nil
			return err
		}
		out, err := effect(ctx)
		if err != nil {
			return err
		}
		if winner, err = r.keys.InsertCompleted(ctx, tenantID, key.Value, key.Fingerprint, out); err != nil {
			return err
		}
		if winner != nil {
			return errConcurrent
		}
		res = out
		return nil
	})
	if errors.Is(err, errConcurrent) {
		res, err = r.answer(*winner, key.Fingerprint)
		return res, err == nil, err
	}
	return res, replayed, err
}

// answer is what a key that already exists says to a repeat of its request.
func (r *Runner) answer(rec idempotency.Record, fingerprint string) (idempotency.Result, error) {
	decision := idempotency.Decide(rec, fingerprint, r.clock.Now())
	if decision == idempotency.Replay {
		return *rec.Result, nil
	}
	if decision == idempotency.Reused {
		return idempotency.Result{}, errcode.New(errcode.IdempotencyKeyReused, "The Idempotency-Key was used with another request.")
	}
	return idempotency.Result{}, errcode.New(errcode.IdempotencyKeyInFlight, "The request with this Idempotency-Key is still running.")
}

// Remote is a route that calls a peer before it writes (LLD §4.3 item 2). The key row is leased in its own
// transaction, the peer call runs outside any transaction, and Effect writes the record and completes the row. A row
// whose lease passed is taken over and the call runs again with repeat set, so the call must tolerate a repeat.
type Remote struct {
	Lease  time.Duration
	Call   func(ctx context.Context, repeat bool) error
	Effect func(ctx context.Context) (idempotency.Result, error)
}

func (r *Runner) Remote(ctx context.Context, tenantID uuid.UUID, key Key, op Remote) (res idempotency.Result, replayed bool, err error) {
	repeat := false
	defer func() { r.observe(replayed, repeat, err) }()
	err = r.tx.RunInTx(ctx, func(ctx context.Context) error {
		replayed, repeat = false, false
		lease := r.clock.Now().Add(op.Lease)
		existing, err := r.keys.Lease(ctx, tenantID, key.Value, key.Fingerprint, lease)
		if err != nil || existing == nil {
			return err
		}
		if idempotency.Decide(*existing, key.Fingerprint, r.clock.Now()) == idempotency.TakeOver {
			repeat = true
			return r.keys.TakeOver(ctx, tenantID, key.Value, lease)
		}
		res, err = r.answer(*existing, key.Fingerprint)
		replayed = err == nil
		return err
	})
	if err != nil || replayed {
		return res, replayed, err
	}
	if err := op.Call(ctx, repeat); err != nil {
		return res, false, r.release(ctx, tenantID, key.Value, err)
	}
	err = r.tx.RunInTx(ctx, func(ctx context.Context) error {
		replayed = false
		rec, err := r.keys.Lock(ctx, tenantID, key.Value)
		if err != nil {
			return err
		}
		if rec == nil {
			return errcode.New(errcode.IdempotencyKeyInFlight, "The Idempotency-Key row is gone; repeat the request.")
		}
		// A request that outlived its lease may find the row completed by the one that took it over.
		if rec.Result != nil {
			res, replayed = *rec.Result, true
			return nil
		}
		out, err := op.Effect(ctx)
		if err != nil {
			return err
		}
		res = out
		return r.keys.Complete(ctx, tenantID, key.Value, out)
	})
	if err != nil {
		return res, false, r.release(ctx, tenantID, key.Value, err)
	}
	return res, replayed, nil
}

const releaseTimeout = 2 * time.Second

// release deletes the leased row of a request that failed, so a repeat runs from the start instead of waiting out
// the lease. It outlives a caller that has gone, whose repeat is the likeliest one.
func (r *Runner) release(ctx context.Context, tenantID uuid.UUID, key string, cause error) error {
	if e, ok := errcode.As(cause); ok && (e.Code == errcode.IdempotencyKeyInFlight || e.Code == errcode.IdempotencyKeyReused) {
		return cause
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
	defer cancel()
	if err := r.tx.RunInTx(ctx, func(ctx context.Context) error { return r.keys.Release(ctx, tenantID, key) }); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

// observe counts the outcome of a keyed write.
func (r *Runner) observe(replayed, takeover bool, err error) {
	if e, ok := errcode.As(err); ok {
		switch e.Code {
		case errcode.IdempotencyKeyReused:
			r.metrics.IdempotencyOutcome("reused")
		case errcode.IdempotencyKeyInFlight:
			r.metrics.IdempotencyOutcome("in_flight")
		}
		return
	}
	switch {
	case err != nil:
	case replayed:
		r.metrics.IdempotencyOutcome("replay")
	case takeover:
		r.metrics.IdempotencyOutcome("takeover")
	default:
		r.metrics.IdempotencyOutcome("new")
	}
}
