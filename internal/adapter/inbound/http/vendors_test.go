package http

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/contact"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/vendor"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/vendors"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

var (
	vendorRow   = uuid.MustParse("00000000-0000-7000-8000-0000000000f3")
	vendorTrade = uuid.MustParse("00000000-0000-7000-8000-0000000000e4")
	vendorDoc   = uuid.MustParse("00000000-0000-7000-8000-0000000000f4")
)

// fakeVendors records what a handler passed on and answers what the test set.
type fakeVendors struct {
	calls   []string
	caller  identity.Identity
	key     write.Key
	fields  vendor.Fields
	version int64
	id      uuid.UUID
	query   vendor.ListQuery

	result vendors.Result
	page   vendors.Page
	err    error
}

func (f *fakeVendors) note(op string, id identity.Identity) {
	f.calls = append(f.calls, op)
	f.caller = id
}

func (f *fakeVendors) List(_ context.Context, id identity.Identity, q vendor.ListQuery) (vendors.Page, error) {
	f.note("list", id)
	f.query = q
	return f.page, f.err
}

func (f *fakeVendors) Get(_ context.Context, id identity.Identity, vendorID uuid.UUID) (vendors.Result, error) {
	f.note("get", id)
	f.id = vendorID
	return f.result, f.err
}

func (f *fakeVendors) Create(_ context.Context, id identity.Identity, key write.Key, fields vendor.Fields) (vendors.Result, error) {
	f.note("create", id)
	f.key, f.fields = key, fields
	return f.result, f.err
}

func (f *fakeVendors) Update(_ context.Context, id identity.Identity, vendorID uuid.UUID, version int64, fields vendor.Fields) (vendors.Result, error) {
	f.note("update", id)
	f.id, f.version, f.fields = vendorID, version, fields
	return f.result, f.err
}

func (f *fakeVendors) Archive(_ context.Context, id identity.Identity, vendorID uuid.UUID, version int64) (vendors.Result, error) {
	f.note("archive", id)
	f.id, f.version = vendorID, version
	return f.result, f.err
}

func (f *fakeVendors) Restore(_ context.Context, id identity.Identity, vendorID uuid.UUID, version int64) (vendors.Result, error) {
	f.note("restore", id)
	f.id, f.version = vendorID, version
	return f.result, f.err
}

type vendorCaller struct{ e *gin.Engine }

func vendorEngine(svc VendorService) vendorCaller {
	return vendorCaller{e: engineOf(VendorRoutes(svc))}
}

func (c vendorCaller) call(method, path, body string, headers ...string) clientReply {
	return clientCall(c.e, method, path, body, headers...)
}

func vendorOf(mods ...func(*vendor.Vendor)) vendor.Vendor {
	v := vendor.Vendor{
		ID: vendorRow, TenantID: clientTenant, Name: "Acme", RecordVersion: 3, CreatedAt: clientStamp, UpdatedAt: clientStamp,
	}
	for _, m := range mods {
		m(&v)
	}
	return v
}

const vendorsPath = "/api/v1/vendors"

func TestVendorCreateAnswersTheVendorWithItsContactsAndTrimsItsName(t *testing.T) {
	notes := "pays late"
	svc := &fakeVendors{result: vendors.Result{
		Vendor: vendorOf(func(v *vendor.Vendor) {
			erp, until := "ERP-1", "2031-02-03"
			v.ERPReference, v.PrequalifiedUntil = &erp, &until
			v.Trades = []vendor.TradeRef{{ID: vendorTrade, Name: "Civil", Retired: true}}
			v.ClientApprovals = map[string]string{clientRow.String(): vendor.Approved}
			v.DocumentIDs = []uuid.UUID{vendorDoc}
		}),
		Protected: &vendor.Protected{Contacts: []contact.Contact{{Name: "Ann", Email: "ann@acme.example"}}, Notes: &notes},
	}}

	got := vendorEngine(svc).call("POST", vendorsPath, `{"name":"  Acme  "}`, keyHeader, "key-00001")

	assert.Equal(t, 201, got.status)
	assert.Empty(t, got.headers.Get("Idempotent-Replayed"))
	assert.Equal(t, map[string]any{
		"id": vendorRow.String(), "name": "Acme", "erp_reference": "ERP-1", "prequalified_until": "2031-02-03",
		"trades":                        []any{map[string]any{"id": vendorTrade.String(), "name": "Civil", "retired": true}},
		"client_approvals":              map[string]any{clientRow.String(): "approved"},
		"prequalification_document_ids": []any{vendorDoc.String()},
		"contacts":                      []any{map[string]any{"name": "Ann", "email": "ann@acme.example"}},
		"notes":                         "pays late", "archived_at": nil, "record_version": float64(3),
		"created_at": "2030-05-06T07:08:09Z", "updated_at": "2030-05-06T07:08:09Z",
	}, got.body)
	assert.Equal(t, []string{"create"}, svc.calls)
	assert.Equal(t, "Acme", *svc.fields.Name.Value)
	assert.Equal(t, "key-00001", svc.key.Value)
	assert.NotEmpty(t, svc.key.Fingerprint)
}

