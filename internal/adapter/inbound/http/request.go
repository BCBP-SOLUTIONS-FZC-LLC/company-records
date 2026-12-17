package http

import (
	"bytes"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/idempotency"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

const maxJSONBody = 1 << 20

const headerIdempotencyKey = "Idempotency-Key"

// The key is 8 to 128 characters (LLD §4.3 item 1).
const (
	minIdempotencyKey = 8
	maxIdempotencyKey = 128
)

// ReadBody reads a JSON body of at most 1 MiB. A body over the limit is a body over a limit of the schemas
// (LLD §4.2).
func ReadBody(c *gin.Context) ([]byte, error) {
	media, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || media != "application/json" {
		return nil, errcode.New(errcode.UnsupportedMediaType, "")
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxJSONBody))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return nil, Validation("", "the body is larger than 1 MiB")
	}
	if err != nil {
		return nil, errcode.Wrap(errcode.ValidationFailed, "the request body could not be read", err)
	}
	return body, nil
}

// DecodeJSON decodes one JSON value into dst and refuses an unknown field.
func DecodeJSON(body []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		field := jsonField(err)
		if field == "" {
			field = parseFailureField(body, dst)
		}
		return Validation(field, "the body is not a valid request")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Validation("", "the body holds more than one JSON value")
	}
	return nil
}

func jsonField(err error) string {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		return typeErr.Field
	}
	if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		return strings.Trim(name, `"`)
	}
	return ""
}

// parseFailureField names the field whose value a UUID or timestamp parser refused. encoding/json reports such a
// failure without a field, so each field is decoded again on its own, in declaration order. The fields of an embedded
// struct belong to the body itself.
func parseFailureField(body []byte, dst any) string {
	t := reflect.TypeOf(dst)
	if t == nil || t.Kind() != reflect.Pointer || t.Elem().Kind() != reflect.Struct {
		return ""
	}
	return failingField(body, t.Elem())
}

func failingField(body []byte, t reflect.Type) string {
	var raw map[string]json.RawMessage
	if json.Unmarshal(body, &raw) != nil {
		return ""
	}
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if f.Anonymous && name == "" {
			if inner := nestedStruct(f.Type); inner != nil {
				if embedded := failingField(body, inner); embedded != "" {
					return embedded
				}
			}
			continue
		}
		value, present := raw[name]
		if !f.IsExported() || name == "" || name == "-" || !present {
			continue
		}
		if json.Unmarshal(value, reflect.New(f.Type).Interface()) == nil {
			continue
		}
		if inner := nestedStruct(f.Type); inner != nil {
			if nested := failingField(value, inner); nested != "" {
				return name + "." + nested
			}
		}
		return name
	}
	return ""
}

func nestedStruct(t reflect.Type) reflect.Type {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || reflect.PointerTo(t).Implements(textUnmarshaler) || reflect.PointerTo(t).Implements(jsonUnmarshaler) {
		return nil
	}
	return t
}

var (
	textUnmarshaler = reflect.TypeFor[encoding.TextUnmarshaler]()
	jsonUnmarshaler = reflect.TypeFor[json.Unmarshaler]()
)

// CheckText refuses a string that is not UTF-8, holds a control character or is longer than maxRunes.
func CheckText(field, s string, maxRunes int) *errcode.FieldError {
	if !utf8.ValidString(s) {
		return &errcode.FieldError{Field: field, Message: "is not valid UTF-8"}
	}
	for _, r := range s {
		if unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r' {
			return &errcode.FieldError{Field: field, Message: "holds a control character"}
		}
	}
	if utf8.RuneCountInString(s) > maxRunes {
		return &errcode.FieldError{Field: field, Message: fmt.Sprintf("is longer than %d characters", maxRunes)}
	}
	return nil
}

// Fields joins the failed checks into one VALIDATION_FAILED, or nil when none failed.
func Fields(failed ...*errcode.FieldError) error {
	var out []errcode.FieldError
	for _, f := range failed {
		if f != nil {
			out = append(out, *f)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return errcode.New(errcode.ValidationFailed, "").WithFields(out...)
}

func Validation(field, msg string) error {
	return errcode.New(errcode.ValidationFailed, "").WithFields(errcode.FieldError{Field: field, Message: msg})
}

func Required(field string, s *string, maxRunes int) *errcode.FieldError {
	if s == nil || *s == "" {
		return &errcode.FieldError{Field: field, Message: "is required"}
	}
	return CheckText(field, *s, maxRunes)
}

func Optional(field string, s *string, maxRunes int) *errcode.FieldError {
	if s == nil {
		return nil
	}
	return Required(field, s, maxRunes)
}

// IdempotencyKey reads the key of a creating route (LLD §4.3 item 1). The fingerprint is the SHA-256 of the method,
// the path and the body (LLD §3.8).
func IdempotencyKey(c *gin.Context, body []byte) (*write.Key, error) {
	key := c.GetHeader(headerIdempotencyKey)
	if key == "" {
		return nil, Validation(headerIdempotencyKey, "is required")
	}
	if n := utf8.RuneCountInString(key); n < minIdempotencyKey || n > maxIdempotencyKey || CheckText(headerIdempotencyKey, key, maxIdempotencyKey) != nil {
		return nil, Validation(headerIdempotencyKey, fmt.Sprintf("must be %d to %d characters", minIdempotencyKey, maxIdempotencyKey))
	}
	return &write.Key{Value: key, Fingerprint: idempotency.Fingerprint(c.Request.Method, c.Request.URL.Path, body)}, nil
}

// ParseLimit reads the page size: 50 by default, 1 to 100 when given (LLD §4.4).
func ParseLimit(c *gin.Context, bad *[]*errcode.FieldError) int {
	raw := c.Query("limit")
	if raw == "" {
		return 50
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 100 {
		*bad = append(*bad, &errcode.FieldError{Field: "limit", Message: "is not between 1 and 100"})
	}
	return n
}
