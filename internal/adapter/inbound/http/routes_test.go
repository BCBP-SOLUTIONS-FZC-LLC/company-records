package http

import (
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apispec "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/api"
)

func TestSpecOperationNamesTheOpenAPIOperation(t *testing.T) {
	assert.Equal(t, "GET /api/v1/clients/{client_id}", specOp("GET", "/api/v1/clients/:client_id"))
	assert.Equal(t, "POST /api/v1/internal/tenants/{tenant_id}/clients:match", specOp("POST", `/api/v1/internal/tenants/:tenant_id/clients\:match`))
	assert.Equal(t, "GET /api/v1/clients", SpecOperation(UserPrefix, Route{Method: "GET", Path: "/clients"}))
}

func TestJoinPath(t *testing.T) {
	assert.Equal(t, "/a", joinPath("/a", ""))
	assert.Equal(t, "/b", joinPath("", "/b"))
	assert.Equal(t, "/b", joinPath("/", "/b"))
	assert.Equal(t, "/a/b", joinPath("/a/", "/b"))
	assert.Equal(t, "/a/b", joinPath("/a", "/b"))
}

func TestJoinPutsRouteListsTogether(t *testing.T) {
	a := Routes{User: []Route{{Path: "/a"}}}
	b := Routes{User: []Route{{Path: "/b"}}, Internal: []Route{{Path: "/c"}}}

	out := Join(a, b)

	assert.Len(t, out.User, 2)
	assert.Len(t, out.Internal, 1)
}

func TestRegisterRefusesARouteOutsideTheSpec(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	chain := func(rt Route) []gin.HandlerFunc { return rt.Handlers }
	ops := map[string]bool{"GET /api/v1/clients": true}

	ok := Route{Method: "GET", Path: "/clients", Handlers: []gin.HandlerFunc{func(*gin.Context) {}}}
	assert.NoError(t, register(r.Group("/api/v1"), ops, []Route{ok}, chain))
	err := register(r.Group("/api/v1"), ops, []Route{{Method: "GET", Path: "/nowhere"}}, chain)
	assert.ErrorContains(t, err, "GET /api/v1/nowhere")
}

func TestEveryOperationIsRoutedOrNotBuiltYet(t *testing.T) {
	ops, err := apispec.Operations()
	require.NoError(t, err)

	routed := map[string]bool{}
	built := BuiltRoutes(Services{Clients: &fakeClients{}, Trades: &fakeTrades{}, Vendors: &fakeVendors{}})
	for _, r := range built.User {
		routed[SpecOperation(UserPrefix, r)] = true
	}
	for _, r := range built.Internal {
		routed[SpecOperation(InternalPrefix, r)] = true
	}
	pending := map[string]bool{}
	for _, op := range NotBuilt {
		assert.False(t, pending[op], "%s is listed twice", op)
		pending[op] = true
	}

	for op := range ops {
		assert.True(t, routed[op] != pending[op], "%s must be routed or listed as not built, not both and not neither", op)
	}
	for op := range routed {
		assert.Contains(t, ops, op, "a route outside api/openapi.yaml")
	}
	for op := range pending {
		assert.Contains(t, ops, op, "a not-built entry outside api/openapi.yaml")
	}
}
