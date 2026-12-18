package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/library"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/vendor"
	libsvc "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/library"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/records"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

const (
	tenderPrincipal    = "cluster.local/ns/tender-app/sa/tender-service"
	departurePrincipal = "cluster.local/ns/tender-app/sa/tender-departure"
)

var meshTenant = uuid.MustParse("00000000-0000-7000-8000-0000000000a1")

func rid(n byte) uuid.UUID { return uuid.UUID{15: n} }

type fakePromotions struct {
	tenant uuid.UUID
	key    write.Key
	given  libsvc.Promotion
	out    libsvc.Promoted
	err    error
	calls  int
}

func (f *fakePromotions) Promote(_ context.Context, tenantID uuid.UUID, key write.Key, p libsvc.Promotion) (libsvc.Promoted, error) {
	f.calls++
	f.tenant, f.key, f.given = tenantID, key, p
	return f.out, f.err
}

type fakeRecords struct {
	tenant  uuid.UUID
	address string
	from    records.Position
	ids     []uuid.UUID
	page    records.Page
	err     error
	calls   []string
}

func (f *fakeRecords) Match(_ context.Context, tenantID uuid.UUID, address string) ([]uuid.UUID, error) {
	f.calls, f.tenant, f.address = append(f.calls, "match"), tenantID, address
	return f.ids, f.err
}

func (f *fakeRecords) Read(_ context.Context, tenantID uuid.UUID, from records.Position) (records.Page, error) {
	f.calls, f.tenant, f.from = append(f.calls, "read"), tenantID, from
	return f.page, f.err
}

func (f *fakeRecords) Delete(_ context.Context, tenantID uuid.UUID) error {
	f.calls, f.tenant = append(f.calls, "delete"), tenantID
	return f.err
}

type meshReply struct {
	status  int
	body    map[string]any
	headers http.Header
	raw     string
}

