package http

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/library"
	libsvc "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/library"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

var (
	libItem    = uuid.MustParse("00000000-0000-7000-8000-0000000000f5")
	libVersion = uuid.MustParse("00000000-0000-7000-8000-0000000000f6")
	libDept    = uuid.MustParse("00000000-0000-7000-8000-0000000000f7")
	libClient  = uuid.MustParse("00000000-0000-7000-8000-0000000000f8")
	libDoc     = uuid.MustParse("00000000-0000-7000-8000-0000000000f9")
	libOther   = uuid.MustParse("00000000-0000-7000-8000-0000000000fa")
)

// fakeLibrary records what a handler passed on and answers what the test set.
type fakeLibrary struct {
	calls    []string
	caller   identity.Identity
	key      write.Key
	draft    libsvc.Draft
	content  library.Content
	expected int
	id       uuid.UUID
	list     library.ListQuery
	versions library.VersionQuery
	expiry   library.ExpiryQuery

	result   libsvc.Result
	shown    libsvc.Shown
	page     libsvc.Page
	versPage libsvc.VersionPage
	expPage  libsvc.ExpiryPage
	err      error
}

func (f *fakeLibrary) note(op string, id identity.Identity) {
	f.calls = append(f.calls, op)
	f.caller = id
}

func (f *fakeLibrary) List(_ context.Context, id identity.Identity, q library.ListQuery) (libsvc.Page, error) {
	f.note("list", id)
	f.list = q
	return f.page, f.err
}

func (f *fakeLibrary) Get(_ context.Context, id identity.Identity, itemID uuid.UUID) (libsvc.Shown, error) {
	f.note("get", id)
	f.id = itemID
	return f.shown, f.err
}

func (f *fakeLibrary) Versions(_ context.Context, id identity.Identity, itemID uuid.UUID, q library.VersionQuery) (libsvc.VersionPage, error) {
	f.note("versions", id)
	f.id, f.versions = itemID, q
	return f.versPage, f.err
}

func (f *fakeLibrary) Expiring(_ context.Context, id identity.Identity, q library.ExpiryQuery) (libsvc.ExpiryPage, error) {
	f.note("expiring", id)
	f.expiry = q
	return f.expPage, f.err
}

func (f *fakeLibrary) Create(_ context.Context, id identity.Identity, key write.Key, d libsvc.Draft) (libsvc.Result, error) {
	f.note("create", id)
	f.key, f.draft = key, d
	return f.result, f.err
}

func (f *fakeLibrary) NewVersion(_ context.Context, id identity.Identity, key write.Key, itemID uuid.UUID, expected int, c library.Content) (libsvc.Result, error) {
	f.note("version", id)
	f.key, f.id, f.expected, f.content = key, itemID, expected, c
	return f.result, f.err
}

func (f *fakeLibrary) Retire(_ context.Context, id identity.Identity, key write.Key, itemID uuid.UUID, expected int) (libsvc.Result, error) {
	f.note("retire", id)
	f.key, f.id, f.expected = key, itemID, expected
	return f.result, f.err
}

func (f *fakeLibrary) Restore(_ context.Context, id identity.Identity, key write.Key, itemID uuid.UUID, expected int) (libsvc.Result, error) {
	f.note("restore", id)
	f.key, f.id, f.expected = key, itemID, expected
	return f.result, f.err
}

func libraryCall(svc LibraryService, method, path, body string, headers ...string) clientReply {
	return clientCall(engineOf(LibraryRoutes(svc)), method, path, body, headers...)
}

const (
	libraryPath = "/api/v1/library/items"
	itemPath    = libraryPath + "/00000000-0000-7000-8000-0000000000f5"
	expiryPath  = "/api/v1/work-lists/library-expiry"
)

func text(s string) *string { return &s }

