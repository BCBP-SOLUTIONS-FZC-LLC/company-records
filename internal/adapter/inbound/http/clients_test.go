package http

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/trade"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/vendor"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/clients"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

var (
	clientTenant = uuid.MustParse("00000000-0000-7000-8000-0000000000c1")
	clientUser   = uuid.MustParse("00000000-0000-7000-8000-0000000000c2")
	clientRow    = uuid.MustParse("00000000-0000-7000-8000-0000000000c3")
	clientStamp  = time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)
)

// fakeClients records what a handler passed on and answers what the test set.
type fakeClients struct {
	calls   []string
	caller  identity.Identity
	key     *write.Key
	fields  client.Fields
	version int64
	id      uuid.UUID
	query   client.ListQuery

	result clients.Result
	page   clients.Page
	err    error
}

func (f *fakeClients) note(op string, id identity.Identity) {
	f.calls = append(f.calls, op)
	f.caller = id
}

func (f *fakeClients) List(_ context.Context, id identity.Identity, q client.ListQuery) (clients.Page, error) {
	f.note("list", id)
	f.query = q
	return f.page, f.err
}

func (f *fakeClients) Get(_ context.Context, id identity.Identity, clientID uuid.UUID) (clients.Result, error) {
	f.note("get", id)
	f.id = clientID
	return f.result, f.err
}

func (f *fakeClients) Create(_ context.Context, id identity.Identity, key *write.Key, fields client.Fields) (clients.Result, error) {
	f.note("create", id)
	f.key, f.fields = key, fields
	return f.result, f.err
}

func (f *fakeClients) Update(_ context.Context, id identity.Identity, clientID uuid.UUID, version int64, fields client.Fields) (clients.Result, error) {
	f.note("update", id)
	f.id, f.version, f.fields = clientID, version, fields
	return f.result, f.err
}

func (f *fakeClients) Archive(_ context.Context, id identity.Identity, clientID uuid.UUID, version int64) (clients.Result, error) {
	f.note("archive", id)
	f.id, f.version = clientID, version
	return f.result, f.err
}

func (f *fakeClients) Restore(_ context.Context, id identity.Identity, clientID uuid.UUID, version int64) (clients.Result, error) {
	f.note("restore", id)
	f.id, f.version = clientID, version
	return f.result, f.err
}

func clientEngine(svc ClientService) *gin.Engine { return engineOf(ClientRoutes(svc)) }

// engineOf serves the user routes of a group for a fixed caller.
func engineOf(routes Routes) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		id := identity.Identity{TenantID: clientTenant, UserID: clientUser}
		c.Request = c.Request.WithContext(identity.With(c.Request.Context(), id))
	})
	for _, rt := range routes.User {
		r.Handle(rt.Method, UserPrefix+rt.Path, rt.Handlers...)
	}
	return r
}

type clientReply struct {
	status  int
	body    map[string]any
	headers http.Header
}