// meshCall sends a request through the real router, as the named mesh principal.
func meshCall(t *testing.T, promotions PromotionService, recs RecordsService, principal, method, suffix, body string, headers ...string) meshReply {
	t.Helper()
	r, err := NewRouter(Config{
		Gin:    gincommon.Config{ServiceName: "company-records", Domain: "tender_management", Environment: "dev"},
		AppEnv: "dev", RequestDeadline: 30 * time.Second, DB: okPing(),
		Routes: InternalRoutes(promotions, recs, MeshCallers{TenderService: tenderPrincipal, TenderDeparture: departurePrincipal}),
	})
	require.NoError(t, err)
	req := httptest.NewRequest(method, "/api/v1/internal/tenants/"+meshTenant.String()+suffix, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(headerTenantID, meshTenant.String())
	req.Header.Set(headerUserID, "iam-system")
	req.Header.Set(headerTenantRoles, "iam-system")
	req.Header.Set(headerClientCert, "URI=spiffe://"+principal)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	out := meshReply{status: w.Code, headers: w.Header(), raw: w.Body.String()}
	_ = json.Unmarshal(w.Body.Bytes(), &out.body)
	return out
}

func errorCodeOf(r meshReply) any { return r.body["errorCode"] }

func TestTheInternalRoutesAreTheFourOperationsOfTheTenderService(t *testing.T) {
	routes := InternalRoutes(&fakePromotions{}, &fakeRecords{}, MeshCallers{TenderService: "a", TenderDeparture: "b"})

	assert.Empty(t, routes.User)
	got := map[string][]string{}
	for _, r := range routes.Internal {
		got[SpecOperation(InternalPrefix, r)] = r.Callers
	}
	assert.Equal(t, map[string][]string{
		"POST /api/v1/internal/tenants/{tenant_id}/library/items": {"a"},
		"POST /api/v1/internal/tenants/{tenant_id}/clients:match": {"a"},
		"GET /api/v1/internal/tenants/{tenant_id}/records":        {"a"},
		"DELETE /api/v1/internal/tenants/{tenant_id}/records":     {"b"},
	}, got)
}

func TestEachInternalRouteRefusesTheCallerOfTheOther(t *testing.T) {
	cases := []struct {
		method, suffix, body, wrong string
	}{
		{"POST", "/library/items", promotionBody(), departurePrincipal},
		{"POST", "/clients:match", `{"address":"a@b.example"}`, departurePrincipal},
		{"GET", "/records", "", departurePrincipal},
		{"DELETE", "/records", "", tenderPrincipal},
	}
	for _, c := range cases {
		t.Run(c.method+c.suffix, func(t *testing.T) {
			svc, recs := &fakePromotions{}, &fakeRecords{}

			got := meshCall(t, svc, recs, c.wrong, c.method, c.suffix, c.body, keyHeader, "promote-key-1")

			assert.Equal(t, 403, got.status)
			assert.Equal(t, "CALLER_NOT_ADMITTED", errorCodeOf(got))
			assert.Zero(t, svc.calls)
			assert.Empty(t, recs.calls)
		})
	}
}

func promotionBody(mods ...func(map[string]any)) string {
	b := map[string]any{
		"kind": "approved_answer", "title": "Safety method", "text": "We follow the method.",
		"owning_department_id": "00000000-0000-7000-8000-0000000000d1", "valid_until": "2031-01-02",
		"source_content_version_id": "00000000-0000-7000-8000-0000000000e1", "source_tender_id": "00000000-0000-7000-8000-0000000000e2",
		"requested_by_user_id": "00000000-0000-7000-8000-0000000000e3",
	}
	for _, m := range mods {
		m(b)
	}
	raw, _ := json.Marshal(b)
	return string(raw)
}

func TestPromotionAnswers201WithTheNewItemAndPassesTheContentOn(t *testing.T) {
	svc := &fakePromotions{out: libsvc.Promoted{ItemID: rid(1), VersionID: rid(2), VersionNo: 1, Created: true}}

	got := meshCall(t, svc, &fakeRecords{}, tenderPrincipal, "POST", "/library/items", promotionBody(), keyHeader, "promote-key-1")

	assert.Equal(t, 201, got.status)
	assert.Equal(t, map[string]any{"item_id": rid(1).String(), "version_id": rid(2).String(), "version_no": float64(1)}, got.body)
	assert.Empty(t, got.headers.Get("Idempotent-Replayed"))
	assert.Equal(t, meshTenant, svc.tenant)
	assert.Equal(t, "promote-key-1", svc.key.Value)
	until := "2031-01-02"
	assert.Equal(t, libsvc.Promotion{
		Title: "Safety method", Text: "We follow the method.", DepartmentID: uuid.MustParse("00000000-0000-7000-8000-0000000000d1"),
		ValidUntil: &until, SourceContentVersionID: uuid.MustParse("00000000-0000-7000-8000-0000000000e1"),
		SourceTenderID: uuid.MustParse("00000000-0000-7000-8000-0000000000e2"), RequestedBy: uuid.MustParse("00000000-0000-7000-8000-0000000000e3"),
	}, svc.given)
	assert.NotEmpty(t, svc.key.Fingerprint)
}

func TestPromotionOfAnItemThatExistsAnswers200AndAReplayIsMarked(t *testing.T) {
	svc := &fakePromotions{out: libsvc.Promoted{ItemID: rid(1), VersionID: rid(2), VersionNo: 1}}

	got := meshCall(t, svc, &fakeRecords{}, tenderPrincipal, "POST", "/library/items", promotionBody(), keyHeader, "promote-key-1")
	assert.Equal(t, 200, got.status)
	assert.Empty(t, got.headers.Get("Idempotent-Replayed"))

	svc.out.Replayed = true
	got = meshCall(t, svc, &fakeRecords{}, tenderPrincipal, "POST", "/library/items", promotionBody(), keyHeader, "promote-key-1")
	assert.Equal(t, 200, got.status)
	assert.Equal(t, "true", got.headers.Get("Idempotent-Replayed"))

	svc.out.Created = true
	got = meshCall(t, svc, &fakeRecords{}, tenderPrincipal, "POST", "/library/items", promotionBody(), keyHeader, "promote-key-1")
	assert.Equal(t, 201, got.status, "a replay of a creation answers the stored 201")
	assert.Equal(t, "true", got.headers.Get("Idempotent-Replayed"))
}

func TestPromotionWithAReviewDateAndNoValidityEndPassesTheReviewDate(t *testing.T) {
	svc := &fakePromotions{}
	body := promotionBody(func(b map[string]any) { delete(b, "valid_until"); b["review_by"] = "2030-12-31" })

	got := meshCall(t, svc, &fakeRecords{}, tenderPrincipal, "POST", "/library/items", body, keyHeader, "promote-key-1")

	assert.Equal(t, 200, got.status)
	assert.Nil(t, svc.given.ValidUntil)
	require.NotNil(t, svc.given.ReviewBy)
	assert.Equal(t, "2030-12-31", *svc.given.ReviewBy)
}

func TestPromotionRefusesABodyThatBreaksTheSchemaWith422(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		field string
	}{
		{"no title", promotionBody(func(b map[string]any) { delete(b, "title") }), "title"},
		{"a blank title", promotionBody(func(b map[string]any) { b["title"] = "   " }), "title"},
		{"a title of 301 characters", promotionBody(func(b map[string]any) { b["title"] = strings.Repeat("t", 301) }), "title"},
		{"no text", promotionBody(func(b map[string]any) { delete(b, "text") }), "text"},
		{"a text over the limit", promotionBody(func(b map[string]any) { b["text"] = strings.Repeat("x", library.MaxAnswerText+1) }), "text"},
		{"no kind", promotionBody(func(b map[string]any) { delete(b, "kind") }), "kind"},
		{"another kind", promotionBody(func(b map[string]any) { b["kind"] = "cv" }), "kind"},
		{"no department", promotionBody(func(b map[string]any) { delete(b, "owning_department_id") }), "owning_department_id"},
		{"no source content version", promotionBody(func(b map[string]any) { delete(b, "source_content_version_id") }), "source_content_version_id"},
		{"no source tender", promotionBody(func(b map[string]any) { delete(b, "source_tender_id") }), "source_tender_id"},
		{"no approver", promotionBody(func(b map[string]any) { delete(b, "requested_by_user_id") }), "requested_by_user_id"},
		{"a date that is no date", promotionBody(func(b map[string]any) { b["valid_until"] = "soon" }), "valid_until"},
		{"a review date that is no date", promotionBody(func(b map[string]any) { b["review_by"] = "31/12/2030" }), "review_by"},
		{"an id that is no UUID", promotionBody(func(b map[string]any) { b["source_tender_id"] = "tender" }), "source_tender_id"},
		{"an unknown field", promotionBody(func(b map[string]any) { b["client_id"] = rid(1).String() }), "client_id"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := &fakePromotions{}

			got := meshCall(t, svc, &fakeRecords{}, tenderPrincipal, "POST", "/library/items", c.body, keyHeader, "promote-key-1")

			assert.Equal(t, 422, got.status)
			assert.Equal(t, "VALIDATION_FAILED", errorCodeOf(got))
			assert.Contains(t, got.raw, `"`+c.field+`"`)
			assert.Zero(t, svc.calls)
		})
	}
}