func libEntry(mods ...func(*library.Entry)) library.Entry {
	e := library.Entry{
		Item: library.Item{
			ID: libItem, TenantID: clientTenant, Kind: library.KindPolicy, OwningDepartmentID: libDept, CurrentVersionNo: 2,
			ExpiresOn: "2031-01-01", CreatedAt: clientStamp, UpdatedAt: clientStamp,
		},
		Version: library.Version{
			ID: libVersion, TenantID: clientTenant, ItemID: libItem, No: 2, Title: "Safety policy", ValidUntil: text("2031-01-01"),
			DocumentIDs: []uuid.UUID{libDoc}, RecordedBy: libOther, CreatedAt: clientStamp,
		},
	}
	for _, m := range mods {
		m(&e)
	}
	return e
}

func TestLibraryItemBodyHasEveryFieldOfTheSchemaAndHoldsSummaryAndAnswer(t *testing.T) {
	svc := &fakeLibrary{shown: libsvc.Shown{
		Entry: libEntry(func(e *library.Entry) {
			e.Item.Kind, e.Item.ClientID = library.KindStandingQualification, &libClient
			e.Version.ValidUntil, e.Version.ReviewBy = nil, text("2030-01-01")
			e.Version.Retired = true
		}),
		Protected: library.Protected{Summary: text("sum")}, Expired: true,
	}}

	got := libraryCall(svc, "GET", itemPath, "")

	require.Equal(t, 200, got.status, got.body)
	assert.Equal(t, libItem, svc.id)
	assert.Equal(t, map[string]any{
		"id": libItem.String(), "kind": "standing_qualification", "owning_department_id": libDept.String(),
		"client_id": libClient.String(), "source_content_version_id": nil, "source_tender_id": nil, "retired": false,
		"expires_on": "2031-01-01", "expired": true,
		"version": map[string]any{
			"id": libVersion.String(), "item_id": libItem.String(), "version_no": float64(2), "title": "Safety policy",
			"summary": "sum", "answer_text": nil, "valid_until": nil, "review_by": "2030-01-01",
			"document_version_ids": []any{libDoc.String()}, "retired": true, "recorded_by_subject_id": libOther.String(),
			"created_at": "2030-05-06T07:08:09Z",
		},
	}, got.body)
}

func TestLibraryItemBodyOfAPromotedAnswerNamesItsSourceAndNeverHasANullDocumentList(t *testing.T) {
	src, tender := uuid.New(), uuid.New()
	svc := &fakeLibrary{shown: libsvc.Shown{Entry: libEntry(func(e *library.Entry) {
		e.Item.Kind, e.Item.SourceContentVersionID, e.Item.SourceTenderID = library.KindApprovedAnswer, &src, &tender
		e.Version.DocumentIDs = nil
	})}}

	got := libraryCall(svc, "GET", itemPath, "")

	assert.Equal(t, src.String(), got.body["source_content_version_id"])
	assert.Equal(t, tender.String(), got.body["source_tender_id"])
	assert.Equal(t, []any{}, got.body["version"].(map[string]any)["document_version_ids"])
}

func TestLibraryItemIdMustBeAUUID(t *testing.T) {
	for _, c := range []struct{ method, path, body string }{
		{"GET", libraryPath + "/x", ""},
		{"GET", libraryPath + "/x/versions", ""},
		{"POST", libraryPath + "/x/versions", `{}`},
		{"POST", libraryPath + "/x/retire", `{"expected_version_no":1}`},
		{"POST", libraryPath + "/x/restore", `{"expected_version_no":1}`},
	} {
		t.Run(c.method+" "+c.path, func(t *testing.T) {
			svc := &fakeLibrary{}

			got := libraryCall(svc, c.method, c.path, c.body, keyHeader, "key-00001")

			assert.Equal(t, 400, got.status)
			assert.Contains(t, got.fields(), "item_id")
			assert.Empty(t, svc.calls)
		})
	}
}