func clientCall(r *gin.Engine, method, path, body string, headers ...string) clientReply {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(headers); i += 2 {
		if headers[i+1] == "" {
			req.Header.Del(headers[i])
			continue
		}
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	out := clientReply{status: w.Code, headers: w.Header()}
	_ = json.Unmarshal(w.Body.Bytes(), &out.body)
	return out
}

const keyHeader = "Idempotency-Key"

func clientRowOf(mods ...func(*client.Client)) client.Client {
	c := client.Client{ID: clientRow, TenantID: clientTenant, Name: "Acme", Kind: client.KindOwner, RecordVersion: 3, CreatedAt: clientStamp, UpdatedAt: clientStamp}
	for _, m := range mods {
		m(&c)
	}
	return c
}

func codeOfReply(t *testing.T, r clientReply) string {
	t.Helper()
	code, _ := r.body["errorCode"].(string)
	return code
}

func failedFields(r clientReply) []string {
	var out []string
	list, _ := r.body["validationErrors"].([]any)
	for _, e := range list {
		out = append(out, e.(map[string]any)["field"].(string))
	}
	return out
}

func TestCreateAnswersTheClientWithItsContactsForAReader(t *testing.T) {
	svc := &fakeClients{result: clients.Result{
		Client: clientRowOf(func(c *client.Client) {
			c.Sector = ptr("energy")
			c.PackagingRules = json.RawMessage(`{"max_file_bytes":2097152}`)
		}),
		Protected: &client.Protected{Contacts: []client.Contact{{Name: "Ann", Email: "ann@acme.example", Phone: "1"}}, CorrespondenceAddresses: []string{"1 High Street"}},
	}}

	got := clientCall(clientEngine(svc), "POST", "/api/v1/clients", `{"name":"Acme","kind":"owner","sector":"energy","contacts":[{"name":"Ann","email":"ann@acme.example"}]}`, keyHeader, "key-00001")

	assert.Equal(t, 201, got.status)
	assert.Empty(t, got.headers.Get("Idempotent-Replayed"))
	assert.Equal(t, map[string]any{
		"id": clientRow.String(), "name": "Acme", "kind": "owner", "sector": "energy", "region": nil, "portal_url": nil,
		"packaging_rules": map[string]any{"max_file_bytes": float64(2097152)},
		"contacts":        []any{map[string]any{"name": "Ann", "email": "ann@acme.example", "phone": "1"}}, "correspondence_addresses": []any{"1 High Street"},
		"archived_at": nil, "record_version": float64(3), "created_at": "2030-05-06T07:08:09Z", "updated_at": "2030-05-06T07:08:09Z",
	}, got.body)
	assert.Equal(t, []string{"create"}, svc.calls)
	assert.Equal(t, clientTenant, svc.caller.TenantID)
	assert.Equal(t, "key-00001", svc.key.Value)
	assert.NotEmpty(t, svc.key.Fingerprint)
	assert.Equal(t, "Acme", *svc.fields.Name.Value)
	assert.Equal(t, "ann@acme.example", (*svc.fields.Contacts.Value)[0].Email)
	assert.False(t, svc.fields.Region.Present)
}

func TestAnAnswerHidesTheContactsOfACallerWhoMayNotSeeThemAndShowsEmptyListsToOneWhoMay(t *testing.T) {
	hidden := &fakeClients{result: clients.Result{Client: clientRowOf()}}
	got := clientCall(clientEngine(hidden), "GET", "/api/v1/clients/"+clientRow.String(), "")
	assert.Equal(t, 200, got.status)
	assert.NotContains(t, got.body, "contacts")
	assert.NotContains(t, got.body, "correspondence_addresses")

	empty := &fakeClients{result: clients.Result{Client: clientRowOf(), Protected: &client.Protected{}}}
	got = clientCall(clientEngine(empty), "GET", "/api/v1/clients/"+clientRow.String(), "")
	assert.Equal(t, []any{}, got.body["contacts"])
	assert.Equal(t, []any{}, got.body["correspondence_addresses"])
	assert.Equal(t, clientRow, empty.id)
	assert.Equal(t, []string{"get"}, empty.calls)
}

func TestAnArchivedClientAnswersItsArchiveTime(t *testing.T) {
	svc := &fakeClients{result: clients.Result{Client: clientRowOf(func(c *client.Client) { c.ArchivedAt = &clientStamp })}}

	got := clientCall(clientEngine(svc), "GET", "/api/v1/clients/"+clientRow.String(), "")

	assert.Equal(t, "2030-05-06T07:08:09Z", got.body["archived_at"])
}

func TestCreateRepeatAnswers201WithTheReplayHeader(t *testing.T) {
	svc := &fakeClients{result: clients.Result{Client: clientRowOf(), Replayed: true}}

	got := clientCall(clientEngine(svc), "POST", "/api/v1/clients", `{"name":"Acme","kind":"owner"}`, keyHeader, "key-00001")

	assert.Equal(t, 201, got.status)
	assert.Equal(t, "true", got.headers.Get("Idempotent-Replayed"))
}

func bodyOf(n int, fill string) string { return strings.Repeat(fill, n) }

func TestCreateRefusesABodyThatBreaksTheSchema(t *testing.T) {
	long := func(n int) string { return bodyOf(n, "a") }
	cases := []struct {
		name  string
		body  string
		field string
	}{
		{"no name", `{"kind":"owner"}`, "name"},
		{"an empty name", `{"name":"","kind":"owner"}`, "name"},
		{"a name of spaces", `{"name":"  ","kind":"owner"}`, "name"},
		{"a null name", `{"name":null,"kind":"owner"}`, "name"},
		{"a name of 201 characters", `{"name":"` + long(201) + `","kind":"owner"}`, "name"},
		{"a name with a control character", `{"name":"a\u0000b","kind":"owner"}`, "name"},
		{"no kind", `{"name":"A"}`, "kind"},
		{"a kind outside the enum", `{"name":"A","kind":"vendor"}`, "kind"},
		{"a null kind", `{"name":"A","kind":null}`, "kind"},
		{"an empty sector", `{"name":"A","kind":"owner","sector":""}`, "sector"},
		{"a sector of 65 characters", `{"name":"A","kind":"owner","sector":"` + long(65) + `"}`, "sector"},
		{"a region of 65 characters", `{"name":"A","kind":"owner","region":"` + long(65) + `"}`, "region"},
		{"a portal over plain http", `{"name":"A","kind":"owner","portal_url":"http://portal.example"}`, "portal_url"},
		{"a portal that is no address", `{"name":"A","kind":"owner","portal_url":"https://"}`, "portal_url"},
		{"a portal over 2048 characters", `{"name":"A","kind":"owner","portal_url":"https://a.example/` + long(2040) + `"}`, "portal_url"},
		{"51 contacts", `{"name":"A","kind":"owner","contacts":[` + strings.TrimSuffix(strings.Repeat(`{"name":"N","email":"a@b.example"},`, 51), ",") + `]}`, "contacts"},
		{"a null contact list", `{"name":"A","kind":"owner","contacts":null}`, "contacts"},
		{"a contact with no name", `{"name":"A","kind":"owner","contacts":[{"email":"a@b.example"}]}`, "contacts[0].name"},
		{"a contact name of 201 characters", `{"name":"A","kind":"owner","contacts":[{"name":"` + long(201) + `","email":"a@b.example"}]}`, "contacts[0].name"},
		{"a contact with no email", `{"name":"A","kind":"owner","contacts":[{"name":"N"}]}`, "contacts[0].email"},
		{"a contact email that is no address", `{"name":"A","kind":"owner","contacts":[{"name":"N","email":"nobody"}]}`, "contacts[0].email"},
		{"a contact email with a display name", `{"name":"A","kind":"owner","contacts":[{"name":"N","email":"Ann <a@b.example>"}]}`, "contacts[0].email"},
		{"a contact email over 320 characters", `{"name":"A","kind":"owner","contacts":[{"name":"N","email":"` + long(320) + `@b.example"}]}`, "contacts[0].email"},
		{"a contact phone over 50 characters", `{"name":"A","kind":"owner","contacts":[{"name":"N","email":"a@b.example","phone":"` + long(51) + `"}]}`, "contacts[0].phone"},
		{"a contact role over 100 characters", `{"name":"A","kind":"owner","contacts":[{"name":"N","email":"a@b.example","role":"` + long(101) + `"}]}`, "contacts[0].role"},
		{"the same email twice, ignoring case and spaces", `{"name":"A","kind":"owner","contacts":[{"name":"N","email":"a@b.example"},{"name":"M","email":"A@B.example"}]}`, "contacts[1].email"},
		{"a key outside a contact", `{"name":"A","kind":"owner","contacts":[{"name":"N","email":"a@b.example","fax":"1"}]}`, "fax"},
		{"11 addresses", `{"name":"A","kind":"owner","correspondence_addresses":[` + strings.TrimSuffix(strings.Repeat(`"x",`, 11), ",") + `]}`, "correspondence_addresses"},
		{"an empty address", `{"name":"A","kind":"owner","correspondence_addresses":[""]}`, "correspondence_addresses[0]"},
		{"an address of 501 characters", `{"name":"A","kind":"owner","correspondence_addresses":["` + long(501) + `"]}`, "correspondence_addresses[0]"},
		{"a null address list", `{"name":"A","kind":"owner","correspondence_addresses":null}`, "correspondence_addresses"},
		{"a field outside the schema", `{"name":"A","kind":"owner","colour":"red"}`, "colour"},
		{"the version of an edit", `{"name":"A","kind":"owner","record_version":1}`, "record_version"},
		{"a name of the wrong type", `{"name":5,"kind":"owner"}`, "name"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := &fakeClients{}

			got := clientCall(clientEngine(svc), "POST", "/api/v1/clients", c.body, keyHeader, "key-00001")

			assert.Equal(t, 400, got.status)
			assert.Equal(t, "VALIDATION_FAILED", codeOfReply(t, got))
			assert.Contains(t, failedFields(got), c.field)
			assert.Empty(t, svc.calls)
		})
	}
}

