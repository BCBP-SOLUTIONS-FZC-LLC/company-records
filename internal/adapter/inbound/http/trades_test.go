package http

import (
	"context"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/trade"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/trades"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

var tradeRow = uuid.MustParse("00000000-0000-7000-8000-0000000000e3")

// fakeTrades records what a handler passed on and answers what the test set.
type fakeTrades struct {
	calls   []string
	caller  identity.Identity
	key     *write.Key
	name    string
	version int64
	id      uuid.UUID
	query   trade.ListQuery

	result trades.Result
	page   trades.Page
	err    error
}

func (f *fakeTrades) note(op string, id identity.Identity) {
	f.calls = append(f.calls, op)
	f.caller = id
}

func (f *fakeTrades) List(_ context.Context, id identity.Identity, q trade.ListQuery) (trades.Page, error) {
	f.note("list", id)
	f.query = q
	return f.page, f.err
}

func (f *fakeTrades) Create(_ context.Context, id identity.Identity, key *write.Key, name string) (trades.Result, error) {
	f.note("create", id)
	f.key, f.name = key, name
	return f.result, f.err
}

func (f *fakeTrades) Update(_ context.Context, id identity.Identity, tradeID uuid.UUID, version int64, name string) (trades.Result, error) {
	f.note("update", id)
	f.id, f.version, f.name = tradeID, version, name
	return f.result, f.err
}

func (f *fakeTrades) Retire(_ context.Context, id identity.Identity, tradeID uuid.UUID, version int64) (trades.Result, error) {
	f.note("retire", id)
	f.id, f.version = tradeID, version
	return f.result, f.err
}

func (f *fakeTrades) Restore(_ context.Context, id identity.Identity, tradeID uuid.UUID, version int64) (trades.Result, error) {
	f.note("restore", id)
	f.id, f.version = tradeID, version
	return f.result, f.err
}

// tradeCaller sends requests to the trade routes.
type tradeCaller struct{ e *gin.Engine }

func tradeEngine(svc TradeService) tradeCaller { return tradeCaller{e: engineOf(TradeRoutes(svc))} }

func (c tradeCaller) call(method, path, body string, headers ...string) clientReply {
	return clientCall(c.e, method, path, body, headers...)
}

func (r clientReply) code() string { code, _ := r.body["errorCode"].(string); return code }

func (r clientReply) fields() []string { return failedFields(r) }

func tradeOf(mods ...func(*trade.Trade)) trade.Trade {
	t := trade.Trade{ID: tradeRow, TenantID: clientTenant, Name: "Civil", RecordVersion: 3, CreatedAt: clientStamp, UpdatedAt: clientStamp}
	for _, m := range mods {
		m(&t)
	}
	return t
}

func TestTradeCreateAnswersTheTradeAndTrimsItsName(t *testing.T) {
	svc := &fakeTrades{result: trades.Result{Trade: tradeOf()}}

	got := tradeEngine(svc).call("POST", "/api/v1/trades", `{"name":"  Civil  "}`, keyHeader, "key-00001")

	assert.Equal(t, 201, got.status)
	assert.Empty(t, got.headers.Get("Idempotent-Replayed"))
	assert.Equal(t, map[string]any{
		"id": tradeRow.String(), "name": "Civil", "retired_at": nil, "record_version": float64(3),
		"created_at": "2030-05-06T07:08:09Z", "updated_at": "2030-05-06T07:08:09Z",
	}, got.body)
	assert.Equal(t, []string{"create"}, svc.calls)
	assert.Equal(t, "Civil", svc.name)
	assert.Equal(t, "key-00001", svc.key.Value)
	assert.NotEmpty(t, svc.key.Fingerprint)
	assert.Equal(t, clientTenant, svc.caller.TenantID)
}

func TestTradeCreateRepeatAnswers201WithTheReplayHeader(t *testing.T) {
	svc := &fakeTrades{result: trades.Result{Trade: tradeOf(), Replayed: true}}

	got := tradeEngine(svc).call("POST", "/api/v1/trades", `{"name":"Civil"}`, keyHeader, "key-00001")

	assert.Equal(t, 201, got.status)
	assert.Equal(t, "true", got.headers.Get("Idempotent-Replayed"))
}

func TestARetiredTradeAnswersItsRetirementTime(t *testing.T) {
	svc := &fakeTrades{result: trades.Result{Trade: tradeOf(func(t *trade.Trade) { t.RetiredAt = &clientStamp })}}

	got := tradeEngine(svc).call("POST", "/api/v1/trades/"+tradeRow.String()+"/retire", `{"record_version":3}`)

	assert.Equal(t, 200, got.status)
	assert.Equal(t, "2030-05-06T07:08:09Z", got.body["retired_at"])
}

func TestTradeCreateAcceptsANameOf100Characters(t *testing.T) {
	svc := &fakeTrades{result: trades.Result{Trade: tradeOf()}}

	got := tradeEngine(svc).call("POST", "/api/v1/trades", `{"name":"`+strings.Repeat("é", 100)+`"}`, keyHeader, "key-00001")

	assert.Equal(t, 201, got.status)
	assert.Len(t, []rune(svc.name), 100, "the limit counts characters, not bytes")
}

func TestTradeCreateKeepsInnerSpacesAndTrimsOnlyTheEnds(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"inner spaces", `{"name":"  Civil   works  "}`, "Civil   works"},
		{"unicode letters", `{"name":" Électricité générale "}`, "Électricité générale"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := &fakeTrades{result: trades.Result{Trade: tradeOf()}}

			got := tradeEngine(svc).call("POST", "/api/v1/trades", c.body, keyHeader, "key-00001")

			assert.Equal(t, 201, got.status)
			assert.Equal(t, c.want, svc.name)
		})
	}
}

