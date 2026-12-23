package records

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

type txKind struct{}

// transactions make both transaction kinds run their function with a marker of the kind in the context.
func (f *fix) transactions() {
	f.run.EXPECT().RunInTenantTx(gomock.Any(), tenant, gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ uuid.UUID, fn func(context.Context) error) error {
			return fn(context.WithValue(ctx, txKind{}, "closure"))
		}).AnyTimes()
	f.run.EXPECT().RunAsDeletion(gomock.Any(), tenant, gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ uuid.UUID, fn func(context.Context) error) error {
			return fn(context.WithValue(ctx, txKind{}, "deletion"))
		}).AnyTimes()
}

func inTx(kind string) gomock.Matcher {
	return gomock.Cond(func(ctx context.Context) bool { v, _ := ctx.Value(txKind{}).(string); return v == kind })
}

// closes makes the closure row new or already there.
func (f *fix) closes(fresh bool) *gomock.Call {
	return f.deletion.EXPECT().Close(inTx("closure"), tenant, start).Return(fresh, nil)
}

// empties makes every table answer that it holds nothing, in the order of the design.
func (f *fix) empties(first *gomock.Call) {
	calls := []any{first}
	for _, table := range port.DeletionOrder() {
		calls = append(calls, f.deletion.EXPECT().DeleteBatch(inTx("deletion"), tenant, table, 2).Return(0, nil))
	}
	gomock.InOrder(calls...)
}

func TestDeleteRecordsTheClosureAndItsAuditEntryThenEmptiesEachTableInOrder(t *testing.T) {
	f := newFix(t)
	f.transactions()
	closed := f.closes(true)
	f.audit.EXPECT().Record(inTx("closure"), port.AuditEntry{
		TenantID: tenant, Action: "tenant.records_deleted", System: true, TargetKind: "tenant", TargetID: tenant.String(),
		KeyParts: []string{tenant.String()}, OccurredAt: start,
	}).After(closed)
	f.empties(closed)

	require.NoError(t, f.svc.Delete(context.Background(), tenant))
}

func TestRedeleteRecordsTheClosureAgainWithItsAuditEntryWhenAuditLogHoldsNone(t *testing.T) {
	f := newFix(t)
	f.transactions()
	closed := f.closes(true)
	f.audit.EXPECT().Record(inTx("closure"), port.AuditEntry{
		TenantID: tenant, Action: "tenant.records_deleted", System: true, TargetKind: "tenant", TargetID: tenant.String(),
		KeyParts: []string{tenant.String()}, OccurredAt: start,
	}).After(closed)
	f.empties(closed)

	require.NoError(t, f.svc.Redelete(context.Background(), tenant, false))
}

func TestRedeleteWritesNoAuditEntryWhenAuditLogHoldsOne(t *testing.T) {
	f := newFix(t)
	f.transactions()
	f.audit.EXPECT().Record(gomock.Any(), gomock.Any()).Times(0)
	f.empties(f.closes(true))

	require.NoError(t, f.svc.Redelete(context.Background(), tenant, true))
}

func TestRedeleteAnswersTheFailureOfItsClosure(t *testing.T) {
	f := newFix(t)
	f.transactions()
	f.deletion.EXPECT().Close(gomock.Any(), tenant, start).Return(false, errKeyService)

	assert.ErrorIs(t, f.svc.Redelete(context.Background(), tenant, true), errKeyService)
}

func TestDeleteOfAClosedTenantWritesNoSecondEntryAndResumes(t *testing.T) {
	f := newFix(t)
	f.transactions()
	f.empties(f.closes(false))

	require.NoError(t, f.svc.Delete(context.Background(), tenant))
}