func TestCreateAcceptsTheLimits(t *testing.T) {
	long := func(n int) string { return bodyOf(n, "a") }
	svc := &fakeClients{result: clients.Result{Client: clientRowOf()}}
	contacts := strings.TrimSuffix(strings.Repeat(`{"name":"N","email":"a@b.example"},`, 1), ",")
	body := `{"name":"` + long(200) + `","kind":"consultant","sector":"` + long(64) + `","region":null,"portal_url":"https://p.example/` + long(2020) + `",` +
		`"packaging_rules":null,"contacts":[` + contacts + `],"correspondence_addresses":["` + long(500) + `"]}`

	got := clientCall(clientEngine(svc), "POST", "/api/v1/clients", body, keyHeader, "key-00001")

	assert.Equal(t, 201, got.status)
	assert.True(t, svc.fields.Region.Present)
	assert.Nil(t, svc.fields.Region.Value)
	assert.True(t, svc.fields.PackagingRules.Present)
}

func TestCreateAccepts50ContactsAnd10Addresses(t *testing.T) {
	var contacts []string
	for i := range 50 {
		contacts = append(contacts, `{"name":"N","email":"c`+string(rune('a'+i%26))+string(rune('a'+i/26))+`@b.example"}`)
	}
	svc := &fakeClients{result: clients.Result{Client: clientRowOf()}}

	got := clientCall(clientEngine(svc), "POST", "/api/v1/clients",
		`{"name":"A","kind":"owner","contacts":[`+strings.Join(contacts, ",")+`],"correspondence_addresses":["a","b","c","d","e","f","g","h","i","j"]}`, keyHeader, "key-00001")

	assert.Equal(t, 201, got.status)
	assert.Len(t, *svc.fields.Contacts.Value, 50)
}

