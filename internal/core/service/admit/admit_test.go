package admit

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/access"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port/mocks"
)

var tenant = uuid.MustParse("00000000-0000-7000-8000-0000000000a1")

func yes(identity.Identity) bool                                 { return true }
func no(identity.Identity) bool                                  { return false }
func byDept(access.SystemDepartments, identity.Identity) bool    { return true }
func notByDept(access.SystemDepartments, identity.Identity) bool { return false }

func TestARoleThatDecidesNeedsNoDepartmentRead(t *testing.T) {
	depts := mocks.NewMockDepartments(gomock.NewController(t))

	ok, err := Decide(context.Background(), depts, identity.Identity{TenantID: tenant}, yes, notByDept)

	require.NoError(t, err)
	assert.True(t, ok)
}

func TestARoleThatDoesNotDecideAsksTheCatalog(t *testing.T) {
	for name, tc := range map[string]struct {
		byRole func(identity.Identity) bool
		by     func(access.SystemDepartments, identity.Identity) bool
		want   bool
	}{
		"role no, department yes": {no, byDept, true},
		"role no, department no":  {no, notByDept, false},
		"no role rule":            {nil, byDept, true},
	} {
		t.Run(name, func(t *testing.T) {
			depts := mocks.NewMockDepartments(gomock.NewController(t))
			depts.EXPECT().Resolve(gomock.Any(), tenant).Return(access.SystemDepartments{}, nil)

			ok, err := Decide(context.Background(), depts, identity.Identity{TenantID: tenant}, tc.byRole, tc.by)

			require.NoError(t, err)
			assert.Equal(t, tc.want, ok)
		})
	}
}

func TestACatalogFailureIsTheAnswer(t *testing.T) {
	boom := errors.New("catalog down")
	depts := mocks.NewMockDepartments(gomock.NewController(t))
	depts.EXPECT().Resolve(gomock.Any(), tenant).Return(access.SystemDepartments{}, boom)

	ok, err := Decide(context.Background(), depts, identity.Identity{TenantID: tenant}, no, byDept)

	assert.ErrorIs(t, err, boom)
	assert.False(t, ok)
}
