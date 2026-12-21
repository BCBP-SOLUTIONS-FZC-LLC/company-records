package trades

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/access"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/idempotency"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/trade"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port/mocks"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

var (
	tenant   = uuid.MustParse("00000000-0000-7000-8000-0000000000a1")
	actor    = uuid.MustParse("00000000-0000-7000-8000-0000000000a2")
	rowID    = uuid.MustParse("00000000-0000-7000-8000-0000000000b1")
	deptProc = uuid.MustParse("00000000-0000-7000-8000-0000000000d2")
	sys      = access.SystemDepartments{Procurement: deptProc}

	now   = time.Date(2030, 5, 6, 7, 8, 9, 123456789, time.UTC)
	stamp = now.Truncate(time.Microsecond)
	older = time.Date(2029, 1, 2, 3, 4, 5, 0, time.UTC)

	tenantAdmin = identity.Identity{TenantID: tenant, UserID: actor, Roles: []string{identity.RoleTenantAdmin}}
	approver    = level(identity.LevelApprover)
	reviewer    = level(identity.LevelReviewer)
	key         = &write.Key{Value: "key-0001", Fingerprint: "fp-1"}
	errBoom     = errors.New("errBoom")
)

func level(l identity.Level) identity.Identity {
	return identity.Identity{TenantID: tenant, UserID: actor, Departments: map[uuid.UUID]identity.Level{deptProc: l}}
}

type fixedClock struct{}

func (fixedClock) Now() time.Time { return now }

type fix struct {
	order   []string
	tx      *mocks.MockTransactor
	keys    *mocks.MockIdempotencyStore
	store   *mocks.MockTradeStore
	epoch   *mocks.MockRestoreEpoch
	audit   *mocks.MockAuditTrail
	depts   *mocks.MockDepartments
	svc     *Service
	entries []port.AuditEntry
}

func newFix(t *testing.T) *fix {
	t.Helper()
	ctrl := gomock.NewController(t)
	f := &fix{
		tx: mocks.NewMockTransactor(ctrl), keys: mocks.NewMockIdempotencyStore(ctrl), store: mocks.NewMockTradeStore(ctrl),
		epoch: mocks.NewMockRestoreEpoch(ctrl), audit: mocks.NewMockAuditTrail(ctrl), depts: mocks.NewMockDepartments(ctrl),
	}
	f.svc = New(Deps{
		Run: write.NewRunner(f.tx, f.keys, fixedClock{}), Store: f.store, Epoch: f.epoch, Audit: f.audit, Departments: f.depts, Clock: fixedClock{},
	})
	f.svc.newID = func() uuid.UUID { return rowID }
	return f
}

func (f *fix) mark(step string) { f.order = append(f.order, step) }

func (f *fix) departments() { f.depts.EXPECT().Resolve(gomock.Any(), tenant).Return(sys, nil) }

func (f *fix) transaction() {
	f.tx.EXPECT().RunInTx(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
		f.mark("begin")
		defer f.mark("end")
		return fn(ctx)
	})
}

func (f *fix) keyed(result idempotency.Result) {
	f.keys.EXPECT().Find(gomock.Any(), tenant, key.Value).Return(nil, nil)
	f.keys.EXPECT().InsertCompleted(gomock.Any(), tenant, key.Value, key.Fingerprint, result).Return(nil, nil)
}

// recorded lets the audit entry be written, and keeps it.
func (f *fix) recorded() {
	f.epoch.EXPECT().Current(gomock.Any()).Return(int64(7), nil)
	f.audit.EXPECT().Record(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, e port.AuditEntry) error {
		f.mark("audit")
		f.entries = append(f.entries, e)
		return nil
	})
}

func (f *fix) stored(t trade.Trade) { f.store.EXPECT().Get(gomock.Any(), tenant, t.ID).Return(t, nil) }

func (f *fix) locked(t trade.Trade) { f.store.EXPECT().Lock(gomock.Any(), tenant, t.ID).Return(t, nil) }