func TestCreateRefusesTheRequestEnvelope(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		headers []string
		status  int
		code    string
	}{
		{"no Idempotency-Key", `{"name":"A","kind":"owner"}`, nil, 400, "VALIDATION_FAILED"},
		{"a key of 7 characters", `{"name":"A","kind":"owner"}`, []string{keyHeader, "1234567"}, 400, "VALIDATION_FAILED"},
		{"a body that is not JSON", `{`, []string{keyHeader, "key-00001"}, 400, "VALIDATION_FAILED"},
		{"two JSON values", `{"name":"A","kind":"owner"}{}`, []string{keyHeader, "key-00001"}, 400, "VALIDATION_FAILED"},
		{"a body that is not text/json", `{"name":"A","kind":"owner"}`, []string{keyHeader, "key-00001", "Content-Type", "text/plain"}, 415, "UNSUPPORTED_MEDIA_TYPE"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := &fakeClients{}

			got := clientCall(clientEngine(svc), "POST", "/api/v1/clients", c.body, c.headers...)

			assert.Equal(t, c.status, got.status)
			assert.Equal(t, c.code, codeOfReply(t, got))
			assert.Empty(t, svc.calls)
		})
	}
}

func TestAServiceRefusalIsAnsweredAsItsProblem(t *testing.T) {
	conflict := errcode.New(errcode.OptimisticLockConflict, "").With("current_record_version", 9)
	cases := []struct {
		name   string
		method string
		path   string
		body   string
		err    error
		status int
		code   string
	}{
		{"a taken name", "POST", "/api/v1/clients", `{"name":"A","kind":"owner"}`, errcode.New(errcode.ClientNameTaken, ""), 409, "CLIENT_NAME_TAKEN"},
		{"a closed tenant", "POST", "/api/v1/clients", `{"name":"A","kind":"owner"}`, errcode.New(errcode.TenantClosed, ""), 409, "TENANT_CLOSED"},
		{"a rule set outside the schema", "POST", "/api/v1/clients", `{"name":"A","kind":"owner"}`, errcode.New(errcode.PackagingRulesInvalid, ""), 422, "PACKAGING_RULES_INVALID"},
		{"a caller who may not create", "POST", "/api/v1/clients", `{"name":"A","kind":"owner"}`, errcode.New(errcode.RoleInsufficient, ""), 403, "ROLE_INSUFFICIENT"},
		{"the key service down", "GET", "/api/v1/clients/" + clientRow.String(), ``, errcode.New(errcode.EncryptionUnavailable, ""), 503, "ENCRYPTION_UNAVAILABLE"},
		{"the Catalog down", "PATCH", "/api/v1/clients/" + clientRow.String(), `{"record_version":1}`, errcode.New(errcode.DepartmentsUnavailable, ""), 503, "DEPARTMENTS_UNAVAILABLE"},
		{"no such client", "GET", "/api/v1/clients/" + clientRow.String(), ``, errcode.New(errcode.ClientNotFound, ""), 404, "CLIENT_NOT_FOUND"},
		{"a stale version", "PATCH", "/api/v1/clients/" + clientRow.String(), `{"record_version":1}`, conflict, 409, "OPTIMISTIC_LOCK_CONFLICT"},
		{"an archive of an archived client", "POST", "/api/v1/clients/" + clientRow.String() + "/archive", `{"record_version":1}`, errcode.New(errcode.RecordAlreadyArchived, ""), 409, "RECORD_ALREADY_ARCHIVED"},
		{"a restore of an active client", "POST", "/api/v1/clients/" + clientRow.String() + "/restore", `{"record_version":1}`, errcode.New(errcode.RecordNotArchived, ""), 409, "RECORD_NOT_ARCHIVED"},
		{"a failure with no code", "GET", "/api/v1/clients", ``, assert.AnError, 500, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := &fakeClients{err: c.err}

			got := clientCall(clientEngine(svc), c.method, c.path, c.body, keyHeader, "key-00001")

			assert.Equal(t, c.status, got.status)
			if c.code != "" {
				assert.Equal(t, c.code, codeOfReply(t, got))
			}
		})
	}
	svc := &fakeClients{err: conflict}
	got := clientCall(clientEngine(svc), "PATCH", "/api/v1/clients/"+clientRow.String(), `{"record_version":1}`)
	assert.EqualValues(t, 9, got.body["current_record_version"])
}

