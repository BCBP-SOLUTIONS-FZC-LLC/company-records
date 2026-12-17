package http

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
)

type Route struct {
	Method    string
	Path      string
	Handlers  []gin.HandlerFunc
	FreshAuth bool
	// Callers are the mesh principals an internal route admits (LLD §6.3).
	Callers []string
}

type Routes struct {
	User     []Route
	Internal []Route
}

type chainFunc func(Route) []gin.HandlerFunc

var ginParam = regexp.MustCompile(`/:([A-Za-z_]+)`)

// specOp maps a gin path to its OpenAPI operation. A custom method such as clients:match is written with an escaped
// colon in gin: `clients\:match`.
func specOp(method, ginPath string) string {
	return method + " " + strings.ReplaceAll(ginParam.ReplaceAllString(ginPath, "/{$1}"), `\:`, ":")
}

func register(g gin.IRoutes, ops map[string]bool, routes []Route, chain chainFunc) error {
	for _, r := range routes {
		op := specOp(r.Method, groupPath(g, r.Path))
		if !ops[op] {
			return fmt.Errorf("route %s is not an operation of api/openapi.yaml", op)
		}
		g.Handle(r.Method, r.Path, chain(r)...)
	}
	return nil
}

func groupPath(g gin.IRoutes, rel string) string {
	if rg, ok := g.(*gin.RouterGroup); ok {
		return joinPath(rg.BasePath(), rel)
	}
	return rel
}

func joinPath(base, rel string) string {
	switch {
	case rel == "":
		return base
	case base == "" || base == "/":
		return rel
	case base[len(base)-1] == '/' && rel[0] == '/':
		return base + rel[1:]
	default:
		return base + rel
	}
}

// Join puts several route lists together.
func Join(lists ...Routes) Routes {
	var out Routes
	for _, l := range lists {
		out.User = append(out.User, l.User...)
		out.Internal = append(out.Internal, l.Internal...)
	}
	return out
}

// SpecOperation is the OpenAPI operation of a route under a prefix, as "GET /api/v1/clients/{client_id}".
func SpecOperation(prefix string, r Route) string {
	return specOp(r.Method, joinPath(prefix, r.Path))
}

// BuiltRoutes is the route table the server registers. A route group is added here when it is built, and its
// operations leave NotBuilt in the same change.
func BuiltRoutes() Routes { return Routes{} }

// NotBuilt lists the operations of api/openapi.yaml that no route serves yet. The list only shrinks: the parity test
// fails for an operation that is neither routed nor listed, and for one that is both.
var NotBuilt = []string{
	"GET /api/v1/clients",
	"POST /api/v1/clients",
	"GET /api/v1/clients/{client_id}",
	"PATCH /api/v1/clients/{client_id}",
	"POST /api/v1/clients/{client_id}/archive",
	"POST /api/v1/clients/{client_id}/restore",
	"GET /api/v1/vendors",
	"POST /api/v1/vendors",
	"GET /api/v1/vendors/{vendor_id}",
	"PATCH /api/v1/vendors/{vendor_id}",
	"POST /api/v1/vendors/{vendor_id}/archive",
	"POST /api/v1/vendors/{vendor_id}/restore",
	"GET /api/v1/trades",
	"POST /api/v1/trades",
	"PATCH /api/v1/trades/{trade_id}",
	"POST /api/v1/trades/{trade_id}/retire",
	"POST /api/v1/trades/{trade_id}/restore",
	"GET /api/v1/library/items",
	"POST /api/v1/library/items",
	"GET /api/v1/library/items/{item_id}",
	"GET /api/v1/library/items/{item_id}/versions",
	"POST /api/v1/library/items/{item_id}/versions",
	"POST /api/v1/library/items/{item_id}/retire",
	"POST /api/v1/library/items/{item_id}/restore",
	"GET /api/v1/work-lists/library-expiry",
	"POST /api/v1/privacy/contact-erasures",
	"POST /api/v1/privacy/contact-access-requests",
	"POST /api/v1/internal/tenants/{tenant_id}/library/items",
	"POST /api/v1/internal/tenants/{tenant_id}/clients:match",
	"GET /api/v1/internal/tenants/{tenant_id}/records",
	"DELETE /api/v1/internal/tenants/{tenant_id}/records",
}