func (f *fix) updated(got *trade.Trade) {
	f.store.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, t trade.Trade) error {
		f.mark("update")
		*got = t
		return nil
	})
}

func row(mods ...func(*trade.Trade)) trade.Trade {
	t := trade.Trade{ID: rowID, TenantID: tenant, Name: "Civil", RecordVersion: 4, CreatedAt: older, UpdatedAt: older}
	for _, m := range mods {
		m(&t)
	}
	return t
}

func retired(t *trade.Trade) { at := older; t.RetiredAt = &at }

// digest is the SHA-256 an audit entry holds of a field's value, taken over the value's JSON form.
func digest(json string) string {
	sum := sha256.Sum256([]byte(json))
	return hex.EncodeToString(sum[:])
}

func codeOf(t *testing.T, err error) string {
	t.Helper()
	e, ok := errcode.As(err)
	require.True(t, ok, "%v is not a catalogue error", err)
	return e.Code.Name()
}

func TestCreateWritesTheTradeAndItsAuditEntryInOneTransactionWithTheKey(t *testing.T) {
	f := newFix(t)
	f.transaction()
	f.keyed(idempotency.Result{Status: 201, ID: rowID})
	var inserted trade.Trade
	f.store.EXPECT().Insert(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, tr trade.Trade) error {
		f.mark("insert")
		inserted = tr
		return nil
	})
	f.recorded()

	res, err := f.svc.Create(context.Background(), tenantAdmin, key, "Civil")

	require.NoError(t, err)
	assert.Equal(t, []string{"begin", "insert", "audit", "end"}, f.order)
	assert.Equal(t, trade.Trade{ID: rowID, TenantID: tenant, Name: "Civil", RecordVersion: 1, CreatedAt: stamp, UpdatedAt: stamp}, inserted)
	assert.Equal(t, inserted, res.Trade)
	assert.False(t, res.Replayed)
	require.Len(t, f.entries, 1)
	e := f.entries[0]
	assert.Equal(t, "trade.created", e.Action)
	assert.Equal(t, actor, e.ActorID)
	assert.Equal(t, "trade", e.TargetKind)
	assert.Equal(t, rowID.String(), e.TargetID)
	assert.Equal(t, []string{rowID.String(), "7", "1"}, e.KeyParts)
	assert.Equal(t, stamp, e.OccurredAt)
	assert.Equal(t, []string{"name"}, e.Metadata["fields"])
	assert.Equal(t, map[string]string{"name": digest(`"Civil"`)}, e.Metadata["hashes"])
}

func TestCreateByAProcurementApproverAsksTheCatalogOnceAndAReviewerIsRefused(t *testing.T) {
	f := newFix(t)
	f.departments()
	f.transaction()
	f.keyed(idempotency.Result{Status: 201, ID: rowID})
	f.store.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil)
	f.recorded()
	_, err := f.svc.Create(context.Background(), approver, key, "Civil")
	require.NoError(t, err)

	f = newFix(t)
	f.departments()
	_, err = f.svc.Create(context.Background(), reviewer, key, "Civil")
	assert.Equal(t, "ROLE_INSUFFICIENT", codeOf(t, err))
}

func TestACallerWhoIsNoMemberOfProcurementIsRefusedByEveryWrite(t *testing.T) {
	outsider := identity.Identity{TenantID: tenant, UserID: actor}
	for name, call := range map[string]func(*Service) error{
		"create": func(s *Service) error { _, err := s.Create(context.Background(), outsider, key, "Civil"); return err },
		"update": func(s *Service) error {
			_, err := s.Update(context.Background(), outsider, rowID, 4, "Civil")
			return err
		},
		"retire":  func(s *Service) error { _, err := s.Retire(context.Background(), outsider, rowID, 4); return err },
		"restore": func(s *Service) error { _, err := s.Restore(context.Background(), outsider, rowID, 4); return err },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFix(t)
			f.departments()

			assert.Equal(t, "ROLE_INSUFFICIENT", codeOf(t, call(f.svc)))
		})
	}
}