func TestLibraryItemIdAcceptsEveryFormTheUUIDParserReads(t *testing.T) {
	forms := map[string]string{
		"32 hex digits": strings.ReplaceAll(libItem.String(), "-", ""),
		"braces":        "{" + libItem.String() + "}",
		"urn prefix":    "urn:uuid:" + libItem.String(),
	}
	for name, id := range forms {
		t.Run(name, func(t *testing.T) {
			svc := &fakeLibrary{shown: libsvc.Shown{Entry: libEntry()}}

			got := libraryCall(svc, "GET", libraryPath+"/"+id, "")

			require.Equal(t, 200, got.status, got.body)
			assert.Equal(t, libItem, svc.id)
			assert.Equal(t, libItem.String(), got.body["id"])
		})
	}
}

func TestLibraryVersionListOfAMissingItemWithALimitOfZeroIsAValidationFailureNotANotFound(t *testing.T) {
	svc := &fakeLibrary{err: errcode.New(errcode.LibraryItemNotFound, "")}

	got := libraryCall(svc, "GET", itemPath+"/versions?limit=0", "")

	assert.Equal(t, 400, got.status)
	assert.Equal(t, "VALIDATION_FAILED", got.code())
	assert.Equal(t, []string{"limit"}, got.fields())
	assert.Empty(t, svc.calls)
}

func TestLibraryWritesAnswerADatabaseFailureAsInternalError(t *testing.T) {
	for name, c := range map[string]struct{ path, body string }{
		"a new version": {itemPath + "/versions", `{"expected_version_no":1,"title":"T","review_by":"2031-01-01"}`},
		"a retire":      {itemPath + "/retire", `{"expected_version_no":1}`},
		"a restore":     {itemPath + "/restore", `{"expected_version_no":1}`},
	} {
		t.Run(name, func(t *testing.T) {
			got := libraryCall(&fakeLibrary{err: errors.New("connection reset")}, "POST", c.path, c.body, keyHeader, "key-00001")

			assert.Equal(t, 500, got.status, got.body)
			assert.Equal(t, "INTERNAL_ERROR", got.code())
		})
	}
}

func TestLibraryListLeavesOutSummaryAndAnswerAndPagesWithACursor(t *testing.T) {
	next := libraryNext
	svc := &fakeLibrary{page: libsvc.Page{Items: []libsvc.Shown{{Entry: libEntry()}}, Next: &next}}
	dept, cl := libDept, libClient
	before := "2031-02-03"

	got := libraryCall(svc, "GET", libraryPath+"?kind=policy&department_id="+libDept.String()+"&client_id="+libClient.String()+
		"&title_prefix=Saf&expiring_before="+before+"&include_retired=true&limit=7", "")

	require.Equal(t, 200, got.status, got.body)
	assert.Equal(t, library.ListQuery{
		Kind: "policy", DepartmentID: &dept, ClientID: &cl, TitlePrefix: "Saf", ExpiringBefore: &before, IncludeRetired: true, Limit: 7,
	}, svc.list)
	items := got.body["items"].([]any)
	require.Len(t, items, 1)
	version := items[0].(map[string]any)["version"].(map[string]any)
	assert.NotContains(t, version, "summary")
	assert.NotContains(t, version, "answer_text")
	cursor, ok := got.body["next_cursor"].(string)
	require.True(t, ok)

	svc.page = libsvc.Page{}
	got = libraryCall(svc, "GET", libraryPath+"?cursor="+cursor, "")

	assert.Equal(t, 200, got.status)
	require.NotNil(t, svc.list.After)
	assert.Equal(t, next, *svc.list.After)
	assert.Equal(t, 50, svc.list.Limit)
	assert.Nil(t, got.body["next_cursor"])
	assert.Equal(t, []any{}, got.body["items"])
}

var libraryNext = uuid.MustParse("00000000-0000-7000-8000-0000000000fb")