func TestAClientNameIsTrimmed(t *testing.T) {
	for _, c := range []struct{ method, path, body string }{
		{"POST", "/api/v1/clients", `{"name":" Acme Ltd ","kind":"owner"}`},
		{"PATCH", "/api/v1/clients/" + clientRow.String(), `{"record_version":1,"name":" Acme Ltd "}`},
	} {
		svc := &fakeClients{result: clients.Result{Client: clientRowOf()}}

		clientCall(clientEngine(svc), c.method, c.path, c.body, keyHeader, "key-00001")

		require.NotNil(t, svc.fields.Name.Value, c.method)
		assert.Equal(t, "Acme Ltd", *svc.fields.Name.Value, "%s (LLD §3.2)", c.method)
	}
}

func TestUpdatePassesTheVersionAndOnlyTheFieldsNamed(t *testing.T) {
	svc := &fakeClients{result: clients.Result{Client: clientRowOf(func(c *client.Client) { c.RecordVersion = 4 })}}

	got := clientCall(clientEngine(svc), "PATCH", "/api/v1/clients/"+clientRow.String(),
		`{"record_version":3,"name":"New","sector":null,"contacts":[],"packaging_rules":null}`)

	assert.Equal(t, 200, got.status)
	assert.Equal(t, []string{"update"}, svc.calls)
	assert.Equal(t, clientRow, svc.id)
	assert.EqualValues(t, 3, svc.version)
	assert.Equal(t, "New", *svc.fields.Name.Value)
	assert.True(t, svc.fields.Sector.Present)
	assert.Nil(t, svc.fields.Sector.Value, "null clears")
	assert.False(t, svc.fields.Region.Present, "absent leaves alone")
	assert.False(t, svc.fields.Kind.Present)
	assert.True(t, svc.fields.Contacts.Present)
	assert.Empty(t, *svc.fields.Contacts.Value)
	assert.True(t, svc.fields.PackagingRules.Present)
	assert.EqualValues(t, 4, got.body["record_version"])
}