func TestACatalogFailureRefusesAWriteThatNeedsTheDepartment(t *testing.T) {
	f := newFix(t)
	f.depts.EXPECT().Resolve(gomock.Any(), tenant).Return(access.SystemDepartments{}, errcode.New(errcode.DepartmentsUnavailable, ""))

	_, err := f.svc.Create(context.Background(), approver, key, "Civil")

	assert.Equal(t, "DEPARTMENTS_UNAVAILABLE", codeOf(t, err))
}

func TestACatalogFailureRefusesEveryChangeOfAnExistingTradeAndWritesNothing(t *testing.T) {
	for name, call := range map[string]func(*Service) error{
		"update": func(s *Service) error {
			_, err := s.Update(context.Background(), approver, rowID, 4, "Civil")
			return err
		},
		"retire":  func(s *Service) error { _, err := s.Retire(context.Background(), approver, rowID, 4); return err },
		"restore": func(s *Service) error { _, err := s.Restore(context.Background(), approver, rowID, 4); return err },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFix(t)
			f.depts.EXPECT().Resolve(gomock.Any(), tenant).Return(access.SystemDepartments{}, errcode.New(errcode.DepartmentsUnavailable, ""))

			assert.Equal(t, "DEPARTMENTS_UNAVAILABLE", codeOf(t, call(f.svc)))
		})
	}
}

func TestCreateRepeatAnswersTheTradeAsItStandsNow(t *testing.T) {
	f := newFix(t)
	f.transaction()
	f.keys.EXPECT().Find(gomock.Any(), tenant, key.Value).
		Return(&idempotency.Record{Fingerprint: key.Fingerprint, Result: &idempotency.Result{Status: 201, ID: rowID}}, nil)
	current := row()
	f.stored(current)

	res, err := f.svc.Create(context.Background(), tenantAdmin, key, "Civil")

	require.NoError(t, err)
	assert.True(t, res.Replayed)
	assert.Equal(t, current, res.Trade)
}

func TestCreateRepeatFailsWhenTheTradeCannotBeReadBack(t *testing.T) {
	f := newFix(t)
	f.transaction()
	f.keys.EXPECT().Find(gomock.Any(), tenant, key.Value).
		Return(&idempotency.Record{Fingerprint: key.Fingerprint, Result: &idempotency.Result{Status: 201, ID: rowID}}, nil)
	f.store.EXPECT().Get(gomock.Any(), tenant, rowID).Return(trade.Trade{}, errcode.New(errcode.ServiceUnavailable, ""))

	res, err := f.svc.Create(context.Background(), tenantAdmin, key, "Civil")

	assert.Equal(t, "SERVICE_UNAVAILABLE", codeOf(t, err))
	assert.Equal(t, Result{}, res, "no stale body and no replay mark")
}

func TestCreateRepeatedWhileTheFirstRunsMeetsItsNameAndThenReplaysItsKey(t *testing.T) {
	f := newFix(t)
	f.tx.EXPECT().RunInTx(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }).Times(2)
	gomock.InOrder(
		f.keys.EXPECT().Find(gomock.Any(), tenant, key.Value).Return(nil, nil),
		f.keys.EXPECT().Find(gomock.Any(), tenant, key.Value).
			Return(&idempotency.Record{Fingerprint: key.Fingerprint, Result: &idempotency.Result{Status: 201, ID: rowID}}, nil),
	)
	f.store.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(errcode.New(errcode.TradeNameTaken, ""))
	f.stored(row())

	res, err := f.svc.Create(context.Background(), tenantAdmin, key, "Civil")

	require.NoError(t, err)
	assert.True(t, res.Replayed)
}

