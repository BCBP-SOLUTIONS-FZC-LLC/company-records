package write

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/idempotency"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

var (
	tenant = uuid.MustParse("00000000-0000-0000-0000-000000000001")
	now    = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	key    = Key{Value: "key-0001", Fingerprint: "fp-a"}
	done   = idempotency.Result{Status: 201, ID: uuid.MustParse("00000000-0000-0000-0000-0000000000aa")}
)

type clock struct{ at time.Time }

func (c clock) Now() time.Time { return c.at }

// fakeTx runs fn at once; a failing fn restores the store, as a rollback does.
type fakeTx struct{ store *fakeKeys }

func (f fakeTx) RunInTx(ctx context.Context, fn func(context.Context) error) error {
	return f.RunInTenantTx(ctx, tenant, fn)
}

func (f fakeTx) RunInTenantTx(ctx context.Context, _ uuid.UUID, fn func(context.Context) error) error {
	saved := f.store.snapshot()
	if err := fn(ctx); err != nil {
		f.store.rows = saved
		return err
	}
	return nil
}

func (f fakeTx) RunAsDeletion(ctx context.Context, id uuid.UUID, fn func(context.Context) error) error {
	return f.RunInTenantTx(ctx, id, fn)
}

type tenantKey struct{}

func (fakeTx) ForTenant(ctx context.Context, id uuid.UUID) context.Context {
	return context.WithValue(ctx, tenantKey{}, id)
}

type fakeKeys struct {
	rows map[string]*idempotency.Record
}

func newKeys() *fakeKeys { return &fakeKeys{rows: map[string]*idempotency.Record{}} }

func (f *fakeKeys) snapshot() map[string]*idempotency.Record {
	out := map[string]*idempotency.Record{}
	for k, v := range f.rows {
		c := *v
		out[k] = &c
	}
	return out
}

func (f *fakeKeys) Find(_ context.Context, _ uuid.UUID, k string) (*idempotency.Record, error) {
	if r, ok := f.rows[k]; ok {
		c := *r
		return &c, nil
	}
	return nil, nil
}

func (f *fakeKeys) Lock(ctx context.Context, t uuid.UUID, k string) (*idempotency.Record, error) {
	return f.Find(ctx, t, k)
}

func (f *fakeKeys) Lease(ctx context.Context, t uuid.UUID, k, fp string, until time.Time) (*idempotency.Record, error) {
	if r, _ := f.Find(ctx, t, k); r != nil {
		return r, nil
	}
	f.rows[k] = &idempotency.Record{Fingerprint: fp, LeaseUntil: &until}
	return nil, nil
}

func (f *fakeKeys) TakeOver(_ context.Context, _ uuid.UUID, k string, until time.Time) error {
	f.rows[k].LeaseUntil = &until
	return nil
}

func (f *fakeKeys) Complete(_ context.Context, _ uuid.UUID, k string, res idempotency.Result) error {
	f.rows[k].Result = &res
	f.rows[k].LeaseUntil = nil
	return nil
}

func (f *fakeKeys) InsertCompleted(ctx context.Context, t uuid.UUID, k, fp string, res idempotency.Result) (*idempotency.Record, error) {
	if r, _ := f.Find(ctx, t, k); r != nil {
		return r, nil
	}
	f.rows[k] = &idempotency.Record{Fingerprint: fp, Result: &res}
	return nil, nil
}

func (f *fakeKeys) Release(_ context.Context, _ uuid.UUID, k string) error {
	delete(f.rows, k)
	return nil
}

type recorder struct {
	port.NopMetrics
	outcomes []string
}

func (r *recorder) IdempotencyOutcome(result string) { r.outcomes = append(r.outcomes, result) }

func setup() (*Runner, *fakeKeys, *recorder) {
	keys := newKeys()
	rec := &recorder{}
	return NewRunner(fakeTx{keys}, keys, clock{now}).WithMetrics(rec), keys, rec
}

func TestLocal_WithoutKey_RunsTheEffectOnce(t *testing.T) {
	r, keys, _ := setup()
	calls := 0

	res, replayed, err := r.Local(context.Background(), tenant, nil, func(context.Context) (idempotency.Result, error) {
		calls++
		return done, nil
	})

	require.NoError(t, err)
	assert.False(t, replayed)
	assert.Equal(t, done, res)
	assert.Equal(t, 1, calls)
	assert.Empty(t, keys.rows)
}