func TestAVendorOfAReaderWithoutContactRightsHasNoContactsAndNoNotesAndEmptyListsNotNull(t *testing.T) {
	svc := &fakeVendors{result: vendors.Result{Vendor: vendorOf()}}

	got := vendorEngine(svc).call("GET", vendorsPath+"/"+vendorRow.String(), "")

	assert.Equal(t, 200, got.status)
	assert.NotContains(t, got.body, "contacts")
	assert.NotContains(t, got.body, "notes")
	assert.Equal(t, []any{}, got.body["trades"])
	assert.Equal(t, map[string]any{}, got.body["client_approvals"])
	assert.Equal(t, []any{}, got.body["prequalification_document_ids"])
	assert.Equal(t, vendorRow, svc.id)
}

func TestAVendorWithAnEmptyObjectShowsEmptyContactsToAReader(t *testing.T) {
	svc := &fakeVendors{result: vendors.Result{Vendor: vendorOf(), Protected: &vendor.Protected{}}}

	got := vendorEngine(svc).call("GET", vendorsPath+"/"+vendorRow.String(), "")

	assert.Equal(t, []any{}, got.body["contacts"])
	assert.Contains(t, got.body, "notes", "a reader of notes sees that there are none")
	assert.Nil(t, got.body["notes"])
}

func TestVendorCreateRepeatAnswers201WithTheReplayHeader(t *testing.T) {
	svc := &fakeVendors{result: vendors.Result{Vendor: vendorOf(), Replayed: true}}

	got := vendorEngine(svc).call("POST", vendorsPath, `{"name":"Acme"}`, keyHeader, "key-00001")

	assert.Equal(t, 201, got.status)
	assert.Equal(t, "true", got.headers.Get("Idempotent-Replayed"))
}

func TestVendorCreateAcceptsEveryLimitOfTheSchema(t *testing.T) {
	ids := make([]string, 0, 50)
	for range 50 {
		ids = append(ids, `"`+uuid.NewString()+`"`)
	}
	docs := make([]string, 0, 20)
	for range 20 {
		docs = append(docs, `"`+uuid.NewString()+`"`)
	}
	contacts := make([]string, 0, 50)
	for i := range 50 {
		contacts = append(contacts, fmt.Sprintf(`{"name":"N","email":"n%d@acme.example"}`, i))
	}
	body := fmt.Sprintf(`{"name":"%s","erp_reference":"%s","notes":"%s","trade_ids":[%s],"prequalification_document_ids":[%s],"contacts":[%s],`+
		`"client_approvals":{"%s":"pending_prequalification","not-a-uuid":"not_approved"},"prequalified_until":"2031-12-31"}`,
		strings.Repeat("é", 200), strings.Repeat("e", 100), strings.Repeat("n", 4000), strings.Join(ids, ","), strings.Join(docs, ","),
		strings.Join(contacts, ","), clientRow)
	svc := &fakeVendors{result: vendors.Result{Vendor: vendorOf()}}

	got := vendorEngine(svc).call("POST", vendorsPath, body, keyHeader, "key-00001")

	assert.Equal(t, 201, got.status, got.body)
	assert.Len(t, []rune(*svc.fields.Name.Value), 200)
}

