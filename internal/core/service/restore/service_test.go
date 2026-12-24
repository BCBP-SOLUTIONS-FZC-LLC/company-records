package restore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port/mocks"
)

var (
	point = time.Date(2030, 5, 6, 7, 8, 9, 123456789, time.UTC)
	t1    = uuid.MustParse("00000000-0000-7000-8000-0000000000a1")
	t2    = uuid.MustParse("00000000-0000-7000-8000-0000000000a2")
	t3    = uuid.MustParse("00000000-0000-7000-8000-0000000000a3")

	bothTypes = []string{EntryContactErasure, EntryRecordsDeleted}
	errDown   = errors.New("down")
)

type deletion struct {
	tenant    uuid.UUID
	auditHeld bool
}

type erasure struct {
	tenant uuid.UUID
	hashes []string
}

// recorder is the deleter and the eraser of the fixture. Each call answers the next error of its list, or none.
type recorder struct {
	deletions   []deletion
	erasures    []erasure
	deleteErrs  []error
	reapplyErrs []error
	changed     int
	// partial is what a call that fails still changed.
	partial int
}

func (r *recorder) Redelete(_ context.Context, tenantID uuid.UUID, auditHeld bool) error {
	r.deletions = append(r.deletions, deletion{tenantID, auditHeld})
	if len(r.deleteErrs) == 0 {
		return nil
	}
	err := r.deleteErrs[0]
	r.deleteErrs = r.deleteErrs[1:]
	return err
}

func (r *recorder) Reapply(_ context.Context, tenantID uuid.UUID, hashes []string) (int, error) {
	r.erasures = append(r.erasures, erasure{tenantID, hashes})
	if len(r.reapplyErrs) == 0 {
		return r.changed, nil
	}
	err := r.reapplyErrs[0]
	r.reapplyErrs = r.reapplyErrs[1:]
	if err == nil {
		return r.changed, nil
	}
	return r.partial, err
}

type fix struct {
	t        *testing.T
	tenants  *mocks.MockTenantDirectory
	register *mocks.MockDestructionRegister
	audit    *mocks.MockAuditLog
	run      *mocks.MockTransactor
	rec      *recorder
	svc      *Service
	closed   map[uuid.UUID]bool
	closeErr error
}

func newFix(t *testing.T, page int) *fix {
	t.Helper()
	ctrl := gomock.NewController(t)
	f := &fix{
		t: t, tenants: mocks.NewMockTenantDirectory(ctrl), register: mocks.NewMockDestructionRegister(ctrl),
		audit: mocks.NewMockAuditLog(ctrl), run: mocks.NewMockTransactor(ctrl), rec: &recorder{changed: 1}, closed: map[uuid.UUID]bool{},
	}
	f.svc = New(Deps{
		Tenants: f.tenants, Register: f.register, Audit: f.audit, Run: f.run, Deleter: f.rec, Eraser: f.rec, Point: point, TenantPage: page,
	})
	f.run.EXPECT().RunInTenantTx(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ uuid.UUID, fn func(context.Context) error) error { return fn(ctx) }).AnyTimes()
	f.tenants.EXPECT().Closed(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id uuid.UUID) (bool, error) {
		if id == t1 {
			return f.closed[id], f.closeErr
		}
		return f.closed[id], nil
	}).AnyTimes()
	return f
}

// holds makes the database list these tenants in one page.
func (f *fix) holds(ids ...uuid.UUID) {
	f.tenants.EXPECT().Tenants(gomock.Any(), nil, f.svc.d.TenantPage).Return(ids, nil)
}

// lists makes the register list these tenants.
func (f *fix) lists(ids ...uuid.UUID) {
	f.register.EXPECT().DepartedTenants(gomock.Any(), point).Return(ids, nil)
}

// entries makes Audit Log answer these entries for the tenant, oldest first.
func (f *fix) entries(id uuid.UUID, es ...port.AuditEvent) *gomock.Call {
	return f.audit.EXPECT().TenantEntries(gomock.Any(), id, point.Add(-time.Hour), bothTypes).Return(es, nil)
}

