package http

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

type countingMetrics struct {
	port.NopMetrics
	events []string
}

func (m *countingMetrics) SecurityEvent(e string) { m.events = append(m.events, e) }

var fixedNow = time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)

func testRoutes() Routes {
	ok := func(c *gin.Context) { c.Status(http.StatusNoContent) }
	invalid := func(c *gin.Context) { AbortWithError(c, Validation("address", "is not an email address")) }
	return Routes{
		User: []Route{
			{Method: "GET", Path: "/clients", Handlers: []gin.HandlerFunc{ok}},
			{Method: "POST", Path: "/clients", Handlers: []gin.HandlerFunc{invalid}},
			{Method: "POST", Path: "/privacy/contact-erasures", FreshAuth: true, Handlers: []gin.HandlerFunc{ok}},
		},
		Internal: []Route{
			{Method: "GET", Path: "/tenants/:tenant_id/records", Callers: []string{"cluster.local/ns/tender-app/sa/tender-service"}, Handlers: []gin.HandlerFunc{ok}},
			{Method: "POST", Path: `/tenants/:tenant_id/clients\:match`, Callers: []string{"cluster.local/ns/tender-app/sa/tender-service"}, Handlers: []gin.HandlerFunc{invalid}},
		},
	}
}

func newTestRouter(t *testing.T, db Pinger, m port.Metrics) *gin.Engine {
	t.Helper()
	r, err := NewRouter(Config{
		Gin:             gincommon.Config{ServiceName: "company-records", Domain: "tender_management", Environment: "dev"},
		AppEnv:          "dev",
		RequestDeadline: 30 * time.Second,
		DB:              db,
		Routes:          testRoutes(),
		FreshAuthMaxAge: 15 * time.Minute,
		Now:             func() time.Time { return fixedNow },
		Metrics:         m,
	})
	require.NoError(t, err)
	return r
}

func send(r http.Handler, method, path string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func userHeaders() map[string]string {
	return map[string]string{headerTenantID: uuid.NewString(), headerUserID: uuid.NewString()}
}

func TestProbesNeedNoIdentityAndHealthzChecksNothing(t *testing.T) {
	r := newTestRouter(t, downPing(), nil)

	assert.Equal(t, http.StatusOK, send(r, "GET", "/healthz", nil).Code, "healthz never asks the database")
	assert.Equal(t, http.StatusOK, send(r, "HEAD", "/healthz", nil).Code)
	assert.Equal(t, http.StatusServiceUnavailable, send(r, "GET", "/readyz", nil).Code)
	assert.Equal(t, http.StatusServiceUnavailable, send(r, "HEAD", "/readyz", nil).Code)
	assert.Equal(t, http.StatusOK, send(newTestRouter(t, okPing(), nil), "GET", "/readyz", nil).Code)
}

func TestUserRoutesNeedAnIdentity(t *testing.T) {
	r := newTestRouter(t, okPing(), nil)

	assert.Equal(t, http.StatusUnauthorized, send(r, "GET", "/api/v1/clients", nil).Code)
	assert.Equal(t, http.StatusNoContent, send(r, "GET", "/api/v1/clients", userHeaders()).Code)
}

func TestFreshAuthenticationRoutesRefuseAnOldLogin(t *testing.T) {
	m := &countingMetrics{}
	r := newTestRouter(t, okPing(), m)
	h := userHeaders()

	assert.Equal(t, http.StatusUnauthorized, send(r, "POST", "/api/v1/privacy/contact-erasures", h).Code)
	assert.Equal(t, []string{"fresh_auth_refused"}, m.events)

	h[headerAuthTime] = fixedNow.Add(-time.Minute).Format(time.RFC3339)
	assert.Equal(t, http.StatusNoContent, send(r, "POST", "/api/v1/privacy/contact-erasures", h).Code)
}

func TestInternalRoutesAdmitOnlyTheirCaller(t *testing.T) {
	m := &countingMetrics{}
	r := newTestRouter(t, okPing(), m)
	tenant := uuid.NewString()
	path := "/api/v1/internal/tenants/" + tenant + "/records"
	h := map[string]string{
		headerTenantID: tenant, headerUserID: "iam-system", headerTenantRoles: "iam-system",
		headerClientCert: "URI=spiffe://cluster.local/ns/tender-app/sa/tender-service",
	}

	assert.Equal(t, http.StatusNoContent, send(r, "GET", path, h).Code)

	h[headerClientCert] = "URI=spiffe://cluster.local/ns/other/sa/other"
	assert.Equal(t, http.StatusForbidden, send(r, "GET", path, h).Code)

	h[headerClientCert] = "URI=spiffe://cluster.local/ns/tender-app/sa/tender-service"
	other := "/api/v1/internal/tenants/" + uuid.NewString() + "/records"
	assert.Equal(t, http.StatusForbidden, send(r, "GET", other, h).Code)

	assert.Equal(t, []string{"caller_not_admitted", "tenancy_violation"}, m.events)
}

func TestAValidationFailureAnswers422OnAMeshRouteAnd400OnAUserRoute(t *testing.T) {
	r := newTestRouter(t, okPing(), nil)
	tenant := uuid.NewString()
	mesh := map[string]string{
		headerTenantID: tenant, headerUserID: "iam-system", headerTenantRoles: "iam-system",
		headerClientCert: "URI=spiffe://cluster.local/ns/tender-app/sa/tender-service",
	}

	w := send(r, "POST", "/api/v1/internal/tenants/"+tenant+"/clients:match", mesh)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	assert.Contains(t, w.Body.String(), `"errorCode":"VALIDATION_FAILED"`)
	assert.Contains(t, w.Body.String(), `"status":422`)

	w = send(r, "POST", "/api/v1/clients", userHeaders())
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), `"errorCode":"VALIDATION_FAILED"`)
}