func TestVendorCreateAndUpdateAcceptAnEmptyErpReferenceAndEmptyNotesAsTheSchemaAllows(t *testing.T) {
	svc := &fakeVendors{result: vendors.Result{Vendor: vendorOf()}}

	got := vendorEngine(svc).call("POST", vendorsPath, `{"name":"Acme","erp_reference":"","notes":""}`, keyHeader, "key-00001")

	assert.Equal(t, 201, got.status)
	assert.Equal(t, "", *svc.fields.ERPReference.Value)
}

func TestVendorWritesRefuseABodyThatBreaksTheSchema(t *testing.T) {
	cases := []struct {
		name, body, field string
	}{
		{"no name", `{}`, "name"},
		{"an empty name", `{"name":""}`, "name"},
		{"a name of spaces", `{"name":"   "}`, "name"},
		{"a null name", `{"name":null}`, "name"},
		{"a name of 201 characters", `{"name":"` + strings.Repeat("a", 201) + `"}`, "name"},
		{"an erp reference of 101", `{"name":"A","erp_reference":"` + strings.Repeat("e", 101) + `"}`, "erp_reference"},
		{"notes of 4001", `{"name":"A","notes":"` + strings.Repeat("n", 4001) + `"}`, "notes"},
		{"notes that are not text", `{"name":"A","notes":5}`, "notes"},
		{"a null trade list", `{"name":"A","trade_ids":null}`, "trade_ids"},
		{"51 trades", `{"name":"A","trade_ids":[` + strings.TrimSuffix(strings.Repeat(`"`+uuid.NewString()+`",`, 51), ",") + `]}`, "trade_ids"},
		{"a trade that is no uuid", `{"name":"A","trade_ids":["x"]}`, "trade_ids"},
		{"a null document list", `{"name":"A","prequalification_document_ids":null}`, "prequalification_document_ids"},
		{"21 documents", `{"name":"A","prequalification_document_ids":[` + strings.TrimSuffix(strings.Repeat(`"`+uuid.NewString()+`",`, 21), ",") + `]}`, "prequalification_document_ids"},
		{"a null contact list", `{"name":"A","contacts":null}`, "contacts"},
		{"51 contacts", `{"name":"A","contacts":[` + strings.TrimSuffix(strings.Repeat(`{"name":"N","email":"a@b.example"},`, 51), ",") + `]}`, "contacts"},
		{"a contact without an email", `{"name":"A","contacts":[{"name":"N"}]}`, "contacts[0].email"},
		{"two contacts of one address", `{"name":"A","contacts":[{"name":"N","email":"a@b.example"},{"name":"M","email":" A@B.example"}]}`, "contacts[1].email"},
		{"a contact without a name", `{"name":"A","contacts":[{"email":"a@b.example"}]}`, "contacts[0].name"},
		{"a contact with an invalid email", `{"name":"A","contacts":[{"name":"N","email":"not-an-address"}]}`, "contacts[0].email"},
		{"a contact name of 201", `{"name":"A","contacts":[{"name":"` + strings.Repeat("n", 201) + `","email":"a@b.example"}]}`, "contacts[0].name"},
		{"a contact email of 321", `{"name":"A","contacts":[{"name":"N","email":"` + strings.Repeat("a", 317) + `@b.x"}]}`, "contacts[0].email"},
		{"a contact phone of 51", `{"name":"A","contacts":[{"name":"N","email":"a@b.example","phone":"` + strings.Repeat("1", 51) + `"}]}`, "contacts[0].phone"},
		{"a contact role of 101", `{"name":"A","contacts":[{"name":"N","email":"a@b.example","role":"` + strings.Repeat("r", 101) + `"}]}`, "contacts[0].role"},
		{"a key outside the schema in a contact", `{"name":"A","contacts":[{"name":"N","email":"a@b.example","fax":"1"}]}`, "fax"},
		{"a status outside the three", `{"name":"A","client_approvals":{"` + uuid.NewString() + `":"maybe"}}`, "client_approvals"},
		{"null approvals", `{"name":"A","client_approvals":null}`, "client_approvals"},
		{"a date that is not a date", `{"name":"A","prequalified_until":"2031-02-30"}`, "prequalified_until"},
		{"a date with a time", `{"name":"A","prequalified_until":"2031-02-03T00:00:00Z"}`, "prequalified_until"},
		{"a field outside the schema", `{"name":"A","colour":"red"}`, "colour"},
		{"the version of an edit", `{"name":"A","record_version":1}`, "record_version"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := &fakeVendors{}

			got := vendorEngine(svc).call("POST", vendorsPath, c.body, keyHeader, "key-00001")

			assert.Equal(t, 400, got.status, got.body)
			assert.Equal(t, "VALIDATION_FAILED", got.code())
			assert.Contains(t, got.fields(), c.field)
			assert.Empty(t, svc.calls)
		})
	}
}

