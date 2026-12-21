package http

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
)

func ctxOf(method, target, contentType, body string) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(method, target, strings.NewReader(body))
	if contentType != "" {
		c.Request.Header.Set("Content-Type", contentType)
	}
	return c
}

func codeOf(t *testing.T, err error) string {
	t.Helper()
	e, ok := errcode.As(err)
	require.True(t, ok, "not a domain error: %v", err)
	return e.Code.Name()
}

func TestReadBody(t *testing.T) {
	body, err := ReadBody(ctxOf("POST", "/", "application/json; charset=utf-8", `{"a":1}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"a":1}`, string(body))

	_, err = ReadBody(ctxOf("POST", "/", "text/plain", `{}`))
	assert.Equal(t, "UNSUPPORTED_MEDIA_TYPE", codeOf(t, err))

	_, err = ReadBody(ctxOf("POST", "/", "", `{}`))
	assert.Equal(t, "UNSUPPORTED_MEDIA_TYPE", codeOf(t, err))

	_, err = ReadBody(ctxOf("POST", "/", "application/json", `"`+strings.Repeat("a", maxJSONBody)+`"`))
	assert.Equal(t, "VALIDATION_FAILED", codeOf(t, err), "a body over 1 MiB")
}

type brokenBody struct{}

func (brokenBody) Read([]byte) (int, error) { return 0, assert.AnError }

func TestReadBodyReportsAReadFailure(t *testing.T) {
	c := ctxOf("POST", "/", "application/json", "")
	c.Request.Body = http.NoBody
	c.Request.Body = readCloser{brokenBody{}}

	_, err := ReadBody(c)

	assert.Equal(t, "VALIDATION_FAILED", codeOf(t, err))
}

type readCloser struct{ brokenBody }

func (readCloser) Close() error { return nil }

type inner struct {
	ID uuid.UUID `json:"id"`
}

type embedded struct {
	Ref uuid.UUID `json:"ref"`
}

type payload struct {
	embedded
	Name  string    `json:"name"`
	Owner uuid.UUID `json:"owner"`
	Child *inner    `json:"child"`
}

func TestDecodeJSON(t *testing.T) {
	var ok payload
	require.NoError(t, DecodeJSON([]byte(`{"name":"x"}`), &ok))

	tests := map[string]struct{ body, field string }{
		"unknown field":     {`{"nope":1}`, "nope"},
		"wrong type":        {`{"name":3}`, "name"},
		"bad UUID":          {`{"owner":"zz"}`, "owner"},
		"bad nested UUID":   {`{"child":{"id":"zz"}}`, "child.id"},
		"bad embedded UUID": {`{"ref":"zz"}`, "ref"},
		"syntax error":      {`{`, ""},
		"two values":        {`{} {}`, ""},
		"a stray brace":     {`{}}`, ""},
		"a stray bracket":   {`{}]`, ""},
	}
	for name, tt := range tests {
		var p payload
		err := DecodeJSON([]byte(tt.body), &p)
		assert.Equal(t, "VALIDATION_FAILED", codeOf(t, err), name)
		e, _ := errcode.As(err)
		if tt.field != "" {
			require.NotEmpty(t, e.Fields, name)
			assert.Equal(t, tt.field, e.Fields[0].Field, name)
		}
	}
}

func TestParseFailureFieldNeedsAStructPointer(t *testing.T) {
	assert.Empty(t, parseFailureField([]byte(`{}`), nil))
	assert.Empty(t, parseFailureField([]byte(`{}`), map[string]any{}))
	assert.Empty(t, parseFailureField([]byte(`[`), &payload{}))
}

func TestCheckText(t *testing.T) {
	assert.Nil(t, CheckText("f", "plain\ttext\n", 20))
	assert.NotNil(t, CheckText("f", "\xff", 20))
	assert.NotNil(t, CheckText("f", "a\x00b", 20))
	assert.NotNil(t, CheckText("f", "abcdef", 5))
	assert.Nil(t, CheckText("f", "äääää", 5), "the limit counts characters")
}

func TestFieldsAndRequired(t *testing.T) {
	assert.NoError(t, Fields(nil, nil))
	empty, long, fine := "", strings.Repeat("a", 10), "ok"

	err := Fields(Required("a", nil, 5), Required("b", &empty, 5), Required("c", &long, 5), Required("d", &fine, 5), Optional("e", nil, 5), Optional("f", &fine, 5))

	e, _ := errcode.As(err)
	require.NotNil(t, e)
	assert.Len(t, e.Fields, 3)
}

func TestIdempotencyKey(t *testing.T) {
	c := ctxOf("POST", "/api/v1/clients", "application/json", "")
	_, err := IdempotencyKey(c, nil)
	assert.Equal(t, "VALIDATION_FAILED", codeOf(t, err), "a missing key")

	c.Request.Header.Set(headerIdempotencyKey, "short")
	_, err = IdempotencyKey(c, nil)
	assert.Equal(t, "VALIDATION_FAILED", codeOf(t, err), "under 8 characters")

	c.Request.Header.Set(headerIdempotencyKey, strings.Repeat("k", 129))
	_, err = IdempotencyKey(c, nil)
	assert.Equal(t, "VALIDATION_FAILED", codeOf(t, err), "over 128 characters")

	c.Request.Header.Set(headerIdempotencyKey, "key-0001")
	key, err := IdempotencyKey(c, []byte(`{}`))
	require.NoError(t, err)
	assert.Equal(t, "key-0001", key.Value)
	again, _ := IdempotencyKey(c, []byte(`{"a":1}`))
	assert.NotEqual(t, key.Fingerprint, again.Fingerprint, "the body is part of the fingerprint")
}

func TestParseLimit(t *testing.T) {
	for target, want := range map[string]int{"/": 50, "/?limit=1": 1, "/?limit=100": 100} {
		var bad []*errcode.FieldError
		assert.Equal(t, want, ParseLimit(ctxOf("GET", target, "", ""), &bad), target)
		assert.Empty(t, bad, target)
	}
	for _, target := range []string{"/?limit=0", "/?limit=101", "/?limit=x"} {
		var bad []*errcode.FieldError
		ParseLimit(ctxOf("GET", target, "", ""), &bad)
		assert.Len(t, bad, 1, target)
	}
}