func TestUpdateRefusals(t *testing.T) {
	long := func(n int) string { return bodyOf(n, "a") }
	cases := []struct {
		name  string
		body  string
		field string
	}{
		{"no version", `{"name":"A"}`, "record_version"},
		{"a null version", `{"record_version":null}`, "record_version"},
		{"version 0", `{"record_version":0}`, "record_version"},
		{"a negative version", `{"record_version":-1}`, "record_version"},
		{"a version of the wrong type", `{"record_version":"1"}`, "record_version"},
		{"a null name", `{"record_version":1,"name":null}`, "name"},
		{"an empty name", `{"record_version":1,"name":""}`, "name"},
		{"a null kind", `{"record_version":1,"kind":null}`, "kind"},
		{"a kind outside the enum", `{"record_version":1,"kind":"x"}`, "kind"},
		{"an empty region", `{"record_version":1,"region":""}`, "region"},
		{"a contact with a bad email", `{"record_version":1,"contacts":[{"name":"N","email":"x"}]}`, "contacts[0].email"},
		{"an address over 500 characters", `{"record_version":1,"correspondence_addresses":["` + long(501) + `"]}`, "correspondence_addresses[0]"},
		{"a field outside the schema", `{"record_version":1,"id":"x"}`, "id"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := &fakeClients{}

			got := clientCall(clientEngine(svc), "PATCH", "/api/v1/clients/"+clientRow.String(), c.body)

			assert.Equal(t, 400, got.status)
			assert.Equal(t, "VALIDATION_FAILED", codeOfReply(t, got))
			assert.Contains(t, failedFields(got), c.field)
			assert.Empty(t, svc.calls)
		})
	}
}

func TestArchiveAndRestoreTakeTheVersionRead(t *testing.T) {
	for _, op := range []string{"archive", "restore"} {
		t.Run(op, func(t *testing.T) {
			svc := &fakeClients{result: clients.Result{Client: clientRowOf()}}

			got := clientCall(clientEngine(svc), "POST", "/api/v1/clients/"+clientRow.String()+"/"+op, `{"record_version":3}`)

			assert.Equal(t, 200, got.status)
			assert.Equal(t, []string{op}, svc.calls)
			assert.Equal(t, clientRow, svc.id)
			assert.EqualValues(t, 3, svc.version)
		})
	}
}

