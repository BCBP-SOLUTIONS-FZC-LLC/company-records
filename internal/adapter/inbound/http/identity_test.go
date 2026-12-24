package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
)

func identityEngine(mw ...gin.HandlerFunc) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	handler := func(c *gin.Context) {
		id := Caller(c)
		guc, _ := pgcommon.GUCSetFromContext(c.Request.Context())
		c.JSON(http.StatusOK, gin.H{"tenant": id.TenantID, "user": id.UserID, "system": id.System, "guc": guc.TenantID, "departments": len(id.Departments)})
	}
	r.GET("/t/:tenant_id", append(mw, handler)...)
	return r
}

func call(r *gin.Engine, path string, headers map[string]string) (int, map[string]any) {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, body
}

func TestUserIdentity(t *testing.T) {
	tenant, user, dept := uuid.NewString(), uuid.NewString(), uuid.NewString()
	r := identityEngine(UserIdentity())
	tests := []struct {
		name    string
		headers map[string]string
		status  int
	}{
		{"both headers", map[string]string{headerTenantID: tenant, headerUserID: user}, 200},
		{"a department with its level", map[string]string{headerTenantID: tenant, headerUserID: user, headerDepartments: dept + ":approver"}, 200},
		{"missing tenant", map[string]string{headerUserID: user}, 401},
		{"missing user", map[string]string{headerTenantID: tenant}, 401},
		{"user not a UUID", map[string]string{headerTenantID: tenant, headerUserID: "iam-system"}, 401},
		{"a UUID without hyphens", map[string]string{headerTenantID: strings.ReplaceAll(tenant, "-", ""), headerUserID: user}, 401},
		{"65 roles are over the bound", map[string]string{headerTenantID: tenant, headerUserID: user, headerTenantRoles: strings.Repeat("r,", 64) + "r"}, 401},
		{"64 roles are within the bound", map[string]string{headerTenantID: tenant, headerUserID: user, headerTenantRoles: strings.Repeat("r,", 63) + "r"}, 200},
		{"201 departments are over the bound", map[string]string{headerTenantID: tenant, headerUserID: user, headerDepartments: strings.Repeat("x:reviewer,", 200) + "x:reviewer"}, 401},
		{"200 departments are within the bound", map[string]string{headerTenantID: tenant, headerUserID: user, headerDepartments: strings.Repeat("x:reviewer,", 199) + "x:reviewer"}, 200},
		{"4096 bytes of roles are within the bound", map[string]string{headerTenantID: tenant, headerUserID: user, headerTenantRoles: strings.Repeat("r", 4096)}, 200},
		{"4097 bytes of roles are over the bound", map[string]string{headerTenantID: tenant, headerUserID: user, headerTenantRoles: strings.Repeat("r", 4097)}, 401},
		{"16 KiB of departments are within the bound", map[string]string{headerTenantID: tenant, headerUserID: user, headerDepartments: strings.Repeat("x", 16<<10)}, 200},
		{"over 16 KiB of departments is over the bound", map[string]string{headerTenantID: tenant, headerUserID: user, headerDepartments: strings.Repeat("x", 16<<10+1)}, 401},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := call(r, "/t/x", tt.headers)
			assert.Equal(t, tt.status, status)
			if tt.status != 200 {
				assert.Equal(t, "IDENTITY_MISSING", body["errorCode"])
				return
			}
			assert.Equal(t, tenant, body["tenant"])
			assert.Equal(t, user, body["user"])
			assert.Equal(t, tenant, body["guc"], "the pool sets app.tenant_id from the request (LLD §6.1)")
		})
	}
}