func TestLocal_NewKey_StoresTheResultWithTheEffect(t *testing.T) {
	r, keys, rec := setup()

	res, replayed, err := r.Local(context.Background(), tenant, &key, func(context.Context) (idempotency.Result, error) { return done, nil })

	require.NoError(t, err)
	assert.False(t, replayed)
	assert.Equal(t, done, res)
	assert.Equal(t, &done, keys.rows[key.Value].Result)
	assert.Equal(t, []string{"new"}, rec.outcomes)
}

func TestLocal_CompletedKey_ReplaysWithoutTheEffect(t *testing.T) {
	r, keys, rec := setup()
	keys.rows[key.Value] = &idempotency.Record{Fingerprint: key.Fingerprint, Result: &done}

	res, replayed, err := r.Local(context.Background(), tenant, &key, func(context.Context) (idempotency.Result, error) {
		t.Fatal("the effect must not run on a replay")
		return idempotency.Result{}, nil
	})

	require.NoError(t, err)
	assert.True(t, replayed)
	assert.Equal(t, done, res)
	assert.Equal(t, []string{"replay"}, rec.outcomes)
}

func TestLocal_KeyOfAnotherRequest_IsRefused(t *testing.T) {
	r, keys, rec := setup()
	keys.rows[key.Value] = &idempotency.Record{Fingerprint: "other", Result: &done}

	_, _, err := r.Local(context.Background(), tenant, &key, func(context.Context) (idempotency.Result, error) { return done, nil })

	assert.ErrorIs(t, err, errcode.New(errcode.IdempotencyKeyReused, ""))
	assert.Equal(t, []string{"reused"}, rec.outcomes)
}

func TestLocal_LeasedKeyOfARemoteRoute_IsInFlight(t *testing.T) {
	r, keys, rec := setup()
	later := now.Add(time.Second)
	keys.rows[key.Value] = &idempotency.Record{Fingerprint: key.Fingerprint, LeaseUntil: &later}

	_, _, err := r.Local(context.Background(), tenant, &key, func(context.Context) (idempotency.Result, error) { return done, nil })

	assert.ErrorIs(t, err, errcode.New(errcode.IdempotencyKeyInFlight, ""))
	assert.Equal(t, []string{"in_flight"}, rec.outcomes)
}

func TestLocal_EffectError_StoresNothing(t *testing.T) {
	r, keys, rec := setup()
	boom := errors.New("boom")

	_, _, err := r.Local(context.Background(), tenant, &key, func(context.Context) (idempotency.Result, error) { return idempotency.Result{}, boom })

	assert.ErrorIs(t, err, boom)
	assert.Empty(t, keys.rows)
	assert.Empty(t, rec.outcomes, "a failed request is not an idempotency outcome")
}

// racingKeys makes another request insert the same key between the read and the insert of this one.
type racingKeys struct {
	*fakeKeys
	winner idempotency.Result
}

func (r racingKeys) InsertCompleted(_ context.Context, _ uuid.UUID, k, fp string, _ idempotency.Result) (*idempotency.Record, error) {
	return &idempotency.Record{Fingerprint: fp, Result: &r.winner}, nil
}

func TestLocal_ConcurrentRepeat_RollsBackAndReplaysTheWinner(t *testing.T) {
	keys := newKeys()
	winner := idempotency.Result{Status: 201, ID: uuid.New()}
	r := NewRunner(fakeTx{keys}, racingKeys{keys, winner}, clock{now})

	res, replayed, err := r.Local(context.Background(), tenant, &key, func(context.Context) (idempotency.Result, error) { return done, nil })

	require.NoError(t, err)
	assert.True(t, replayed)
	assert.Equal(t, winner, res)
}

// rerunTx runs fn, then runs it again as a transactor does after a retryable error at commit.
type rerunTx struct{}

func (rerunTx) RunInTx(ctx context.Context, fn func(context.Context) error) error {
	_ = fn(ctx)
	return fn(ctx)
}

func (r rerunTx) RunInTenantTx(ctx context.Context, _ uuid.UUID, fn func(context.Context) error) error {
	return r.RunInTx(ctx, fn)
}