func TestDeleteTakesBatchesOfATableUntilOneComesShort(t *testing.T) {
	f := newFix(t)
	f.transactions()
	f.closes(false)
	f.audit.EXPECT().Record(gomock.Any(), gomock.Any()).Times(0)
	first := f.deletion.EXPECT().DeleteBatch(inTx("deletion"), tenant, port.TableLibraryVersions, 2).Return(2, nil)
	second := f.deletion.EXPECT().DeleteBatch(inTx("deletion"), tenant, port.TableLibraryVersions, 2).Return(2, nil).After(first)
	third := f.deletion.EXPECT().DeleteBatch(inTx("deletion"), tenant, port.TableLibraryVersions, 2).Return(1, nil).After(second)
	for _, table := range port.DeletionOrder()[1:] {
		f.deletion.EXPECT().DeleteBatch(inTx("deletion"), tenant, table, 2).Return(0, nil).After(third)
	}

	require.NoError(t, f.svc.Delete(context.Background(), tenant))
}

func TestDeleteStopsTakingBatchesWhenItsBudgetIsSpentAndAnswersUnavailable(t *testing.T) {
	f := newFix(t)
	f.transactions()
	f.closes(false)
	batches := 0
	f.deletion.EXPECT().DeleteBatch(gomock.Any(), tenant, port.TableLibraryVersions, 2).DoAndReturn(
		func(context.Context, uuid.UUID, string, int) (int, error) {
			batches++
			f.clock.advance(5 * time.Second)
			return 2, nil
		}).Times(2)

	err := f.svc.Delete(context.Background(), tenant)

	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.ServiceUnavailable.Name(), e.Code.Name())
	assert.Equal(t, 2, batches, "the third batch is not taken once 8 s have passed")
}

// cutOff is a batch that runs until its context ends, as a statement held by a lock does.
func cutOff(t *testing.T, started func()) func(context.Context, uuid.UUID, string, int) (int, error) {
	return func(ctx context.Context, _ uuid.UUID, _ string, _ int) (int, error) {
		started()
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(10 * time.Second):
			t.Error("the context of the batch does not end")
			return 0, nil
		}
	}
}

func TestDeleteCutsOffABatchThatOutlivesTheBudgetAndAnswersUnavailable(t *testing.T) {
	f := newFix(t)
	f.svc.d.Budget = 10 * time.Millisecond
	f.transactions()
	f.closes(false)
	f.deletion.EXPECT().DeleteBatch(inTx("deletion"), tenant, port.TableLibraryVersions, 2).DoAndReturn(cutOff(t, func() {}))

	err := f.svc.Delete(context.Background(), tenant)

	e, ok := errcode.As(err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, errcode.ServiceUnavailable.Name(), e.Code.Name())
	assert.Equal(t, time.Second, e.RetryAfter)
}

func TestDeleteOfACallerThatGaveUpAnswersItsError(t *testing.T) {
	f := newFix(t)
	f.transactions()
	f.closes(false)
	ctx, cancel := context.WithCancel(context.Background())
	f.deletion.EXPECT().DeleteBatch(inTx("deletion"), tenant, port.TableLibraryVersions, 2).DoAndReturn(cutOff(t, cancel))

	err := f.svc.Delete(ctx, tenant)

	assert.ErrorIs(t, err, context.Canceled)
}

func TestDeleteAnswersTheFailureOfEachStep(t *testing.T) {
	for name, arrange := range map[string]func(*fix){
		"closure": func(f *fix) {
			f.deletion.EXPECT().Close(gomock.Any(), tenant, start).Return(false, errKeyService)
		},
		"audit": func(f *fix) {
			f.closes(true)
			f.audit.EXPECT().Record(gomock.Any(), gomock.Any()).Return(errKeyService)
		},
		"batch": func(f *fix) {
			f.closes(false)
			f.deletion.EXPECT().DeleteBatch(gomock.Any(), tenant, port.TableLibraryVersions, 2).Return(0, errKeyService)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFix(t)
			f.transactions()
			arrange(f)

			assert.ErrorIs(t, f.svc.Delete(context.Background(), tenant), errKeyService)
		})
	}
}