func TestPromotionNeedsAnIdempotencyKeyAndAJSONBody(t *testing.T) {
	svc := &fakePromotions{}

	noKey := meshCall(t, svc, &fakeRecords{}, tenderPrincipal, "POST", "/library/items", promotionBody())
	shortKey := meshCall(t, svc, &fakeRecords{}, tenderPrincipal, "POST", "/library/items", promotionBody(), keyHeader, "short")
	notJSON := meshCall(t, svc, &fakeRecords{}, tenderPrincipal, "POST", "/library/items", promotionBody(), keyHeader, "promote-key-1", "Content-Type", "text/plain")

	assert.Equal(t, 422, noKey.status)
	assert.Contains(t, noKey.raw, keyHeader)
	assert.Equal(t, 422, shortKey.status)
	assert.Equal(t, 415, notJSON.status)
	assert.Zero(t, svc.calls)
}

func TestPromotionAnswersTheRefusalOfTheService(t *testing.T) {
	for name, tc := range map[string]struct {
		err    error
		status int
		code   string
	}{
		"a closed tenant":      {errcode.New(errcode.TenantClosed, ""), 409, "TENANT_CLOSED"},
		"a key in flight":      {errcode.New(errcode.IdempotencyKeyInFlight, ""), 409, "IDEMPOTENCY_KEY_IN_FLIGHT"},
		"a key used for other": {errcode.New(errcode.IdempotencyKeyReused, ""), 422, "IDEMPOTENCY_KEY_REUSED"},
		"no validity":          {errcode.New(errcode.LibraryValidityRequired, ""), 422, "LIBRARY_VALIDITY_REQUIRED"},
		"no encryption":        {errcode.New(errcode.EncryptionUnavailable, ""), 503, "ENCRYPTION_UNAVAILABLE"},
	} {
		t.Run(name, func(t *testing.T) {
			svc := &fakePromotions{err: tc.err}

			got := meshCall(t, svc, &fakeRecords{}, tenderPrincipal, "POST", "/library/items", promotionBody(), keyHeader, "promote-key-1")

			assert.Equal(t, tc.status, got.status)
			assert.Equal(t, tc.code, errorCodeOf(got))
		})
	}
}

