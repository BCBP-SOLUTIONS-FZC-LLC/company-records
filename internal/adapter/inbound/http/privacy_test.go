package http

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/contact"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/privacy"
)

var privacyRowID = uuid.MustParse("00000000-0000-7000-8000-0000000000f1")

// fakePrivacy records what a handler passed on and answers what the test set.
type fakePrivacy struct {
	calls   []string
	caller  identity.Identity
	request privacy.Request

	erased []privacy.Ref
	found  []privacy.Found
	err    error
}

func (f *fakePrivacy) Erase(_ context.Context, id identity.Identity, r privacy.Request) ([]privacy.Ref, error) {
	f.calls, f.caller, f.request = append(f.calls, "erase"), id, r
	return f.erased, f.err
}

func (f *fakePrivacy) Access(_ context.Context, id identity.Identity, r privacy.Request) ([]privacy.Found, error) {
	f.calls, f.caller, f.request = append(f.calls, "access"), id, r
	return f.found, f.err
}

const (
	erasures       = "/api/v1/privacy/contact-erasures"
	accessRequests = "/api/v1/privacy/contact-access-requests"
	privacyBody    = `{"email":"ann@acme.example","basis":"data_subject_request","reference":"DSR-2030-1"}`
)

func privacyCall(svc PrivacyService, path, body string, headers ...string) clientReply {
	return clientCall(engineOf(PrivacyRoutes(svc)), "POST", path, body, headers...)
}

func TestBothPrivacyRoutesNeedAFreshAuthentication(t *testing.T) {
	routes := PrivacyRoutes(&fakePrivacy{}).User

	require.Len(t, routes, 2)
	for _, r := range routes {
		assert.True(t, r.FreshAuth, r.Path)
		assert.Equal(t, "POST", r.Method)
	}
	assert.Equal(t, []string{"/privacy/contact-erasures", "/privacy/contact-access-requests"}, []string{routes[0].Path, routes[1].Path})
}

func TestErasureAnswersTheRecordsItErasedAndPassesTheRequestOn(t *testing.T) {
	svc := &fakePrivacy{erased: []privacy.Ref{{Kind: "client", ID: privacyRowID}, {Kind: "vendor", ID: privacyRowID}}}

	got := privacyCall(svc, erasures, privacyBody)

	assert.Equal(t, 200, got.status)
	assert.Equal(t, map[string]any{"erased": []any{
		map[string]any{"record_kind": "client", "record_id": privacyRowID.String()},
		map[string]any{"record_kind": "vendor", "record_id": privacyRowID.String()},
	}}, got.body)
	assert.Equal(t, []string{"erase"}, svc.calls)
	assert.Equal(t, privacy.Request{Email: "ann@acme.example", Basis: "data_subject_request", Reference: "DSR-2030-1"}, svc.request)
	assert.Equal(t, clientTenant, svc.caller.TenantID)
}

func TestErasureOfNoRecordAnswersAnEmptyList(t *testing.T) {
	got := privacyCall(&fakePrivacy{}, erasures, privacyBody)

	assert.Equal(t, 200, got.status)
	assert.Equal(t, map[string]any{"erased": []any{}}, got.body)
}

func TestAccessAnswersTheContactOfEachRecordWithItsName(t *testing.T) {
	svc := &fakePrivacy{found: []privacy.Found{
		{Ref: privacy.Ref{Kind: "client", ID: privacyRowID}, Name: "Acme", Contact: contact.Contact{Name: "Ann", Email: "ann@acme.example", Phone: "123", Role: "Estimator"}},
		{Ref: privacy.Ref{Kind: "vendor", ID: privacyRowID}, Name: "Beta", Contact: contact.Contact{Name: "Ann", Email: "ann@acme.example"}},
	}}

	got := privacyCall(svc, accessRequests, `{"email":"ann@acme.example","basis":"legal_instruction","reference":"LI-7"}`)

	assert.Equal(t, 200, got.status)
	assert.Equal(t, map[string]any{"records": []any{
		map[string]any{"record_kind": "client", "record_id": privacyRowID.String(), "record_name": "Acme",
			"contact": map[string]any{"name": "Ann", "email": "ann@acme.example", "phone": "123", "role": "Estimator"}},
		map[string]any{"record_kind": "vendor", "record_id": privacyRowID.String(), "record_name": "Beta",
			"contact": map[string]any{"name": "Ann", "email": "ann@acme.example"}},
	}}, got.body)
	assert.Equal(t, []string{"access"}, svc.calls)
	assert.Equal(t, "legal_instruction", svc.request.Basis)
}

func TestAccessToNoRecordAnswersAnEmptyList(t *testing.T) {
	got := privacyCall(&fakePrivacy{}, accessRequests, privacyBody)

	assert.Equal(t, 200, got.status)
	assert.Equal(t, map[string]any{"records": []any{}}, got.body)
}