func TestLibraryListRefusesAQueryThatBreaksTheSchema(t *testing.T) {
	cases := []struct{ name, query, field string }{
		{"a kind that is not one", "kind=template", "kind"},
		{"a department that is no uuid", "department_id=x", "department_id"},
		{"a client that is no uuid", "client_id=x", "client_id"},
		{"a date that is no date", "expiring_before=tomorrow", "expiring_before"},
		{"a date without zeros", "expiring_before=2031-1-1", "expiring_before"},
		{"a flag that is no boolean", "include_retired=yes", "include_retired"},
		{"a limit of 0", "limit=0", "limit"},
		{"a prefix of 301", "title_prefix=" + strings.Repeat("a", 301), "title_prefix"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := &fakeLibrary{}

			got := libraryCall(svc, "GET", libraryPath+"?"+c.query, "")

			assert.Equal(t, 400, got.status)
			assert.Contains(t, got.fields(), c.field)
			assert.Empty(t, svc.calls)
		})
	}
}

func cursorOf(v any) string {
	raw, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func TestLibraryCursorsThatAreNotTheirOwnAreInvalid(t *testing.T) {
	cases := []struct{ name, path string }{
		{"a list cursor that is no cursor", libraryPath + "?cursor=%21%21"},
		{"a list cursor that names a key", libraryPath + "?cursor=" + cursorOf(map[string]any{"k": "x", "i": libItem})},
		{"a list cursor without an id", libraryPath + "?cursor=" + cursorOf(map[string]any{"k": ""})},
		{"a version cursor that is no cursor", itemPath + "/versions?cursor=%21%21"},
		{"a version cursor of no number", itemPath + "/versions?cursor=" + cursorOf(map[string]any{"k": "x", "i": libItem})},
		{"a version cursor of number 0", itemPath + "/versions?cursor=" + cursorOf(map[string]any{"k": "0", "i": libItem})},
		{"a version cursor of another item", itemPath + "/versions?cursor=" + cursorOf(map[string]any{"k": "2", "i": libOther})},
		{"an expiry cursor that is no cursor", expiryPath + "?cursor=%21%21"},
		{"an expiry cursor of no date", expiryPath + "?cursor=" + cursorOf(map[string]any{"k": "soon", "i": libItem})},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := &fakeLibrary{}

			got := libraryCall(svc, "GET", c.path, "")

			assert.Equal(t, "INVALID_CURSOR", got.code())
			assert.Empty(t, svc.calls)
		})
	}
}

func TestLibraryVersionListHoldsSummaryAndAnswerAndPagesByNumber(t *testing.T) {
	no := 2
	svc := &fakeLibrary{versPage: libsvc.VersionPage{
		Items: []libsvc.VersionShown{{Version: libEntry().Version, Protected: library.Protected{AnswerText: text("We comply.")}}},
		Next:  &no,
	}}

	got := libraryCall(svc, "GET", itemPath+"/versions?limit=1", "")

	require.Equal(t, 200, got.status, got.body)
	assert.Equal(t, libItem, svc.id)
	assert.Equal(t, library.VersionQuery{Limit: 1}, svc.versions)
	items := got.body["items"].([]any)
	require.Len(t, items, 1)
	assert.Equal(t, map[string]any{"summary": nil, "answer_text": "We comply."}, map[string]any{
		"summary": items[0].(map[string]any)["summary"], "answer_text": items[0].(map[string]any)["answer_text"],
	})
	cursor, ok := got.body["next_cursor"].(string)
	require.True(t, ok)

	svc.versPage = libsvc.VersionPage{}
	got = libraryCall(svc, "GET", itemPath+"/versions?cursor="+cursor, "")

	assert.Equal(t, 200, got.status)
	require.NotNil(t, svc.versions.After)
	assert.Equal(t, 2, *svc.versions.After)
	assert.Equal(t, []any{}, got.body["items"])
	assert.Nil(t, got.body["next_cursor"])
}