func TestCreateWithNoKeyAnswersATakenNameAtOnce(t *testing.T) {
	f := newFix(t)
	f.transaction()
	f.store.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(errcode.New(errcode.TradeNameTaken, ""))

	_, err := f.svc.Create(context.Background(), tenantAdmin, nil, "Civil")

	assert.Equal(t, "TRADE_NAME_TAKEN", codeOf(t, err))
}

func TestCreateReturnsTheFailureOfAnyStepAndAReusedKey(t *testing.T) {
	steps := []string{"insert", "epoch", "audit", "key"}
	for i, name := range steps {
		t.Run(name, func(t *testing.T) {
			f := newFix(t)
			f.transaction()
			f.keys.EXPECT().Find(gomock.Any(), tenant, key.Value).Return(nil, nil)
			result := func(at int, err error) error {
				if at == i {
					return err
				}
				return nil
			}
			f.store.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(result(0, errBoom))
			if i > 0 {
				f.epoch.EXPECT().Current(gomock.Any()).Return(int64(7), result(1, errBoom))
			}
			if i > 1 {
				f.audit.EXPECT().Record(gomock.Any(), gomock.Any()).Return(result(2, errBoom))
			}
			if i > 2 {
				f.keys.EXPECT().InsertCompleted(gomock.Any(), tenant, key.Value, key.Fingerprint, gomock.Any()).Return(nil, errBoom)
			}

			_, err := f.svc.Create(context.Background(), tenantAdmin, key, "Civil")

			assert.ErrorIs(t, err, errBoom)
		})
	}

	f := newFix(t)
	f.transaction()
	f.keys.EXPECT().Find(gomock.Any(), tenant, key.Value).Return(&idempotency.Record{Fingerprint: "another"}, nil)
	_, err := f.svc.Create(context.Background(), tenantAdmin, key, "Civil")
	assert.Equal(t, "IDEMPOTENCY_KEY_REUSED", codeOf(t, err))
}

func TestUpdateRenamesTheTradeRaisesTheVersionAndWritesOneAuditEntry(t *testing.T) {
	f := newFix(t)
	f.stored(row())
	f.transaction()
	f.locked(row())
	var got trade.Trade
	f.updated(&got)
	f.recorded()

	res, err := f.svc.Update(context.Background(), tenantAdmin, rowID, 4, "Civil works")

	require.NoError(t, err)
	assert.Equal(t, []string{"begin", "update", "audit", "end"}, f.order)
	assert.Equal(t, row(func(t *trade.Trade) { t.Name = "Civil works"; t.RecordVersion = 5; t.UpdatedAt = stamp }), got)
	assert.Equal(t, got, res.Trade)
	require.Len(t, f.entries, 1)
	assert.Equal(t, "trade.renamed", f.entries[0].Action)
	assert.Equal(t, []string{rowID.String(), "7", "5"}, f.entries[0].KeyParts)
	assert.Equal(t, []string{"name"}, f.entries[0].Metadata["fields"])
	assert.Equal(t, map[string]string{"name": digest(`"Civil works"`)}, f.entries[0].Metadata["hashes"])
}

func TestAChangeOfCaseOnlyIsARename(t *testing.T) {
	f := newFix(t)
	f.stored(row())
	f.transaction()
	f.locked(row())
	f.updated(new(trade.Trade))
	f.recorded()

	_, err := f.svc.Update(context.Background(), tenantAdmin, rowID, 4, "CIVIL")

	require.NoError(t, err)
	assert.Equal(t, "trade.renamed", f.entries[0].Action)
}

func TestARetiredTradeCanBeRenamedAndStaysRetired(t *testing.T) {
	f := newFix(t)
	f.stored(row(retired))
	f.transaction()
	f.locked(row(retired))
	var got trade.Trade
	f.updated(&got)
	f.recorded()

	_, err := f.svc.Update(context.Background(), tenantAdmin, rowID, 4, "Highways")

	require.NoError(t, err)
	assert.True(t, got.Retired())
	assert.Equal(t, "trade.renamed", f.entries[0].Action)
}