func TestVendorCreateListsEveryFailingFieldOfOneBodyTogether(t *testing.T) {
	svc := &fakeVendors{}
	body := `{"name":"","erp_reference":"` + strings.Repeat("e", 101) + `","notes":"` + strings.Repeat("n", 4001) + `",` +
		`"client_approvals":{"` + uuid.NewString() + `":"maybe"},"prequalified_until":"2031-02-30","contacts":[{"name":"N"}]}`

	got := vendorEngine(svc).call("POST", vendorsPath, body, keyHeader, "key-00001")

	assert.Equal(t, 400, got.status)
	assert.Equal(t, "VALIDATION_FAILED", got.code())
	assert.ElementsMatch(t, []string{"name", "erp_reference", "notes", "client_approvals", "prequalified_until", "contacts[0].email"}, got.fields())
	assert.Empty(t, svc.calls)
}

func TestVendorUpdateRefusesABodyThatBreaksTheSchemaAndAcceptsAnEmptyOne(t *testing.T) {
	cases := []struct {
		name, body, field string
	}{
		{"a name of 201 characters", `{"record_version":1,"name":"` + strings.Repeat("a", 201) + `"}`, "name"},
		{"an erp reference of 101", `{"record_version":1,"erp_reference":"` + strings.Repeat("e", 101) + `"}`, "erp_reference"},
		{"notes of 4001", `{"record_version":1,"notes":"` + strings.Repeat("n", 4001) + `"}`, "notes"},
		{"a null trade list", `{"record_version":1,"trade_ids":null}`, "trade_ids"},
		{"21 documents", `{"record_version":1,"prequalification_document_ids":[` + strings.TrimSuffix(strings.Repeat(`"`+uuid.NewString()+`",`, 21), ",") + `]}`, "prequalification_document_ids"},
		{"null approvals", `{"record_version":1,"client_approvals":null}`, "client_approvals"},
		{"a status outside the three", `{"record_version":1,"client_approvals":{"` + uuid.NewString() + `":"maybe"}}`, "client_approvals"},
		{"a date that is not a date", `{"record_version":1,"prequalified_until":"2031-02-30"}`, "prequalified_until"},
		{"a null contact list", `{"record_version":1,"contacts":null}`, "contacts"},
		{"a contact without an email", `{"record_version":1,"contacts":[{"name":"N"}]}`, "contacts[0].email"},
		{"a contact with an invalid email", `{"record_version":1,"contacts":[{"name":"N","email":"not-an-address"}]}`, "contacts[0].email"},
		{"two contacts of one address", `{"record_version":1,"contacts":[{"name":"N","email":"a@b.example"},{"name":"M","email":"A@b.example"}]}`, "contacts[1].email"},
		{"a field outside the schema", `{"record_version":1,"colour":"red"}`, "colour"},
		{"a key outside the schema in a contact", `{"record_version":1,"contacts":[{"name":"N","email":"a@b.example","fax":"1"}]}`, "fax"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := &fakeVendors{}

			got := vendorEngine(svc).call("PATCH", vendorsPath+"/"+vendorRow.String(), c.body)

			assert.Equal(t, 400, got.status, got.body)
			assert.Equal(t, "VALIDATION_FAILED", got.code())
			assert.Contains(t, got.fields(), c.field)
			assert.Empty(t, svc.calls)
		})
	}

	t.Run("an empty body object with a version", func(t *testing.T) {
		svc := &fakeVendors{result: vendors.Result{Vendor: vendorOf()}}

		got := vendorEngine(svc).call("PATCH", vendorsPath+"/"+vendorRow.String(), `{"record_version":3}`)

		assert.Equal(t, 200, got.status)
		assert.Equal(t, []string{"update"}, svc.calls)
		assert.EqualValues(t, 3, svc.version)
		assert.Equal(t, vendor.Fields{}, svc.fields)
	})
}

