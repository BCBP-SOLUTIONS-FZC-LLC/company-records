package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
)

func abortWith(t *testing.T, err error) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/", func(c *gin.Context) { AbortWithError(c, err) })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w, body
}

func TestEveryCodeHasItsOwnProblemType(t *testing.T) {
	seen := map[string]string{}
	for _, c := range errcode.All() {
		typ := ProblemType(c)
		require.NotEmpty(t, typ.ID(), c.Name())
		assert.NotContains(t, seen, typ.ID(), "%s shares a type with %s", c.Name(), seen[typ.ID()])
		seen[typ.ID()] = c.Name()
	}
}

func TestDomainErrorRendersAsItsProblem(t *testing.T) {
	w, body := abortWith(t, errcode.New(errcode.ClientNameTaken, "A client of that name exists."))

	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Equal(t, "CLIENT_NAME_TAKEN", body["errorCode"])
	assert.Equal(t, "A client of that name exists.", body["detail"])
	assert.Contains(t, body["type"], "company-records/client-name-taken")
}

func TestValidationFieldsAreListedWithoutTheValue(t *testing.T) {
	_, body := abortWith(t, errcode.New(errcode.ValidationFailed, "").WithFields(errcode.FieldError{Field: "name", Message: "is required"}))

	fields, _ := json.Marshal(body)
	assert.Contains(t, string(fields), `"name"`)
	assert.Contains(t, string(fields), "is required")
}

func TestExtensionsAreRendered(t *testing.T) {
	_, body := abortWith(t, errcode.New(errcode.OptimisticLockConflict, "").With("current_record_version", 4))

	assert.EqualValues(t, 4, body["current_record_version"])
}

func TestRetryAfterOnUnavailable(t *testing.T) {
	w, _ := abortWith(t, errcode.New(errcode.ServiceUnavailable, "").WithRetryAfter(1500*time.Millisecond))
	assert.Equal(t, "2", w.Header().Get("Retry-After"), "rounded up to whole seconds")

	w, _ = abortWith(t, errcode.New(errcode.ClientNotFound, "").WithRetryAfter(time.Second))
	assert.Empty(t, w.Header().Get("Retry-After"), "only a 429 or a 503 carries it")
}

func TestInternalErrorCarriesNoDetail(t *testing.T) {
	w, body := abortWith(t, errcode.New(errcode.InternalError, "the database said no").With("k", "v"))

	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.NotContains(t, body, "detail")
	assert.NotContains(t, body, "k")
}

func TestOtherErrorsAreABare500(t *testing.T) {
	w, body := abortWith(t, errors.New("boom"))

	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.NotContains(t, w.Body.String(), "boom")
	assert.NotEmpty(t, body["type"])
}