func TestPrivacyRoutesRefuseABodyThatBreaksTheSchema(t *testing.T) {
	cases := []struct{ name, body, field string }{
		{"no email", `{"basis":"data_subject_request","reference":"R"}`, "email"},
		{"an empty email", `{"email":"","basis":"data_subject_request","reference":"R"}`, "email"},
		{"a null email", `{"email":null,"basis":"data_subject_request","reference":"R"}`, "email"},
		{"an email that is not an address", `{"email":"ann","basis":"data_subject_request","reference":"R"}`, "email"},
		{"an address with a display name", `{"email":"Ann <ann@acme.example>","basis":"data_subject_request","reference":"R"}`, "email"},
		{"an email of 321 characters", `{"email":"` + strings.Repeat("a", 311) + `@acme.test","basis":"data_subject_request","reference":"R"}`, "email"},
		{"an email of the wrong type", `{"email":5,"basis":"data_subject_request","reference":"R"}`, "email"},
		{"no basis", `{"email":"ann@acme.example","reference":"R"}`, "basis"},
		{"a basis outside the enum", `{"email":"ann@acme.example","basis":"curiosity","reference":"R"}`, "basis"},
		{"an empty basis", `{"email":"ann@acme.example","basis":"","reference":"R"}`, "basis"},
		{"no reference", `{"email":"ann@acme.example","basis":"legal_instruction"}`, "reference"},
		{"an empty reference", `{"email":"ann@acme.example","basis":"legal_instruction","reference":""}`, "reference"},
		{"a reference of 101 characters", `{"email":"ann@acme.example","basis":"legal_instruction","reference":"` + strings.Repeat("r", 101) + `"}`, "reference"},
		{"a reference with a control character", `{"email":"ann@acme.example","basis":"legal_instruction","reference":"a\u0000b"}`, "reference"},
		{"a field outside the schema", `{"email":"ann@acme.example","basis":"legal_instruction","reference":"R","name":"Ann"}`, "name"},
	}
	for _, path := range []string{erasures, accessRequests} {
		for _, c := range cases {
			t.Run(path+" "+c.name, func(t *testing.T) {
				svc := &fakePrivacy{}

				got := privacyCall(svc, path, c.body)

				assert.Equal(t, 400, got.status)
				assert.Equal(t, "VALIDATION_FAILED", got.code())
				assert.Contains(t, got.fields(), c.field)
				assert.Empty(t, svc.calls)
			})
		}
	}
}

func TestPrivacyRoutesAcceptTheLongestEmailAndReferenceTheSchemaAllows(t *testing.T) {
	email := strings.Repeat("a", 310) + "@acme.test"
	body := `{"email":"` + email + `","basis":"legal_instruction","reference":"` + strings.Repeat("r", 100) + `"}`
	svc := &fakePrivacy{}

	got := privacyCall(svc, erasures, body)

	assert.Equal(t, 200, got.status)
	assert.Equal(t, email, svc.request.Email)
	assert.Len(t, svc.request.Reference, 100)
}

func TestPrivacyRoutesRefuseTheRequestEnvelope(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		headers []string
		status  int
		code    string
	}{
		{"a body that is not JSON", `{`, nil, 400, "VALIDATION_FAILED"},
		{"a body that is not application/json", privacyBody, []string{"Content-Type", "text/plain"}, 415, "UNSUPPORTED_MEDIA_TYPE"},
	}
	for _, path := range []string{erasures, accessRequests} {
		for _, c := range cases {
			t.Run(path+" "+c.name, func(t *testing.T) {
				svc := &fakePrivacy{}

				got := privacyCall(svc, path, c.body, c.headers...)

				assert.Equal(t, c.status, got.status)
				assert.Equal(t, c.code, got.code())
				assert.Empty(t, svc.calls)
			})
		}
	}
}

func TestPrivacyRoutesAnswerTheRefusalsOfTheService(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"a caller who is not a Tenant Admin", errcode.New(errcode.RoleInsufficient, ""), 403, "ROLE_INSUFFICIENT"},
		{"a closed tenant", errcode.New(errcode.TenantClosed, ""), 409, "TENANT_CLOSED"},
		{"a record that kept changing", errcode.New(errcode.OptimisticLockConflict, ""), 409, "OPTIMISTIC_LOCK_CONFLICT"},
	}
	for _, path := range []string{erasures, accessRequests} {
		for _, c := range cases {
			t.Run(path+" "+c.name, func(t *testing.T) {
				got := privacyCall(&fakePrivacy{err: c.err}, path, privacyBody)

				assert.Equal(t, c.status, got.status)
				assert.Equal(t, c.code, got.code())
			})
		}
	}
}