func TestVendorCreateRefusesTheRequestEnvelope(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		headers []string
		status  int
		code    string
	}{
		{"no Idempotency-Key", `{"name":"A"}`, nil, 400, "VALIDATION_FAILED"},
		{"a body that is not JSON", `{`, []string{keyHeader, "key-00001"}, 400, "VALIDATION_FAILED"},
		{"a body that is not application/json", `{"name":"A"}`, []string{keyHeader, "key-00001", "Content-Type", "text/plain"}, 415, "UNSUPPORTED_MEDIA_TYPE"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := &fakeVendors{}

			got := vendorEngine(svc).call("POST", vendorsPath, c.body, c.headers...)

			assert.Equal(t, c.status, got.status)
			assert.Equal(t, c.code, got.code())
			assert.Empty(t, svc.calls)
		})
	}
}

func TestVendorUpdateNeedsTheVersionAndPassesTheFieldsItNamesOn(t *testing.T) {
	svc := &fakeVendors{result: vendors.Result{Vendor: vendorOf()}}
	e := vendorEngine(svc)

	got := e.call("PATCH", vendorsPath+"/"+vendorRow.String(), `{"record_version":3,"name":" Acme Ltd ","erp_reference":null,"notes":null}`)

	assert.Equal(t, 200, got.status)
	assert.Equal(t, []string{"update"}, svc.calls)
	assert.Equal(t, vendorRow, svc.id)
	assert.EqualValues(t, 3, svc.version)
	assert.Equal(t, "Acme Ltd", *svc.fields.Name.Value)
	assert.True(t, svc.fields.ERPReference.Present)
	assert.Nil(t, svc.fields.ERPReference.Value)
	assert.True(t, svc.fields.Notes.Present)
	assert.False(t, svc.fields.TradeIDs.Present)

	for _, body := range []string{`{"name":"A"}`, `{"record_version":0,"name":"A"}`, `{"record_version":1,"name":null}`, `{"record_version":1,"name":""}`} {
		svc.calls = nil
		got = e.call("PATCH", vendorsPath+"/"+vendorRow.String(), body)
		assert.Equal(t, 400, got.status, body)
		assert.Empty(t, svc.calls, body)
	}
	assert.Equal(t, 400, e.call("PATCH", vendorsPath+"/nope", `{"record_version":1}`).status)
}

func TestVendorArchiveAndRestoreTakeTheVersionOfTheBody(t *testing.T) {
	svc := &fakeVendors{result: vendors.Result{Vendor: vendorOf()}}
	e := vendorEngine(svc)

	archived := e.call("POST", vendorsPath+"/"+vendorRow.String()+"/archive", `{"record_version":3}`)
	restored := e.call("POST", vendorsPath+"/"+vendorRow.String()+"/restore", `{"record_version":4}`)

	assert.Equal(t, 200, archived.status)
	assert.Equal(t, 200, restored.status)
	assert.Equal(t, []string{"archive", "restore"}, svc.calls)
	assert.EqualValues(t, 4, svc.version)
	assert.Equal(t, 400, e.call("POST", vendorsPath+"/"+vendorRow.String()+"/archive", `{}`).status)
	assert.Equal(t, 400, e.call("POST", vendorsPath+"/x/restore", `{"record_version":1}`).status)
}