func TestArchiveAndRestoreRefusals(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		headers []string
		status  int
	}{
		{"no body fields", `{}`, nil, 400},
		{"a version of 0", `{"record_version":0}`, nil, 400},
		{"a field outside the schema", `{"record_version":1,"reason":"x"}`, nil, 400},
		{"not JSON", `nope`, nil, 400},
		{"another media type", `{"record_version":1}`, []string{"Content-Type", "text/plain"}, 415},
	}
	for _, op := range []string{"archive", "restore"} {
		for _, c := range cases {
			t.Run(op+" "+c.name, func(t *testing.T) {
				svc := &fakeClients{}

				got := clientCall(clientEngine(svc), "POST", "/api/v1/clients/"+clientRow.String()+"/"+op, c.body, c.headers...)

				assert.Equal(t, c.status, got.status)
				assert.Empty(t, svc.calls)
			})
		}
	}
}

func TestAClientIdThatIsNoUUIDIsRefused(t *testing.T) {
	cases := []struct{ method, suffix, body string }{
		{"GET", "", ""},
		{"PATCH", "", `{"record_version":1}`},
		{"POST", "/archive", `{"record_version":1}`},
		{"POST", "/restore", `{"record_version":1}`},
	}
	for _, c := range cases {
		t.Run(c.method+c.suffix, func(t *testing.T) {
			svc := &fakeClients{}

			got := clientCall(clientEngine(svc), c.method, "/api/v1/clients/not-a-uuid"+c.suffix, c.body)

			assert.Equal(t, 400, got.status)
			assert.Contains(t, failedFields(got), "client_id")
			assert.Empty(t, svc.calls)
		})
	}
}

func TestListReadsItsQueryAndPagesByCursor(t *testing.T) {
	next := client.Position{NameKey: "acme", ID: clientRow}
	svc := &fakeClients{page: clients.Page{Items: []client.Client{clientRowOf()}, Next: &next}}
	r := clientEngine(svc)

	got := clientCall(r, "GET", "/api/v1/clients", "")

	assert.Equal(t, 200, got.status)
	assert.Equal(t, client.ListQuery{Limit: 50}, svc.query, "the defaults")
	items := got.body["items"].([]any)
	require.Len(t, items, 1)
	assert.NotContains(t, items[0], "contacts", "a list carries no contacts")
	cursor, _ := got.body["next_cursor"].(string)
	require.NotEmpty(t, cursor)
	assert.LessOrEqual(t, len(cursor), 1668)

	clientCall(r, "GET", "/api/v1/clients?name_prefix=Ac&kind=consultant&include_archived=true&limit=7&cursor="+cursor, "")

	assert.Equal(t, client.ListQuery{Prefix: "Ac", Kind: "consultant", IncludeArchived: true, Limit: 7, After: &next}, svc.query)
}

func TestListAcceptsTheCursorOfTheLongestNameItCanEndAt(t *testing.T) {
	// JSON writes each of these in six bytes or less: the most a character of a name takes in a cursor.
	for name, r := range map[string]string{"arabic": "م", "emoji": "\U0001F3D7", "escaped": "<", "line separator": "\u2028"} {
		t.Run(name, func(t *testing.T) {
			next := client.Position{NameKey: strings.Repeat(r, 200), ID: clientRow}
			svc := &fakeClients{page: clients.Page{Items: []client.Client{clientRowOf()}, Next: &next}}
			engine := clientEngine(svc)
			cursor, _ := clientCall(engine, "GET", "/api/v1/clients", "").body["next_cursor"].(string)
			require.NotEmpty(t, cursor)

			got := clientCall(engine, "GET", "/api/v1/clients?cursor="+cursor, "")

			assert.Equal(t, 200, got.status)
			assert.Equal(t, &next, svc.query.After)
		})
	}
}