func TestMatchAnswersTheIdsOfTheClientsItFound(t *testing.T) {
	recs := &fakeRecords{ids: []uuid.UUID{rid(1), rid(2)}}

	got := meshCall(t, &fakePromotions{}, recs, tenderPrincipal, "POST", "/clients:match", `{"address":"ann@acme.example"}`)

	assert.Equal(t, 200, got.status)
	assert.Equal(t, map[string]any{"client_ids": []any{rid(1).String(), rid(2).String()}}, got.body)
	assert.Equal(t, "ann@acme.example", recs.address)
	assert.Equal(t, meshTenant, recs.tenant)
}

func TestMatchOfNoClientAnswersAnEmptyList(t *testing.T) {
	got := meshCall(t, &fakePromotions{}, &fakeRecords{}, tenderPrincipal, "POST", "/clients:match", `{"address":"ann@acme.example"}`)

	assert.Equal(t, 200, got.status)
	assert.Equal(t, map[string]any{"client_ids": []any{}}, got.body)
}

func TestMatchRefusesAnAddressThatIsNoEmailAddressWith422(t *testing.T) {
	for name, body := range map[string]string{
		"missing":        `{}`,
		"null":           `{"address":null}`,
		"empty":          `{"address":""}`,
		"no at sign":     `{"address":"ann"}`,
		"a display name": `{"address":"Ann <ann@acme.example>"}`,
		"too long":       `{"address":"` + strings.Repeat("a", 311) + `@acme.test"}`,
		"a number":       `{"address":5}`,
		"another field":  `{"address":"ann@acme.example","name":"Ann"}`,
		"not JSON":       `address`,
	} {
		t.Run(name, func(t *testing.T) {
			recs := &fakeRecords{}

			got := meshCall(t, &fakePromotions{}, recs, tenderPrincipal, "POST", "/clients:match", body)

			assert.Equal(t, 422, got.status)
			assert.Equal(t, "VALIDATION_FAILED", errorCodeOf(got))
			assert.Empty(t, recs.calls)
		})
	}
}

func TestMatchAnswersTheFailureOfTheService(t *testing.T) {
	recs := &fakeRecords{err: errcode.New(errcode.EncryptionUnavailable, "")}

	got := meshCall(t, &fakePromotions{}, recs, tenderPrincipal, "POST", "/clients:match", `{"address":"ann@acme.example"}`)

	assert.Equal(t, 503, got.status)
	assert.Equal(t, "ENCRYPTION_UNAVAILABLE", errorCodeOf(got))
}

func TestTheRecordsReadRendersEachItemAsItsTypeAndItsEventPayload(t *testing.T) {
	archived := time.Date(2030, 2, 3, 4, 5, 6, 0, time.UTC)
	recs := &fakeRecords{page: records.Page{
		RestoreEpoch: 7,
		Items: []records.Item{
			{Type: client.EventChanged, Payload: client.Payload(client.Client{ID: rid(1), Name: "Acme", Kind: client.KindOwner, RecordVersion: 3, ArchivedAt: &archived}, 7)},
			{Type: vendor.EventChanged, Payload: vendor.Payload(vendor.Vendor{ID: rid(2), Name: "Bolt", RecordVersion: 2}, 7)},
			{Type: library.EventVersioned, Payload: library.Payload(library.Item{ID: rid(3), Kind: library.KindApprovedAnswer},
				library.Version{ID: rid(4), No: 1, ValidUntil: ptr("2031-01-02")}, 7)},
		},
	}}

	got := meshCall(t, &fakePromotions{}, recs, tenderPrincipal, "GET", "/records", "")

	assert.Equal(t, 200, got.status)
	assert.Equal(t, float64(7), got.body["restore_epoch"])
	assert.Nil(t, got.body["next_cursor"])
	assert.Contains(t, got.body, "next_cursor", "the cursor is null, not absent")
	assert.Equal(t, []any{
		map[string]any{
			"type": "CompanyClientChanged", "client_id": rid(1).String(), "record_version": float64(3), "restore_epoch": float64(7), "name": "Acme",
			"kind": "owner", "sector": nil, "region": nil, "packaging_rules": nil, "archived_at": "2030-02-03T04:05:06Z",
		},
		map[string]any{
			"type": "CompanyVendorChanged", "vendor_id": rid(2).String(), "record_version": float64(2), "restore_epoch": float64(7), "name": "Bolt",
			"client_approvals": map[string]any{}, "prequalified_until": nil, "prequalification_document_ids": []any{}, "archived_at": nil,
		},
		map[string]any{
			"type": "CompanyLibraryItemVersioned", "item_id": rid(3).String(), "version_id": rid(4).String(), "version_no": float64(1),
			"restore_epoch": float64(7), "kind": "approved_answer", "client_id": nil, "valid_until": "2031-01-02", "review_by": nil,
			"document_version_ids": []any{}, "retired": false,
		},
	}, got.body["items"])
	assert.Equal(t, meshTenant, recs.tenant)
	assert.Equal(t, records.Position{}, recs.from, "no cursor starts at the first client")
}