func TestLibraryVersionListRefusesALimitOutOfRange(t *testing.T) {
	svc := &fakeLibrary{}

	got := libraryCall(svc, "GET", itemPath+"/versions?limit=101", "")

	assert.Equal(t, 400, got.status)
	assert.Contains(t, got.fields(), "limit")
	assert.Empty(t, svc.calls)
}

func TestLibraryExpiryListNamesTheItemsAndPagesByDateAndId(t *testing.T) {
	pos := library.ExpiryPosition{ExpiresOn: "2031-01-01", ItemID: libItem}
	svc := &fakeLibrary{expPage: libsvc.ExpiryPage{Items: []libsvc.Shown{{Entry: libEntry(), Expired: true}}, Next: &pos}}

	got := libraryCall(svc, "GET", expiryPath+"?limit=3", "")

	require.Equal(t, 200, got.status, got.body)
	assert.Equal(t, 3, svc.expiry.Limit)
	assert.Equal(t, []any{map[string]any{
		"item_id": libItem.String(), "kind": "policy", "owning_department_id": libDept.String(), "title": "Safety policy",
		"version_no": float64(2), "expires_on": "2031-01-01", "expired": true,
	}}, got.body["items"])
	cursor, ok := got.body["next_cursor"].(string)
	require.True(t, ok)

	svc.expPage = libsvc.ExpiryPage{}
	got = libraryCall(svc, "GET", expiryPath+"?cursor="+cursor, "")

	assert.Equal(t, 200, got.status)
	assert.Equal(t, &pos, svc.expiry.After)
	assert.Equal(t, []any{}, got.body["items"])
}

func TestLibraryExpiryListRefusesALimitOutOfRange(t *testing.T) {
	got := libraryCall(&fakeLibrary{}, "GET", expiryPath+"?limit=0", "")

	assert.Equal(t, 400, got.status)
	assert.Contains(t, got.fields(), "limit")
}

func TestLibraryReadsAnswerTheServiceError(t *testing.T) {
	for _, path := range []string{libraryPath, itemPath, itemPath + "/versions", expiryPath} {
		t.Run(path, func(t *testing.T) {
			svc := &fakeLibrary{err: errcode.New(errcode.LibraryItemNotFound, "")}

			got := libraryCall(svc, "GET", path, "")

			assert.Equal(t, 404, got.status)
			assert.Equal(t, "LIBRARY_ITEM_NOT_FOUND", got.code())
		})
	}
}

func TestLibraryCreatePassesTheDraftTrimsTheTitleAndAnswers201(t *testing.T) {
	svc := &fakeLibrary{result: libsvc.Result{Shown: libsvc.Shown{Entry: libEntry(), Protected: library.Protected{Summary: text("s")}}}}

	got := libraryCall(svc, "POST", libraryPath,
		fmt.Sprintf(`{"kind":"standing_qualification","owning_department_id":%q,"client_id":%q,"title":"  Safety  ","summary":"s",`+
			`"valid_until":"2031-01-01","document_version_ids":[%q]}`, libDept, libClient, libDoc), keyHeader, "key-00001")

	require.Equal(t, 201, got.status, got.body)
	assert.Empty(t, got.headers.Get("Idempotent-Replayed"))
	assert.Equal(t, "key-00001", svc.key.Value)
	assert.Equal(t, libsvc.Draft{
		Kind: library.KindStandingQualification, DepartmentID: libDept, ClientID: &libClient,
		Content: library.Content{Title: "Safety", Summary: text("s"), ValidUntil: text("2031-01-01"), DocumentIDs: []uuid.UUID{libDoc}},
	}, svc.draft)
	assert.Equal(t, "s", got.body["version"].(map[string]any)["summary"])
	assert.Equal(t, clientUser, svc.caller.UserID)
}