func TestRepeatedIdentityHeaderIsRefused(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/t/x", nil)
	req.Header.Add(headerTenantID, uuid.NewString())
	req.Header.Add(headerTenantID, uuid.NewString())
	req.Header.Set(headerUserID, uuid.NewString())
	w := httptest.NewRecorder()

	identityEngine(UserIdentity()).ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestSystemIdentity(t *testing.T) {
	tenant := uuid.NewString()
	const principal = "cluster.local/ns/tender-app/sa/tender-service"
	cert := `By=spiffe://cluster.local/ns/istio/sa/gateway;Hash=ab;URI=spiffe://` + principal
	r := identityEngine(SystemIdentity(principal), PathTenant("tenant_id", nil))
	system := func(extra map[string]string) map[string]string {
		h := map[string]string{headerTenantID: tenant, headerUserID: "iam-system", headerTenantRoles: "iam-system", headerClientCert: cert}
		for k, v := range extra {
			h[k] = v
		}
		return h
	}
	tests := []struct {
		name    string
		path    string
		headers map[string]string
		status  int
		code    string
	}{
		{"admitted caller", "/t/" + tenant, system(nil), 200, ""},
		{"a person's id is not a system caller", "/t/" + tenant, system(map[string]string{headerUserID: uuid.NewString()}), 401, "IDENTITY_MISSING"},
		{"no tenant header", "/t/" + tenant, system(map[string]string{headerTenantID: ""}), 401, "IDENTITY_MISSING"},
		{"another mesh principal", "/t/" + tenant, system(map[string]string{headerClientCert: "URI=spiffe://cluster.local/ns/x/sa/y"}), 403, "CALLER_NOT_ADMITTED"},
		{"no forwarded certificate", "/t/" + tenant, system(map[string]string{headerClientCert: ""}), 403, "CALLER_NOT_ADMITTED"},
		{"a certificate with no URI", "/t/" + tenant, system(map[string]string{headerClientCert: "Hash=ab"}), 403, "CALLER_NOT_ADMITTED"},
		{"the immediate caller is the last element", "/t/" + tenant, system(map[string]string{headerClientCert: "URI=spiffe://" + principal + ",URI=spiffe://cluster.local/ns/x/sa/y"}), 403, "CALLER_NOT_ADMITTED"},
		{"without the iam-system role", "/t/" + tenant, system(map[string]string{headerTenantRoles: "tender_admin"}), 403, "ROLE_INSUFFICIENT"},
		{"path tenant differs", "/t/" + uuid.NewString(), system(nil), 403, "TENANT_PATH_MISMATCH"},
		{"path tenant is not a UUID", "/t/other", system(nil), 403, "TENANT_PATH_MISMATCH"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := call(r, tt.path, tt.headers)
			assert.Equal(t, tt.status, status)
			if tt.code != "" {
				assert.Equal(t, tt.code, body["errorCode"])
				return
			}
			assert.Equal(t, true, body["system"])
		})
	}
}

func TestSystemIdentityRefusesARepeatedUserHeader(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/t/x", nil)
	req.Header.Set(headerTenantID, uuid.NewString())
	req.Header.Add(headerUserID, "iam-system")
	req.Header.Add(headerUserID, "iam-system")
	w := httptest.NewRecorder()

	identityEngine(SystemIdentity("p")).ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestFreshAuthentication(t *testing.T) {
	now := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	tenant, user := uuid.NewString(), uuid.NewString()
	r := identityEngine(UserIdentity(), FreshAuthentication(15*time.Minute, func() time.Time { return now }))
	tests := map[string]struct {
		authTime string
		status   int
	}{
		"fresh":                       {now.Add(-time.Minute).Format(time.RFC3339), 200},
		"older than the limit":        {now.Add(-16 * time.Minute).Format(time.RFC3339), 401},
		"in the future beyond 60 s":   {now.Add(2 * time.Minute).Format(time.RFC3339), 401},
		"missing":                     {"", 401},
		"not a time":                  {"yesterday", 401},
		"in the future within the 60": {now.Add(30 * time.Second).Format(time.RFC3339), 200},
	}
	for name, tt := range tests {
		status, body := call(r, "/t/x", map[string]string{headerTenantID: tenant, headerUserID: user, headerAuthTime: tt.authTime})
		assert.Equal(t, tt.status, status, name)
		if tt.status != 200 {
			assert.Equal(t, "FRESH_AUTHENTICATION_REQUIRED", body["errorCode"], name)
		}
	}
}

func TestFreshAuthenticationNeedsAnIdentity(t *testing.T) {
	r := identityEngine(FreshAuthentication(time.Minute, time.Now))

	status, body := call(r, "/t/x", nil)

	assert.Equal(t, http.StatusUnauthorized, status)
	assert.Equal(t, "FRESH_AUTHENTICATION_REQUIRED", body["errorCode"])
}

func TestPathTenantNeedsAnIdentityAndLogsTheMismatch(t *testing.T) {
	log := &recordingLog{}
	r := identityEngine(PathTenant("tenant_id", log))

	status, body := call(r, "/t/"+uuid.NewString(), nil)

	assert.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, "TENANT_PATH_MISMATCH", body["errorCode"])
	require.Len(t, log.warns, 1)
	assert.Equal(t, "tenancy_violation", log.warns[0]["security_event"])
}

type recordingLog struct{ warns []map[string]any }

func (l *recordingLog) Debug(string, map[string]any) {}
func (l *recordingLog) Info(string, map[string]any)  {}
func (l *recordingLog) Warn(_ string, f map[string]any) {
	l.warns = append(l.warns, f)
}
func (l *recordingLog) Error(string, map[string]any) {}

func TestSplitOutsideQuotesHonoursEscapes(t *testing.T) {
	assert.Equal(t, []string{`a="x,y"`, `b`}, splitOutsideQuotes(`a="x,y",b`, ','))
	assert.Equal(t, []string{`a=\"`, `x`, `b`}, splitOutsideQuotes(`a=\",x,b`, ','), "an escaped quote does not open a quoted value")
}

func TestCallerOfARequestWithoutIdentityIsEmpty(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	assert.Equal(t, identity.Identity{}, Caller(c))
}