// The client, vendor and trade lists read their cursor through one function.
func TestACursorNameKeyThatIsNotTextIsNoCursor(t *testing.T) {
	encode := func(nameKey string) string {
		return base64.RawURLEncoding.EncodeToString([]byte(`{"k":"` + nameKey + `","i":"` + clientRow.String() + `"}`))
	}
	decode := map[string]func(string) bool{
		"client": func(s string) bool { _, ok := decodeCursor[client.Position](s); return ok },
		"vendor": func(s string) bool { _, ok := decodeCursor[vendor.Position](s); return ok },
		"trade":  func(s string) bool { _, ok := decodeCursor[trade.Position](s); return ok },
	}
	for list, accepts := range decode {
		assert.False(t, accepts(encode(`a\u0000`)), "%s: a NUL", list)
		assert.False(t, accepts(encode("a\xff")), "%s: not UTF-8", list)
		assert.True(t, accepts(encode(`a\tb\nc`)), "%s: a tab and a line break, as a stored name can hold", list)
		assert.True(t, accepts(encode("\ufffd")), "%s: the replacement character is text", list)
	}
}

func TestListLastPageHasNoCursorAndAnEmptyPageIsAnEmptyList(t *testing.T) {
	svc := &fakeClients{}

	got := clientCall(clientEngine(svc), "GET", "/api/v1/clients", "")

	assert.Equal(t, []any{}, got.body["items"])
	assert.Contains(t, got.body, "next_cursor")
	assert.Nil(t, got.body["next_cursor"])
}

func TestListRefusals(t *testing.T) {
	cursor := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	cases := []struct {
		name  string
		query string
		code  string
		field string
	}{
		{"a prefix of 201 characters", "name_prefix=" + bodyOf(201, "a"), "VALIDATION_FAILED", "name_prefix"},
		{"a kind outside the enum", "kind=vendor", "VALIDATION_FAILED", "kind"},
		{"include_archived that is no boolean", "include_archived=maybe", "VALIDATION_FAILED", "include_archived"},
		{"a limit of 0", "limit=0", "VALIDATION_FAILED", "limit"},
		{"a limit of 101", "limit=101", "VALIDATION_FAILED", "limit"},
		{"a limit that is no number", "limit=x", "VALIDATION_FAILED", "limit"},
		{"a cursor that is not base64", "cursor=%25%25", "INVALID_CURSOR", ""},
		{"a cursor that is not JSON", "cursor=" + cursor("nope"), "INVALID_CURSOR", ""},
		{"a cursor with no id", "cursor=" + cursor(`{"k":"a"}`), "INVALID_CURSOR", ""},
		{"a cursor with an id that is no UUID", "cursor=" + cursor(`{"k":"a","i":"x"}`), "INVALID_CURSOR", ""},
		{"a cursor of another shape", "cursor=" + cursor(`{"k":"a","i":"`+clientRow.String()+`","x":1}`), "INVALID_CURSOR", ""},
		{"a cursor over 1668 characters", "cursor=" + bodyOf(1669, "a"), "INVALID_CURSOR", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := &fakeClients{}

			got := clientCall(clientEngine(svc), "GET", "/api/v1/clients?"+c.query, "")

			assert.Equal(t, 400, got.status)
			assert.Equal(t, c.code, codeOfReply(t, got))
			if c.field != "" {
				assert.Contains(t, failedFields(got), c.field)
			}
			assert.Empty(t, svc.calls)
		})
	}
}

func TestListAcceptsABooleanInEitherCaseAndAnEmptyFilter(t *testing.T) {
	svc := &fakeClients{}
	r := clientEngine(svc)

	clientCall(r, "GET", "/api/v1/clients?include_archived=false&name_prefix=&kind=", "")

	assert.Equal(t, client.ListQuery{Limit: 50}, svc.query)
}

func TestTheClientRoutesAreTheSixOperationsOfTheRegister(t *testing.T) {
	var ops []string
	for _, rt := range ClientRoutes(&fakeClients{}).User {
		ops = append(ops, SpecOperation(UserPrefix, rt))
	}

	assert.ElementsMatch(t, []string{
		"GET /api/v1/clients", "POST /api/v1/clients", "GET /api/v1/clients/{client_id}", "PATCH /api/v1/clients/{client_id}",
		"POST /api/v1/clients/{client_id}/archive", "POST /api/v1/clients/{client_id}/restore",
	}, ops)
	assert.Empty(t, ClientRoutes(&fakeClients{}).Internal)
}

func ptr(s string) *string { return &s }