func erased(hashes ...string) port.AuditEvent {
	raw, _ := json.Marshal(map[string]any{"basis": "dsr", "contact_hashes": hashes})
	return port.AuditEvent{ID: uuid.NewString(), EntryType: EntryContactErasure, Metadata: raw}
}

func deleted() port.AuditEvent {
	return port.AuditEvent{ID: uuid.NewString(), OccurredAt: point, EntryType: EntryRecordsDeleted, Metadata: json.RawMessage(`{}`)}
}

func TestRunGoesOnPastADamagedRecordToTheLaterErasuresAndFailsTheTenant(t *testing.T) {
	damaged := errcode.Wrap(errcode.EncryptionUnavailable, "", port.ErrDamagedValue)
	for name, tc := range map[string]struct {
		err    error
		calls  int
		erased int
	}{
		"a damaged record":   {damaged, 2, 3},
		"the key store down": {errDown, 1, 2},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFix(t, 0)
			f.rec.reapplyErrs, f.rec.partial = []error{tc.err}, 2
			f.lists()
			f.holds(t1)
			f.entries(t1, erased("v1:a"), erased("v1:b"))

			res, err := f.svc.Run(context.Background())

			require.NoError(t, err)
			assert.Len(t, f.rec.erasures, tc.calls)
			assert.Equal(t, tc.erased, res.Erased)
			require.Len(t, res.Failures, 1)
			assert.ErrorIs(t, res.Failures[0].Err, tc.err)
		})
	}
}

func TestRunReadsErasuresFromAnHourBeforeThePointAndDeletionsFromThePoint(t *testing.T) {
	f := newFix(t, 0)
	f.lists()
	f.holds(t1)
	inFlight := erased("v1:a")
	inFlight.OccurredAt = point.Add(-30 * time.Minute)
	earlier := deleted()
	earlier.OccurredAt = point.Add(-time.Nanosecond)
	f.entries(t1, inFlight, earlier)

	res, err := f.svc.Run(context.Background())

	require.NoError(t, err)
	assert.Empty(t, f.rec.deletions, "a deletion before the point is in the restored database already")
	assert.Equal(t, []erasure{{t1, []string{"v1:a"}}}, f.rec.erasures)
	assert.Equal(t, Result{Checked: 1, Erased: 1}, res)
}

func TestRunDeletesATenantTheRegisterListsAndWritesItsAuditEntry(t *testing.T) {
	f := newFix(t, 0)
	f.lists(t1)
	f.holds(t1)
	f.entries(t1, erased("v1:a"))

	res, err := f.svc.Run(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []deletion{{t1, false}}, f.rec.deletions)
	assert.Empty(t, f.rec.erasures, "a tenant that left has nothing to re-erase")
	assert.Equal(t, Result{Checked: 1, Deleted: 1}, res)
}

func TestRunDeletesATenantWhoseDeletionEntryAuditLogHoldsAndWritesNoSecondEntry(t *testing.T) {
	f := newFix(t, 0)
	f.lists()
	f.holds(t1)
	f.entries(t1, erased("v1:a"), deleted())

	res, err := f.svc.Run(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []deletion{{t1, true}}, f.rec.deletions)
	assert.Equal(t, 1, res.Deleted)
}

func TestRunDoesNotWriteASecondDeletionEntryForARegisterTenantAuditLogAlreadyHolds(t *testing.T) {
	f := newFix(t, 0)
	f.lists(t1)
	f.holds(t1)
	f.entries(t1, deleted())

	_, err := f.svc.Run(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []deletion{{t1, true}}, f.rec.deletions)
}