func TestTheRecordsReadOfAnEmptyTenantAnswersAnEmptyList(t *testing.T) {
	got := meshCall(t, &fakePromotions{}, &fakeRecords{page: records.Page{Items: []records.Item{}, RestoreEpoch: 1}}, tenderPrincipal, "GET", "/records", "")

	assert.Equal(t, 200, got.status)
	assert.Equal(t, []any{}, got.body["items"])
}

func TestTheCursorOfOnePageStartsTheNextAndNamesTheKindAndTheLastId(t *testing.T) {
	recs := &fakeRecords{page: records.Page{Items: []records.Item{}, RestoreEpoch: 1, Next: &records.Position{Kind: records.KindVendor, After: rid(9)}}}

	first := meshCall(t, &fakePromotions{}, recs, tenderPrincipal, "GET", "/records", "")
	next, ok := first.body["next_cursor"].(string)
	require.True(t, ok)

	recs.page.Next = nil
	second := meshCall(t, &fakePromotions{}, recs, tenderPrincipal, "GET", "/records?cursor="+next, "")

	assert.Equal(t, 200, second.status)
	assert.Equal(t, records.Position{Kind: records.KindVendor, After: rid(9)}, recs.from)
	assert.Nil(t, second.body["next_cursor"])
}

func TestTheRecordsReadRefusesACursorItDidNotIssueWith400(t *testing.T) {
	foreign := encodeCursor(position{NameKey: "trade", ID: rid(9)})
	noID := encodeCursor(position{NameKey: records.KindVendor})
	for name, cursor := range map[string]string{
		"not base64":           "***",
		"not JSON":             "bm90LWpzb24",
		"an unknown kind":      foreign,
		"no id":                noID,
		"a name key kind-less": encodeCursor(position{ID: rid(9)}),
		"too long":             strings.Repeat("a", maxCursor+1),
	} {
		t.Run(name, func(t *testing.T) {
			recs := &fakeRecords{}

			got := meshCall(t, &fakePromotions{}, recs, tenderPrincipal, "GET", "/records?cursor="+cursor, "")

			assert.Equal(t, 400, got.status)
			assert.Equal(t, "INVALID_CURSOR", errorCodeOf(got))
			assert.Empty(t, recs.calls)
		})
	}
}

func TestTheRecordsReadAnswersTheFailureOfTheService(t *testing.T) {
	recs := &fakeRecords{err: errcode.New(errcode.ServiceUnavailable, "")}

	got := meshCall(t, &fakePromotions{}, recs, tenderPrincipal, "GET", "/records", "")

	assert.Equal(t, 503, got.status)
}

func TestDeletionAnswers204WithNoBody(t *testing.T) {
	recs := &fakeRecords{}

	got := meshCall(t, &fakePromotions{}, recs, departurePrincipal, "DELETE", "/records", "")

	assert.Equal(t, 204, got.status)
	assert.Empty(t, got.raw)
	assert.Equal(t, []string{"delete"}, recs.calls)
	assert.Equal(t, meshTenant, recs.tenant)
}

func TestDeletionWithRowsLeftAnswers503AndWhenToRepeat(t *testing.T) {
	recs := &fakeRecords{err: errcode.New(errcode.ServiceUnavailable, "").WithRetryAfter(time.Second)}

	got := meshCall(t, &fakePromotions{}, recs, departurePrincipal, "DELETE", "/records", "")

	assert.Equal(t, 503, got.status)
	assert.Equal(t, "SERVICE_UNAVAILABLE", errorCodeOf(got))
	assert.Equal(t, "1", got.headers.Get("Retry-After"))
}