func (r rerunTx) RunAsDeletion(ctx context.Context, _ uuid.UUID, fn func(context.Context) error) error {
	return r.RunInTx(ctx, fn)
}

func (rerunTx) ForTenant(ctx context.Context, _ uuid.UUID) context.Context { return ctx }

func TestForTenantHandsTheTenantToTheTransactor(t *testing.T) {
	id := uuid.New()

	ctx := NewRunner(fakeTx{}, nil, nil).ForTenant(context.Background(), id)

	assert.Equal(t, id, ctx.Value(tenantKey{}))
}

// firstSeesTheKey finds a completed row on its first read and none after, as a retried transaction can.
type firstSeesTheKey struct {
	*fakeKeys
	finds int
}

func (f *firstSeesTheKey) Find(ctx context.Context, t uuid.UUID, k string) (*idempotency.Record, error) {
	f.finds++
	if f.finds == 1 {
		return &idempotency.Record{Fingerprint: key.Fingerprint, Result: &done}, nil
	}
	return f.fakeKeys.Find(ctx, t, k)
}

func TestLocal_TransactionRerun_JudgesTheSecondAttemptAfresh(t *testing.T) {
	cases := []struct {
		name         string
		wantReplayed bool
		wantEffects  int
		wantOutcomes []string
	}{
		{"the first attempt's replay is forgotten", false, 1, []string{"new"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			keys := &firstSeesTheKey{fakeKeys: newKeys()}
			rec := &recorder{}
			r := NewRunner(rerunTx{}, keys, clock{now}).WithMetrics(rec)
			effects := 0

			res, replayed, err := r.Local(context.Background(), tenant, &key, func(context.Context) (idempotency.Result, error) {
				effects++
				return done, nil
			})

			require.NoError(t, err)
			assert.Equal(t, tc.wantReplayed, replayed)
			assert.Equal(t, tc.wantEffects, effects)
			assert.Equal(t, done, res)
			assert.Equal(t, tc.wantOutcomes, rec.outcomes)
		})
	}
}

func TestRemote_NewKey_CallsThePeerThenCompletesInTheEffect(t *testing.T) {
	r, keys, rec := setup()
	var order []string

	res, replayed, err := r.Remote(context.Background(), tenant, key, Remote{
		Lease: idempotency.Lease,
		Call: func(_ context.Context, repeat bool) error {
			assert.False(t, repeat)
			assert.NotNil(t, keys.rows[key.Value].LeaseUntil, "the lease is held during the call")
			order = append(order, "call")
			return nil
		},
		Effect: func(context.Context) (idempotency.Result, error) {
			order = append(order, "effect")
			return done, nil
		},
	})

	require.NoError(t, err)
	assert.False(t, replayed)
	assert.Equal(t, done, res)
	assert.Equal(t, []string{"call", "effect"}, order)
	assert.Equal(t, &done, keys.rows[key.Value].Result)
	assert.Equal(t, []string{"new"}, rec.outcomes)
}

func remote(call func(context.Context, bool) error) Remote {
	return Remote{
		Lease:  idempotency.Lease,
		Call:   call,
		Effect: func(context.Context) (idempotency.Result, error) { return done, nil },
	}
}

func TestRemote_CompletedKey_ReplaysWithoutTheCall(t *testing.T) {
	r, keys, rec := setup()
	keys.rows[key.Value] = &idempotency.Record{Fingerprint: key.Fingerprint, Result: &done}

	res, replayed, err := r.Remote(context.Background(), tenant, key, remote(func(context.Context, bool) error {
		t.Fatal("the call must not run on a replay")
		return nil
	}))

	require.NoError(t, err)
	assert.True(t, replayed)
	assert.Equal(t, done, res)
	assert.Equal(t, []string{"replay"}, rec.outcomes)
}

func TestRemote_LiveLease_IsInFlightAndOtherBodyIsReused(t *testing.T) {
	r, keys, _ := setup()
	later := now.Add(time.Second)
	keys.rows[key.Value] = &idempotency.Record{Fingerprint: key.Fingerprint, LeaseUntil: &later}
	noCall := func(context.Context, bool) error { t.Fatal("no call"); return nil }

	_, _, err := r.Remote(context.Background(), tenant, key, remote(noCall))
	assert.ErrorIs(t, err, errcode.New(errcode.IdempotencyKeyInFlight, ""))

	_, _, err = r.Remote(context.Background(), tenant, Key{Value: key.Value, Fingerprint: "other"}, remote(noCall))
	assert.ErrorIs(t, err, errcode.New(errcode.IdempotencyKeyReused, ""))
}