func TestUpdateThatChangesNothingWritesNothing(t *testing.T) {
	f := newFix(t)
	f.stored(row())

	res, err := f.svc.Update(context.Background(), tenantAdmin, rowID, 4, "Civil")

	require.NoError(t, err)
	assert.Equal(t, row(), res.Trade, "the version does not move")
}

func TestRetireAndRestoreStampAndClearTheRetirement(t *testing.T) {
	f := newFix(t)
	f.stored(row())
	f.transaction()
	f.locked(row())
	var got trade.Trade
	f.updated(&got)
	f.recorded()

	res, err := f.svc.Retire(context.Background(), tenantAdmin, rowID, 4)

	require.NoError(t, err)
	require.NotNil(t, got.RetiredAt)
	assert.Equal(t, stamp, *got.RetiredAt)
	assert.Equal(t, int64(5), got.RecordVersion)
	assert.Equal(t, got, res.Trade)
	assert.Equal(t, "trade.retired", f.entries[0].Action)
	assert.Equal(t, []string{"retired_at"}, f.entries[0].Metadata["fields"])
	assert.Equal(t, map[string]string{"retired_at": digest(`"2030-05-06T07:08:09.123456Z"`)}, f.entries[0].Metadata["hashes"], "the name is not noted")

	f = newFix(t)
	f.stored(row(retired))
	f.transaction()
	f.locked(row(retired))
	f.updated(&got)
	f.recorded()

	_, err = f.svc.Restore(context.Background(), tenantAdmin, rowID, 4)

	require.NoError(t, err)
	assert.Nil(t, got.RetiredAt)
	assert.Equal(t, "trade.returned", f.entries[0].Action)
	assert.Equal(t, []string{"retired_at"}, f.entries[0].Metadata["fields"])
	assert.Equal(t, map[string]string{"retired_at": digest(`null`)}, f.entries[0].Metadata["hashes"])
}

func TestWriteRefusalsCheckTheVersionBeforeTheStateAndNameTheCurrentVersion(t *testing.T) {
	cases := []struct {
		name string
		call func(*Service, int64) error
		cur  trade.Trade
		code string
	}{
		{"retire a retired trade", func(s *Service, v int64) error {
			_, err := s.Retire(context.Background(), tenantAdmin, rowID, v)
			return err
		}, row(retired), "TRADE_RETIRED"},
		{"restore a trade in use", func(s *Service, v int64) error {
			_, err := s.Restore(context.Background(), tenantAdmin, rowID, v)
			return err
		}, row(), "TRADE_NOT_RETIRED"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFix(t)
			f.store.EXPECT().Get(gomock.Any(), tenant, rowID).Return(tc.cur, nil).Times(2)

			err := tc.call(f.svc, 3)
			e, ok := errcode.As(err)
			require.True(t, ok)
			assert.Equal(t, "OPTIMISTIC_LOCK_CONFLICT", e.Code.Name(), "a caller who is behind is told to read again, not that the state is wrong")
			assert.Equal(t, int64(4), e.Extensions["current_record_version"])

			assert.Equal(t, tc.code, codeOf(t, tc.call(f.svc, 4)))
		})
	}

	f := newFix(t)
	f.store.EXPECT().Get(gomock.Any(), tenant, rowID).Return(row(), nil)
	_, err := f.svc.Update(context.Background(), tenantAdmin, rowID, 2, "Civil")
	e, _ := errcode.As(err)
	assert.Equal(t, "OPTIMISTIC_LOCK_CONFLICT", e.Code.Name())
	assert.Equal(t, int64(4), e.Extensions["current_record_version"])
}