func TestVendorRoutesRenderTheErrorOfTheService(t *testing.T) {
	cases := map[string]struct {
		err    error
		status int
	}{
		"not found":      {errcode.New(errcode.VendorNotFound, ""), 404},
		"name taken":     {errcode.New(errcode.VendorNameTaken, ""), 409},
		"stale version":  {errcode.New(errcode.OptimisticLockConflict, "").With("current_record_version", 5), 409},
		"unavailable":    {errcode.New(errcode.DocumentCheckUnavailable, ""), 503},
		"a trade":        {errcode.New(errcode.TradeReferenceInvalid, "").With("trade_ids", []string{"x"}), 422},
		"insufficient":   {errcode.New(errcode.RoleInsufficient, ""), 403},
		"already":        {errcode.New(errcode.RecordAlreadyArchived, ""), 409},
		"not archived":   {errcode.New(errcode.RecordNotArchived, ""), 409},
		"a client":       {errcode.New(errcode.ClientReferenceInvalid, ""), 422},
		"a document":     {errcode.New(errcode.DocumentReferenceInvalid, ""), 422},
		"a pending scan": {errcode.New(errcode.DocumentScanPending, ""), 409},
		"an unknown one": {fmt.Errorf("boom"), 500},
	}
	for name, c := range cases {
		svc := &fakeVendors{err: c.err}
		e := vendorEngine(svc)
		for _, call := range []struct{ method, path, body string }{
			{"GET", vendorsPath, ""},
			{"GET", vendorsPath + "/" + vendorRow.String(), ""},
			{"POST", vendorsPath, `{"name":"A"}`},
			{"PATCH", vendorsPath + "/" + vendorRow.String(), `{"record_version":1}`},
			{"POST", vendorsPath + "/" + vendorRow.String() + "/archive", `{"record_version":1}`},
		} {
			got := e.call(call.method, call.path, call.body, keyHeader, "key-00001")
			assert.Equal(t, c.status, got.status, name+" "+call.method+" "+call.path)
		}
	}
}

func TestVendorListPassesEveryFilterAndPagesWithACursor(t *testing.T) {
	next := vendor.Position{NameKey: "acme", ID: vendorRow}
	svc := &fakeVendors{page: vendors.Page{Items: []vendor.Vendor{vendorOf()}, Next: &next}}
	e := vendorEngine(svc)

	got := e.call("GET", vendorsPath+"?name_prefix=Ac&trade_id="+vendorTrade.String()+"&client_id="+clientRow.String()+"&approval=approved&include_archived=true&limit=7", "")

	require.Equal(t, 200, got.status, got.body)
	assert.Equal(t, vendor.ListQuery{
		Prefix: "Ac", TradeID: &vendorTrade, ClientID: &clientRow, Approval: "approved", IncludeArchived: true, Limit: 7,
	}, svc.query)
	items := got.body["items"].([]any)
	require.Len(t, items, 1)
	assert.NotContains(t, items[0], "contacts", "a list carries no contacts")
	cursor, ok := got.body["next_cursor"].(string)
	require.True(t, ok)

	svc.page = vendors.Page{}
	got = e.call("GET", vendorsPath+"?cursor="+cursor, "")

	assert.Equal(t, 200, got.status)
	assert.Equal(t, &next, svc.query.After)
	assert.Nil(t, got.body["next_cursor"])
	assert.Equal(t, 50, svc.query.Limit)
	assert.Equal(t, []any{}, got.body["items"])
}

func TestVendorListRefusesAFilterThatBreaksTheSchema(t *testing.T) {
	cases := []struct{ name, query, field string }{
		{"approval without a client", "approval=approved", "approval"},
		{"an unknown approval", "client_id=" + clientRowString + "&approval=maybe", "approval"},
		{"a trade that is no uuid", "trade_id=x", "trade_id"},
		{"a client that is no uuid", "client_id=x", "client_id"},
		{"an empty trade", "trade_id=", "trade_id"},
		{"an empty client", "client_id=", "client_id"},
		{"a trade of 32 hex digits", "trade_id=0123456789abcdef0123456789abcdef", "trade_id"},
		{"a client in braces", "client_id=%7B" + clientRowString + "%7D", "client_id"},
		{"a flag that is no boolean", "include_archived=yes", "include_archived"},
		{"a limit of 0", "limit=0", "limit"},
		{"a prefix of 201", "name_prefix=" + strings.Repeat("a", 201), "name_prefix"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := &fakeVendors{}

			got := vendorEngine(svc).call("GET", vendorsPath+"?"+c.query, "")

			assert.Equal(t, 400, got.status)
			assert.Contains(t, got.fields(), c.field)
			assert.Empty(t, svc.calls)
		})
	}
	got := vendorEngine(&fakeVendors{}).call("GET", vendorsPath+"?cursor=%21%21", "")
	assert.Equal(t, "INVALID_CURSOR", got.code())
}

var clientRowString = clientRow.String()