func TestRunReappliesEachErasureOfATenantThatStaysInTheOrderRecorded(t *testing.T) {
	f := newFix(t, 0)
	f.rec.changed = 2
	f.lists()
	f.holds(t1)
	// An entry of another type between the two is not an erasure.
	other := port.AuditEvent{ID: uuid.NewString(), EntryType: "company_records.privacy.contact_access", Metadata: json.RawMessage(`{"contact_hashes":["v1:c"]}`)}
	f.entries(t1, erased("v1:a", "v2:a"), other, erased("v2:b"))

	res, err := f.svc.Run(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []erasure{{t1, []string{"v1:a", "v2:a"}}, {t1, []string{"v2:b"}}}, f.rec.erasures)
	assert.Empty(t, f.rec.deletions)
	assert.Equal(t, Result{Checked: 1, Erased: 4}, res)
}

func TestRunReappliesTheHashesOnceForTheSeveralPartsOfOneRequest(t *testing.T) {
	f := newFix(t, 0)
	f.lists()
	f.holds(t1)
	f.entries(t1, erased("v1:a", "v2:a"), erased("v1:a", "v2:a"), erased("v2:b"), erased("v1:a", "v2:a"))

	_, err := f.svc.Run(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []erasure{{t1, []string{"v1:a", "v2:a"}}, {t1, []string{"v2:b"}}}, f.rec.erasures)
}

func TestRunLeavesAClosedTenantAloneWhetherOrNotItHasErasures(t *testing.T) {
	f := newFix(t, 0)
	f.closed[t1] = true
	f.lists()
	f.holds(t1)
	f.entries(t1, erased("v1:a"))

	res, err := f.svc.Run(context.Background())

	require.NoError(t, err)
	assert.Empty(t, f.rec.erasures)
	assert.Empty(t, f.rec.deletions)
	assert.Equal(t, Result{Checked: 1, Skipped: 1}, res)
}

func TestRunChecksTheRegisterTenantsAndTheDatabaseTenantsEachOnce(t *testing.T) {
	f := newFix(t, 0)
	f.lists(t1, t3)
	f.holds(t1, t2)
	f.entries(t1)
	f.entries(t2)
	f.entries(t3)

	res, err := f.svc.Run(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []deletion{{t1, false}, {t3, false}}, f.rec.deletions, "t3 is in the register only: its closure is recorded all the same")
	assert.Equal(t, Result{Checked: 3, Deleted: 2}, res)
}

func TestRunReadsTheDatabaseTenantsPageByPage(t *testing.T) {
	f := newFix(t, 2)
	f.lists()
	gomock.InOrder(
		f.tenants.EXPECT().Tenants(gomock.Any(), nil, 2).Return([]uuid.UUID{t1, t2}, nil),
		f.tenants.EXPECT().Tenants(gomock.Any(), &t2, 2).Return([]uuid.UUID{t3}, nil),
	)
	f.entries(t1)
	f.entries(t2)
	f.entries(t3)

	res, err := f.svc.Run(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 3, res.Checked)
}

func TestRunGoesOnToTheNextTenantWhenOneFailsAndNamesIt(t *testing.T) {
	for name, arrange := range map[string]func(*fix){
		"audit log read": func(f *fix) {
			f.audit.EXPECT().TenantEntries(gomock.Any(), t1, point.Add(-time.Hour), bothTypes).Return(nil, errDown)
		},
		"deletion": func(f *fix) {
			f.entries(t1)
			f.rec.deleteErrs = []error{errDown}
		},
		"erasure": func(f *fix) {
			f.entries(t1, erased("v1:a"))
			f.rec.reapplyErrs = []error{errDown}
		},
		"closure read": func(f *fix) {
			f.entries(t1)
			f.closeErr = errDown
		},
		"erasure entry": func(f *fix) {
			f.entries(t1, port.AuditEvent{ID: "x", EntryType: EntryContactErasure, Metadata: json.RawMessage(`{"contact_hashes":`)})
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFix(t, 0)
			f.lists(map[bool][]uuid.UUID{true: {t1}, false: nil}[name == "deletion"]...)
			f.holds(t1, t2)
			arrange(f)
			f.entries(t2, erased("v1:b"))

			res, err := f.svc.Run(context.Background())

			require.NoError(t, err)
			require.Len(t, res.Failures, 1)
			assert.Equal(t, t1, res.Failures[0].TenantID)
			assert.Contains(t, res.Err().Error(), t1.String())
			assert.Equal(t, 2, res.Checked)
			assert.Equal(t, erasure{t2, []string{"v1:b"}}, f.rec.erasures[len(f.rec.erasures)-1], "the next tenant was repaired")
		})
	}
}