func TestAWriteRacingAnotherIsRefusedUnderTheLock(t *testing.T) {
	f := newFix(t)
	f.stored(row())
	f.transaction()
	f.locked(row(func(t *trade.Trade) { t.RecordVersion = 5 }))

	_, err := f.svc.Update(context.Background(), tenantAdmin, rowID, 4, "Civil works")

	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, "OPTIMISTIC_LOCK_CONFLICT", e.Code.Name())
	assert.Equal(t, int64(5), e.Extensions["current_record_version"])
}

func TestWriteReturnsTheFailureOfEachStepOfTheTransaction(t *testing.T) {
	steps := []string{"get", "lock", "update", "epoch", "audit"}
	for i, name := range steps {
		t.Run(name, func(t *testing.T) {
			f := newFix(t)
			fail := func(at int) error {
				if at == i {
					return errBoom
				}
				return nil
			}
			f.store.EXPECT().Get(gomock.Any(), tenant, rowID).Return(row(), fail(0))
			if i > 0 {
				f.transaction()
				f.store.EXPECT().Lock(gomock.Any(), tenant, rowID).Return(row(), fail(1))
			}
			if i > 1 {
				f.store.EXPECT().Update(gomock.Any(), gomock.Any()).Return(fail(2))
			}
			if i > 2 {
				f.epoch.EXPECT().Current(gomock.Any()).Return(int64(7), fail(3))
			}
			if i > 3 {
				f.audit.EXPECT().Record(gomock.Any(), gomock.Any()).Return(fail(4))
			}

			_, err := f.svc.Update(context.Background(), tenantAdmin, rowID, 4, "Civil works")

			assert.ErrorIs(t, err, errBoom)
		})
	}
}

func TestARenameWhileTheDatabaseIsUnavailableAnswersServiceUnavailable(t *testing.T) {
	down := errcode.New(errcode.ServiceUnavailable, "")
	cases := []struct {
		name string
		prep func(f *fix)
	}{
		{"the first read", func(f *fix) {
			f.store.EXPECT().Get(gomock.Any(), tenant, rowID).Return(trade.Trade{}, down)
		}},
		{"the lock", func(f *fix) {
			f.stored(row())
			f.transaction()
			f.store.EXPECT().Lock(gomock.Any(), tenant, rowID).Return(trade.Trade{}, down)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFix(t)
			tc.prep(f)

			_, err := f.svc.Update(context.Background(), tenantAdmin, rowID, 4, "Civil works")

			assert.Equal(t, "SERVICE_UNAVAILABLE", codeOf(t, err))
			assert.NotContains(t, f.order, "update")
			assert.Empty(t, f.entries)
		})
	}
}

func TestListPagesByNameWithoutTouchingTheCatalog(t *testing.T) {
	f := newFix(t)
	q := trade.ListQuery{Limit: 2}
	entries := []trade.Entry{
		{Trade: row(func(t *trade.Trade) { t.Name = "A" }), NameKey: "a"},
		{Trade: row(func(t *trade.Trade) { t.Name = "B" }), NameKey: "b"},
		{Trade: row(func(t *trade.Trade) { t.Name = "C" }), NameKey: "c"},
	}
	f.store.EXPECT().List(gomock.Any(), tenant, q).Return(entries, nil)

	page, err := f.svc.List(context.Background(), reviewer, q)

	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	assert.Equal(t, "B", page.Items[1].Name)
	require.NotNil(t, page.Next)
	assert.Equal(t, trade.Position{NameKey: "b", ID: rowID}, *page.Next)

	f.store.EXPECT().List(gomock.Any(), tenant, q).Return(entries[:1], nil)
	page, err = f.svc.List(context.Background(), reviewer, q)
	require.NoError(t, err)
	assert.Nil(t, page.Next)

	f.store.EXPECT().List(gomock.Any(), tenant, q).Return(nil, errBoom)
	_, err = f.svc.List(context.Background(), reviewer, q)
	assert.ErrorIs(t, err, errBoom)
}

func TestNewGivesEachTradeItsOwnId(t *testing.T) {
	s := New(Deps{})

	assert.NotEqual(t, s.newID(), s.newID())
}