func TestUnknownRouteAndMethodAreProblems(t *testing.T) {
	r := newTestRouter(t, okPing(), nil)

	assert.Equal(t, http.StatusNotFound, send(r, "GET", "/nowhere", nil).Code)
	assert.Equal(t, http.StatusMethodNotAllowed, send(r, "DELETE", "/api/v1/clients", userHeaders()).Code)
}

func TestNewRouterRefusesARouteOutsideTheSpec(t *testing.T) {
	_, err := NewRouter(Config{
		Gin: gincommon.Config{ServiceName: "company-records", Domain: "tender_management", Environment: "dev"},
		DB:  okPing(),
		Routes: Routes{User: []Route{
			{Method: "GET", Path: "/nowhere", Handlers: []gin.HandlerFunc{func(*gin.Context) {}}},
		}},
	})
	assert.ErrorContains(t, err, "GET /api/v1/nowhere")

	_, err = NewRouter(Config{
		Gin: gincommon.Config{ServiceName: "company-records", Domain: "tender_management", Environment: "dev"},
		DB:  okPing(),
		Routes: Routes{Internal: []Route{
			{Method: "GET", Path: "/nowhere", Handlers: []gin.HandlerFunc{func(*gin.Context) {}}},
		}},
	})
	assert.ErrorContains(t, err, "GET /api/v1/internal/nowhere")
}

func TestOutsideDevTheRouterRunsInReleaseMode(t *testing.T) {
	t.Cleanup(func() { gin.SetMode(gin.TestMode) })

	_, err := NewRouter(Config{
		Gin: gincommon.Config{ServiceName: "company-records", Domain: "tender_management", Environment: "dev"},
		DB:  okPing(), AppEnv: "prod",
	})

	require.NoError(t, err)
	assert.Equal(t, gin.ReleaseMode, gin.Mode())
}

func TestMetricsHandlerServesOnlyMetrics(t *testing.T) {
	h := MetricsHandler()

	assert.Equal(t, http.StatusOK, send(h, "GET", "/metrics", nil).Code)
	assert.Equal(t, http.StatusNotFound, send(h, "GET", "/healthz", nil).Code)
}