func TestLibraryWritesMarkAReplay(t *testing.T) {
	cases := []struct{ name, path, body string }{
		{"create", libraryPath, `{"kind":"policy","owning_department_id":"` + libDept.String() + `","title":"T","review_by":"2031-01-01"}`},
		{"version", itemPath + "/versions", `{"expected_version_no":2,"title":"T","review_by":"2031-01-01"}`},
		{"retire", itemPath + "/retire", `{"expected_version_no":2}`},
		{"restore", itemPath + "/restore", `{"expected_version_no":2}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := &fakeLibrary{result: libsvc.Result{Shown: libsvc.Shown{Entry: libEntry()}, Replayed: true}}

			got := libraryCall(svc, "POST", c.path, c.body, keyHeader, "key-00001")

			assert.Equal(t, 201, got.status, got.body)
			assert.Equal(t, "true", got.headers.Get("Idempotent-Replayed"))
		})
	}
}

func TestLibraryCreateRefusesABodyThatBreaksTheSchema(t *testing.T) {
	ok := func(extra string) string {
		return `{"kind":"policy","owning_department_id":"` + libDept.String() + `","title":"T","valid_until":"2031-01-01"` + extra + `}`
	}
	docs := make([]string, 21)
	for i := range docs {
		docs[i] = `"` + uuid.NewString() + `"`
	}
	cases := []struct{ name, body, field string }{
		{"no kind", `{"owning_department_id":"` + libDept.String() + `","title":"T","valid_until":"2031-01-01"}`, "kind"},
		{"a kind that is not one", strings.Replace(ok(""), `"policy"`, `"template"`, 1), "kind"},
		{"no department", `{"kind":"policy","title":"T","valid_until":"2031-01-01"}`, "owning_department_id"},
		{"a department that is no uuid", strings.Replace(ok(""), libDept.String(), "x", 1), "owning_department_id"},
		{"no title", `{"kind":"policy","owning_department_id":"` + libDept.String() + `","valid_until":"2031-01-01"}`, "title"},
		{"a blank title", strings.Replace(ok(""), `"T"`, `"   "`, 1), "title"},
		{"a title of 301 characters", strings.Replace(ok(""), `"T"`, `"`+strings.Repeat("a", 301)+`"`, 1), "title"},
		{"a summary of 2001 characters", ok(`,"summary":"` + strings.Repeat("a", 2001) + `"`), "summary"},
		{"an answer of 50001 characters", ok(`,"answer_text":"` + strings.Repeat("a", 50001) + `"`), "answer_text"},
		{"a validity end that is no date", strings.Replace(ok(""), "2031-01-01", "soon", 1), "valid_until"},
		{"a review date that is no date", ok(`,"review_by":"2031-1-1"`), "review_by"},
		{"21 documents", ok(`,"document_version_ids":[` + strings.Join(docs, ",") + `]`), "document_version_ids"},
		{"a document that is no uuid", ok(`,"document_version_ids":["x"]`), "document_version_ids"},
		{"an unknown field", ok(`,"source_content_version_id":"` + libDoc.String() + `"`), "source_content_version_id"},
		{"a control character in the summary", ok(`,"summary":"a\u0000b"`), "summary"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := &fakeLibrary{}

			got := libraryCall(svc, "POST", libraryPath, c.body, keyHeader, "key-00001")

			assert.Equal(t, 400, got.status, got.body)
			assert.Equal(t, "VALIDATION_FAILED", got.code())
			assert.Contains(t, got.fields(), c.field)
			assert.Empty(t, svc.calls)
		})
	}
}

func TestLibraryCreateAcceptsAnEmptySummaryAndTwentyDocuments(t *testing.T) {
	docs := make([]string, 20)
	for i := range docs {
		docs[i] = `"` + uuid.NewString() + `"`
	}
	svc := &fakeLibrary{result: libsvc.Result{Shown: libsvc.Shown{Entry: libEntry()}}}

	got := libraryCall(svc, "POST", libraryPath, `{"kind":"policy","owning_department_id":"`+libDept.String()+
		`","title":"T","summary":"","valid_until":"2031-01-01","document_version_ids":[`+strings.Join(docs, ",")+`]}`, keyHeader, "key-00001")

	require.Equal(t, 201, got.status, got.body)
	assert.Equal(t, text(""), svc.draft.Content.Summary)
	assert.Len(t, svc.draft.Content.DocumentIDs, 20)
}

func TestLibraryWritesRefuseARequestWithoutAKeyOrOfTheWrongShape(t *testing.T) {
	cases := []struct {
		name, method, path, body string
		headers                  []string
		status                   int
		code                     string
	}{
		{"a create without a key", "POST", libraryPath, `{}`, nil, 400, "VALIDATION_FAILED"},
		{"a create with a short key", "POST", libraryPath, `{}`, []string{keyHeader, "1234567"}, 400, "VALIDATION_FAILED"},
		{"a create that is not JSON", "POST", libraryPath, `{`, []string{keyHeader, "key-00001"}, 400, "VALIDATION_FAILED"},
		{"a create that is not application/json", "POST", libraryPath, `{}`, []string{keyHeader, "key-00001", "Content-Type", "text/plain"}, 415, "UNSUPPORTED_MEDIA_TYPE"},
		{"a version without a key", "POST", itemPath + "/versions", `{}`, nil, 400, "VALIDATION_FAILED"},
		{"a retire without a key", "POST", itemPath + "/retire", `{"expected_version_no":1}`, nil, 400, "VALIDATION_FAILED"},
		{"a restore without a key", "POST", itemPath + "/restore", `{"expected_version_no":1}`, nil, 400, "VALIDATION_FAILED"},
		{"a retire that is not JSON", "POST", itemPath + "/retire", `{`, []string{keyHeader, "key-00001"}, 400, "VALIDATION_FAILED"},
		{"a retire with an unknown field", "POST", itemPath + "/retire", `{"expected_version_no":1,"x":1}`, []string{keyHeader, "key-00001"}, 400, "VALIDATION_FAILED"},
		{"a version that is not JSON", "POST", itemPath + "/versions", `{`, []string{keyHeader, "key-00001"}, 400, "VALIDATION_FAILED"},
		{"a retire that is not application/json", "POST", itemPath + "/retire", `{}`, []string{keyHeader, "key-00001", "Content-Type", "text/plain"}, 415, "UNSUPPORTED_MEDIA_TYPE"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := &fakeLibrary{}

			got := libraryCall(svc, c.method, c.path, c.body, c.headers...)

			assert.Equal(t, c.status, got.status, got.body)
			assert.Equal(t, c.code, got.code())
			assert.Empty(t, svc.calls)
		})
	}
}

func TestLibraryNewVersionPassesTheNumberAndTheContent(t *testing.T) {
	svc := &fakeLibrary{result: libsvc.Result{Shown: libsvc.Shown{Entry: libEntry()}}}

	got := libraryCall(svc, "POST", itemPath+"/versions",
		`{"expected_version_no":3,"title":" New ","answer_text":"a","review_by":"2031-06-30"}`, keyHeader, "key-00001")

	require.Equal(t, 201, got.status, got.body)
	assert.Equal(t, libItem, svc.id)
	assert.Equal(t, 3, svc.expected)
	assert.Equal(t, library.Content{Title: "New", AnswerText: text("a"), ReviewBy: text("2031-06-30")}, svc.content)
	assert.Equal(t, "key-00001", svc.key.Value)
}

func TestLibraryNewVersionRefusesABodyThatBreaksTheSchema(t *testing.T) {
	cases := []struct{ name, body, field string }{
		{"no number", `{"title":"T","valid_until":"2031-01-01"}`, "expected_version_no"},
		{"a number of 0", `{"expected_version_no":0,"title":"T","valid_until":"2031-01-01"}`, "expected_version_no"},
		{"no title", `{"expected_version_no":1,"valid_until":"2031-01-01"}`, "title"},
		{"a kind, which an item never changes", `{"expected_version_no":1,"title":"T","kind":"cv"}`, "kind"},
		{"a bad date", `{"expected_version_no":1,"title":"T","valid_until":"x"}`, "valid_until"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := &fakeLibrary{}

			got := libraryCall(svc, "POST", itemPath+"/versions", c.body, keyHeader, "key-00001")

			assert.Equal(t, 400, got.status, got.body)
			assert.Contains(t, got.fields(), c.field)
			assert.Empty(t, svc.calls)
		})
	}
}