func TestTradeWritesRefuseABodyThatBreaksTheSchema(t *testing.T) {
	cases := []struct {
		name, body, field string
	}{
		{"no name", `{}`, "name"},
		{"an empty name", `{"name":""}`, "name"},
		{"a name of spaces", `{"name":"   "}`, "name"},
		{"a null name", `{"name":null}`, "name"},
		{"a name of 101 characters", `{"name":"` + strings.Repeat("a", 101) + `"}`, "name"},
		{"a name with a control character", `{"name":"a\u0000b"}`, "name"},
		{"a name of the wrong type", `{"name":5}`, "name"},
		{"a field outside the schema", `{"name":"A","colour":"red"}`, "colour"},
		{"the version of an edit", `{"name":"A","record_version":1}`, "record_version"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := &fakeTrades{}

			got := tradeEngine(svc).call("POST", "/api/v1/trades", c.body, keyHeader, "key-00001")

			assert.Equal(t, 400, got.status)
			assert.Equal(t, "VALIDATION_FAILED", got.code())
			assert.Contains(t, got.fields(), c.field)
			assert.Empty(t, svc.calls)
		})
	}
}

func TestTradeCreateRefusesTheRequestEnvelope(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		headers []string
		status  int
		code    string
	}{
		{"no Idempotency-Key", `{"name":"A"}`, nil, 400, "VALIDATION_FAILED"},
		{"a key of 7 characters", `{"name":"A"}`, []string{keyHeader, "1234567"}, 400, "VALIDATION_FAILED"},
		{"a body that is not JSON", `{`, []string{keyHeader, "key-00001"}, 400, "VALIDATION_FAILED"},
		{"a body that is not application/json", `{"name":"A"}`, []string{keyHeader, "key-00001", "Content-Type", "text/plain"}, 415, "UNSUPPORTED_MEDIA_TYPE"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := &fakeTrades{}

			got := tradeEngine(svc).call("POST", "/api/v1/trades", c.body, c.headers...)

			assert.Equal(t, c.status, got.status)
			assert.Equal(t, c.code, got.code())
			assert.Empty(t, svc.calls)
		})
	}
}

func TestTradeUpdateNeedsTheVersionAndTheNameAndPassesThemOn(t *testing.T) {
	svc := &fakeTrades{result: trades.Result{Trade: tradeOf()}}
	e := tradeEngine(svc)

	got := e.call("PATCH", "/api/v1/trades/"+tradeRow.String(), `{"record_version":3,"name":" Highways "}`)

	assert.Equal(t, 200, got.status)
	assert.Equal(t, []string{"update"}, svc.calls)
	assert.Equal(t, tradeRow, svc.id)
	assert.Equal(t, int64(3), svc.version)
	assert.Equal(t, "Highways", svc.name)

	for _, body := range []string{`{"name":"A"}`, `{"record_version":0,"name":"A"}`, `{"record_version":3}`, `{"record_version":3,"name":"  "}`, `{"record_version":3,"name":"A","extra":1}`} {
		got = e.call("PATCH", "/api/v1/trades/"+tradeRow.String(), body)
		assert.Equal(t, 400, got.status, body)
	}
	assert.Len(t, svc.calls, 1)
}

func TestTradeRetireAndRestoreTakeTheVersion(t *testing.T) {
	for _, op := range []string{"retire", "restore"} {
		t.Run(op, func(t *testing.T) {
			svc := &fakeTrades{result: trades.Result{Trade: tradeOf()}}
			e := tradeEngine(svc)

			got := e.call("POST", "/api/v1/trades/"+tradeRow.String()+"/"+op, `{"record_version":3}`)

			assert.Equal(t, 200, got.status)
			assert.Equal(t, []string{op}, svc.calls)
			assert.Equal(t, int64(3), svc.version)
			assert.Equal(t, tradeRow, svc.id)

			for _, body := range []string{`{}`, `{"record_version":0}`, `{"record_version":-1}`} {
				refused := e.call("POST", "/api/v1/trades/"+tradeRow.String()+"/"+op, body)
				assert.Equal(t, 400, refused.status, body)
				assert.Equal(t, "VALIDATION_FAILED", refused.code(), body)
				assert.Equal(t, []string{"record_version"}, refused.fields(), body)
			}
			for _, body := range []string{`{"record_version":"3"}`, ``, `{`} {
				refused := e.call("POST", "/api/v1/trades/"+tradeRow.String()+"/"+op, body)
				assert.Equal(t, 400, refused.status, body)
				assert.Equal(t, "VALIDATION_FAILED", refused.code(), body)
			}
			assert.Len(t, svc.calls, 1)
		})
	}
}