func TestRemote_PassedLease_IsTakenOverAndTheCallRepeats(t *testing.T) {
	r, keys, rec := setup()
	earlier := now.Add(-time.Second)
	keys.rows[key.Value] = &idempotency.Record{Fingerprint: key.Fingerprint, LeaseUntil: &earlier}
	repeated := false

	res, _, err := r.Remote(context.Background(), tenant, key, remote(func(_ context.Context, repeat bool) error {
		repeated = repeat
		return nil
	}))

	require.NoError(t, err)
	assert.True(t, repeated)
	assert.Equal(t, done, res)
	assert.Equal(t, []string{"takeover"}, rec.outcomes)
}

func TestRemote_FailedCall_ReleasesTheKeySoARetryRunsAgain(t *testing.T) {
	r, keys, rec := setup()
	boom := errors.New("peer down")

	_, _, err := r.Remote(context.Background(), tenant, key, remote(func(context.Context, bool) error { return boom }))

	assert.ErrorIs(t, err, boom)
	assert.Empty(t, keys.rows)
	assert.Empty(t, rec.outcomes)
}

func TestRemote_EffectCompletedByATakeover_ReplaysItsResult(t *testing.T) {
	r, keys, _ := setup()
	other := idempotency.Result{Status: 201, ID: uuid.New()}

	res, replayed, err := r.Remote(context.Background(), tenant, key, remote(func(context.Context, bool) error {
		keys.rows[key.Value].Result = &other
		return nil
	}))

	require.NoError(t, err)
	assert.True(t, replayed)
	assert.Equal(t, other, res)
}

func TestRemote_EffectError_ReleasesTheKey(t *testing.T) {
	r, keys, _ := setup()
	boom := errors.New("constraint")

	_, _, err := r.Remote(context.Background(), tenant, key, Remote{
		Lease:  idempotency.Lease,
		Call:   func(context.Context, bool) error { return nil },
		Effect: func(context.Context) (idempotency.Result, error) { return idempotency.Result{}, boom },
	})

	assert.ErrorIs(t, err, boom)
	assert.Empty(t, keys.rows)
}

// liveKeys refuses to release under a request that has ended, as the database does.
type liveKeys struct{ *fakeKeys }

func (l liveKeys) Release(ctx context.Context, t uuid.UUID, k string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return l.fakeKeys.Release(ctx, t, k)
}

func TestRemote_CallerGoneDuringTheCall_StillReleasesTheKey(t *testing.T) {
	keys := newKeys()
	r := NewRunner(fakeTx{keys}, liveKeys{keys}, clock{now})
	ctx, leave := context.WithCancel(context.Background())
	defer leave()

	_, _, err := r.Remote(ctx, tenant, key, remote(func(ctx context.Context, _ bool) error {
		leave()
		return ctx.Err()
	}))

	assert.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, keys.rows, "a repeat runs at once (LLD §4.3 item 4)")
}

// failingRelease cannot delete the row.
type failingRelease struct{ *fakeKeys }

func (failingRelease) Release(context.Context, uuid.UUID, string) error { return errors.New("db down") }

func TestRemote_ReleaseFailure_IsReportedWithTheOriginalError(t *testing.T) {
	keys := newKeys()
	r := NewRunner(fakeTx{keys}, failingRelease{keys}, clock{now})
	boom := errors.New("peer down")

	_, _, err := r.Remote(context.Background(), tenant, key, remote(func(context.Context, bool) error { return boom }))

	assert.ErrorIs(t, err, boom)
	assert.ErrorContains(t, err, "db down")
}

func TestRemote_RowGoneBeforeTheEffect_IsInFlight(t *testing.T) {
	r, keys, _ := setup()

	_, _, err := r.Remote(context.Background(), tenant, key, remote(func(context.Context, bool) error {
		delete(keys.rows, key.Value)
		return nil
	}))

	assert.ErrorIs(t, err, errcode.New(errcode.IdempotencyKeyInFlight, ""))
}