func TestRunStopsAtAnErasureEntryItCannotReadBeforeItReappliesAnyLaterOne(t *testing.T) {
	f := newFix(t, 0)
	f.lists()
	f.holds(t1)
	f.entries(t1, port.AuditEvent{ID: "x", EntryType: EntryContactErasure, Metadata: json.RawMessage(`[]`)}, erased("v1:a"))

	res, err := f.svc.Run(context.Background())

	require.NoError(t, err)
	assert.Len(t, res.Failures, 1)
	assert.Empty(t, f.rec.erasures)
}

func TestRunRepeatsADeletionThatRanOutOfBudgetUpToThreeTimes(t *testing.T) {
	unavailable := errcode.New(errcode.ServiceUnavailable, "Rows of the tenant remain.")
	t.Run("then finishes", func(t *testing.T) {
		f := newFix(t, 0)
		f.rec.deleteErrs = []error{unavailable, unavailable}
		f.lists(t1)
		f.holds(t1)
		f.entries(t1)

		res, err := f.svc.Run(context.Background())

		require.NoError(t, err)
		assert.Len(t, f.rec.deletions, 3)
		assert.Equal(t, 1, res.Deleted)
		assert.Empty(t, res.Failures)
	})
	t.Run("then gives up", func(t *testing.T) {
		f := newFix(t, 0)
		f.rec.deleteErrs = []error{unavailable, unavailable, unavailable, unavailable}
		f.lists(t1)
		f.holds(t1)
		f.entries(t1)

		res, err := f.svc.Run(context.Background())

		require.NoError(t, err)
		assert.Len(t, f.rec.deletions, 3)
		assert.Len(t, res.Failures, 1)
		assert.Zero(t, res.Deleted)
	})
}

func TestRunEndsWhenTheRegisterOrTheTenantListCannotBeRead(t *testing.T) {
	t.Run("register", func(t *testing.T) {
		f := newFix(t, 0)
		f.register.EXPECT().DepartedTenants(gomock.Any(), point).Return(nil, errDown)

		_, err := f.svc.Run(context.Background())

		require.ErrorIs(t, err, errDown)
		assert.Contains(t, err.Error(), "destruction register")
	})
	t.Run("tenants", func(t *testing.T) {
		f := newFix(t, 0)
		f.lists()
		f.tenants.EXPECT().Tenants(gomock.Any(), nil, DefaultTenantPage).Return(nil, errDown)

		_, err := f.svc.Run(context.Background())

		require.ErrorIs(t, err, errDown)
		assert.Contains(t, err.Error(), "tenants")
	})
}

func TestRunEndsWhenItsContextIsCancelled(t *testing.T) {
	f := newFix(t, 0)
	ctx, cancel := context.WithCancel(context.Background())
	f.lists()
	f.holds(t1, t2)
	f.audit.EXPECT().TenantEntries(gomock.Any(), t1, point.Add(-time.Hour), bothTypes).DoAndReturn(
		func(context.Context, uuid.UUID, time.Time, []string) ([]port.AuditEvent, error) {
			cancel()
			return nil, context.Canceled
		})

	res, err := f.svc.Run(ctx)

	require.ErrorIs(t, err, context.Canceled)
	assert.Contains(t, err.Error(), "run stopped")
	assert.Empty(t, res.Failures, "a cancelled run is not a tenant's failure")
}

func TestResultErrJoinsEveryFailureAndIsNilWithNone(t *testing.T) {
	assert.NoError(t, Result{}.Err())

	err := Result{Failures: []Failure{{t1, errDown}, {t2, fmt.Errorf("again: %w", errDown)}}}.Err()

	require.ErrorIs(t, err, errDown)
	assert.Contains(t, err.Error(), t1.String())
	assert.Contains(t, err.Error(), t2.String())
}