func TestATradeIdThatIsNotAUUIDIsRefused(t *testing.T) {
	svc := &fakeTrades{}
	e := tradeEngine(svc)

	for _, c := range [][2]string{{"PATCH", "/api/v1/trades/nope"}, {"POST", "/api/v1/trades/nope/retire"}, {"POST", "/api/v1/trades/nope/restore"}} {
		got := e.call(c[0], c[1], `{"record_version":1,"name":"A"}`)

		assert.Equal(t, 400, got.status, c[1])
		assert.Contains(t, got.fields(), "trade_id")
	}
	assert.Empty(t, svc.calls)
}

func TestTradeListPagesAndTakesItsFilters(t *testing.T) {
	next := trade.Position{NameKey: "civil", ID: tradeRow}
	svc := &fakeTrades{page: trades.Page{Items: []trade.Trade{tradeOf()}, Next: &next}}
	e := tradeEngine(svc)

	got := e.call("GET", "/api/v1/trades?include_retired=true&limit=7", "")

	assert.Equal(t, 200, got.status)
	assert.Equal(t, trade.ListQuery{IncludeRetired: true, Limit: 7}, svc.query)
	items, _ := got.body["items"].([]any)
	require.Len(t, items, 1)
	cursor, _ := got.body["next_cursor"].(string)
	require.NotEmpty(t, cursor)

	svc.page = trades.Page{}
	got = e.call("GET", "/api/v1/trades?cursor="+cursor, "")
	assert.Equal(t, 200, got.status)
	assert.Equal(t, &next, svc.query.After)
	assert.Equal(t, 50, svc.query.Limit)
	assert.False(t, svc.query.IncludeRetired)
	assert.Equal(t, []any{}, got.body["items"])
	assert.Nil(t, got.body["next_cursor"])
}

func TestTradeListRefusesABadQuery(t *testing.T) {
	cases := []struct {
		query, code, field string
	}{
		{"include_retired=yes", "VALIDATION_FAILED", "include_retired"},
		{"limit=0", "VALIDATION_FAILED", "limit"},
		{"limit=101", "VALIDATION_FAILED", "limit"},
		{"cursor=%25%25", "INVALID_CURSOR", ""},
	}
	for _, c := range cases {
		t.Run(c.query, func(t *testing.T) {
			svc := &fakeTrades{}

			got := tradeEngine(svc).call("GET", "/api/v1/trades?"+c.query, "")

			assert.Equal(t, 400, got.status)
			assert.Equal(t, c.code, got.code())
			if c.field != "" {
				assert.Contains(t, got.fields(), c.field)
			}
			assert.Empty(t, svc.calls)
		})
	}
}

func TestAServiceRefusalOfATradeRouteIsAnsweredAsItsProblem(t *testing.T) {
	conflict := errcode.New(errcode.OptimisticLockConflict, "").With("current_record_version", 9)
	cases := []struct {
		name, method, path, body string
		err                      error
		status                   int
		code                     string
	}{
		{"create name taken", "POST", "/api/v1/trades", `{"name":"A"}`, errcode.New(errcode.TradeNameTaken, ""), 409, "TRADE_NAME_TAKEN"},
		{"create refused", "POST", "/api/v1/trades", `{"name":"A"}`, errcode.New(errcode.RoleInsufficient, ""), 403, "ROLE_INSUFFICIENT"},
		{"update conflict", "PATCH", "/api/v1/trades/" + tradeRow.String(), `{"record_version":1,"name":"A"}`, conflict, 409, "OPTIMISTIC_LOCK_CONFLICT"},
		{"update unknown", "PATCH", "/api/v1/trades/" + tradeRow.String(), `{"record_version":1,"name":"A"}`, errcode.New(errcode.TradeNotFound, ""), 404, "TRADE_NOT_FOUND"},
		{"retire retired", "POST", "/api/v1/trades/" + tradeRow.String() + "/retire", `{"record_version":1}`, errcode.New(errcode.TradeRetired, ""), 409, "TRADE_RETIRED"},
		{"restore in use", "POST", "/api/v1/trades/" + tradeRow.String() + "/restore", `{"record_version":1}`, errcode.New(errcode.TradeNotRetired, ""), 409, "TRADE_NOT_RETIRED"},
		{"list failing", "GET", "/api/v1/trades", ``, errcode.New(errcode.ServiceUnavailable, ""), 503, "SERVICE_UNAVAILABLE"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := &fakeTrades{err: c.err}

			got := tradeEngine(svc).call(c.method, c.path, c.body, keyHeader, "key-00001")

			assert.Equal(t, c.status, got.status)
			assert.Equal(t, c.code, got.code())
			if c.code == "OPTIMISTIC_LOCK_CONFLICT" {
				assert.InDelta(t, 9, got.body["current_record_version"], 0)
			}
		})
	}
}