func TestLibraryRetireAndRestorePassTheNumber(t *testing.T) {
	for _, op := range []string{"retire", "restore"} {
		t.Run(op, func(t *testing.T) {
			svc := &fakeLibrary{result: libsvc.Result{Shown: libsvc.Shown{Entry: libEntry()}}}

			got := libraryCall(svc, "POST", itemPath+"/"+op, `{"expected_version_no":4}`, keyHeader, "key-00001")

			require.Equal(t, 201, got.status, got.body)
			assert.Equal(t, []string{op}, svc.calls)
			assert.Equal(t, libItem, svc.id)
			assert.Equal(t, 4, svc.expected)
			assert.Equal(t, "key-00001", svc.key.Value)
		})
	}
}

func TestLibraryRetireAndRestoreRefuseANumberBelowOne(t *testing.T) {
	for _, body := range []string{`{}`, `{"expected_version_no":0}`, `{"expected_version_no":null}`} {
		svc := &fakeLibrary{}

		got := libraryCall(svc, "POST", itemPath+"/retire", body, keyHeader, "key-00001")

		assert.Equal(t, 400, got.status, body)
		assert.Contains(t, got.fields(), "expected_version_no")
		assert.Empty(t, svc.calls)
	}
}

func TestLibraryWritesAnswerTheServiceError(t *testing.T) {
	cases := []struct {
		name, path, body string
		err              error
		status           int
		code             string
	}{
		{"a create of a validity that is missing", libraryPath, `{"kind":"policy","owning_department_id":"` + libDept.String() + `","title":"T"}`,
			errcode.New(errcode.LibraryValidityRequired, ""), 422, "LIBRARY_VALIDITY_REQUIRED"},
		{"a create naming a document still being scanned", libraryPath, `{"kind":"policy","owning_department_id":"` + libDept.String() + `","title":"T","review_by":"2031-01-01"}`,
			errcode.New(errcode.DocumentScanPending, "").With("document_version_ids", []string{libDoc.String()}), 409, "DOCUMENT_SCAN_PENDING"},
		{"a version at a stale number", itemPath + "/versions", `{"expected_version_no":1,"title":"T","review_by":"2031-01-01"}`,
			errcode.New(errcode.OptimisticLockConflict, "").With("current_version_no", 3), 409, "OPTIMISTIC_LOCK_CONFLICT"},
		{"a retire of a retired item", itemPath + "/retire", `{"expected_version_no":1}`, errcode.New(errcode.LibraryItemRetired, ""), 409, "LIBRARY_ITEM_RETIRED"},
		{"a restore of an item that is open", itemPath + "/restore", `{"expected_version_no":1}`, errcode.New(errcode.LibraryItemNotRetired, ""), 409, "LIBRARY_ITEM_NOT_RETIRED"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := libraryCall(&fakeLibrary{err: c.err}, "POST", c.path, c.body, keyHeader, "key-00001")

			assert.Equal(t, c.status, got.status, got.body)
			assert.Equal(t, c.code, got.code())
		})
	}
}

func TestLibraryBodiesCarryTheTimestampOfTheVersionInUTC(t *testing.T) {
	at := time.Date(2030, 5, 6, 9, 8, 9, 0, time.FixedZone("east", 2*3600))
	b := bodyOfVersion(library.Version{CreatedAt: at.UTC()}, nil)

	raw, err := json.Marshal(b)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"created_at":"2030-05-06T07:08:09Z"`)
	assert.NotContains(t, string(raw), "summary")
}
