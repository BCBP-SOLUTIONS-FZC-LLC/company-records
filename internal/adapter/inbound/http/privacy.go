package http

import (
	"context"
	"net/http"
	"net/mail"
	"slices"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/contact"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/privacy"
)

const maxPrivacyReference = 100

// privacyBases are the legal grounds of a request (ContactPrivacyRequest).
var privacyBases = []string{"data_subject_request", "legal_instruction"}

// PrivacyService is what the privacy routes need of the contact requests.
type PrivacyService interface {
	Erase(ctx context.Context, id identity.Identity, r privacy.Request) ([]privacy.Ref, error)
	Access(ctx context.Context, id identity.Identity, r privacy.Request) ([]privacy.Found, error)
}

// PrivacyRoutes are the two privacy operations (LLD §4.9). Both need a fresh authentication.
func PrivacyRoutes(svc PrivacyService) Routes {
	h := privacyHandlers{svc: svc}
	return Routes{User: []Route{
		{Method: http.MethodPost, Path: "/privacy/contact-erasures", Handlers: []gin.HandlerFunc{h.erase}, FreshAuth: true},
		{Method: http.MethodPost, Path: "/privacy/contact-access-requests", Handlers: []gin.HandlerFunc{h.access}, FreshAuth: true},
	}}
}

type privacyHandlers struct{ svc PrivacyService }

// privacyRef is a record of the ContactErasureResult and the ContactAccessResult.
type privacyRef struct {
	Kind string    `json:"record_kind"`
	ID   uuid.UUID `json:"record_id"`
}

type privacyRecord struct {
	privacyRef
	Name    string          `json:"record_name"`
	Contact contact.Contact `json:"contact"`
}

func (h privacyHandlers) erase(c *gin.Context) {
	r, ok := privacyRequest(c)
	if !ok {
		return
	}
	erased, err := h.svc.Erase(c.Request.Context(), Caller(c), r)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	out := struct {
		Erased []privacyRef `json:"erased"`
	}{Erased: make([]privacyRef, 0, len(erased))}
	for _, e := range erased {
		out.Erased = append(out.Erased, privacyRef{Kind: e.Kind, ID: e.ID})
	}
	c.JSON(http.StatusOK, out)
}

func (h privacyHandlers) access(c *gin.Context) {
	r, ok := privacyRequest(c)
	if !ok {
		return
	}
	found, err := h.svc.Access(c.Request.Context(), Caller(c), r)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	out := struct {
		Records []privacyRecord `json:"records"`
	}{Records: make([]privacyRecord, 0, len(found))}
	for _, f := range found {
		out.Records = append(out.Records, privacyRecord{privacyRef: privacyRef{Kind: f.Kind, ID: f.ID}, Name: f.Name, Contact: f.Contact})
	}
	c.JSON(http.StatusOK, out)
}

// privacyRequest reads the ContactPrivacyRequest of either route.
func privacyRequest(c *gin.Context) (privacy.Request, bool) {
	raw, err := ReadBody(c)
	if err != nil {
		AbortWithError(c, err)
		return privacy.Request{}, false
	}
	var b struct {
		Email     *string `json:"email"`
		Basis     *string `json:"basis"`
		Reference *string `json:"reference"`
	}
	if err := DecodeJSON(raw, &b); err != nil {
		AbortWithError(c, err)
		return privacy.Request{}, false
	}
	if err := Fields(checkEmail("email", b.Email), checkBasis(b.Basis), Required("reference", b.Reference, maxPrivacyReference)); err != nil {
		AbortWithError(c, err)
		return privacy.Request{}, false
	}
	return privacy.Request{Email: *b.Email, Basis: *b.Basis, Reference: *b.Reference}, true
}

// checkEmail refuses an address that is missing, longer than the schemas allow or not a bare email address.
func checkEmail(field string, s *string) *errcode.FieldError {
	if e := Required(field, s, maxContactEmail); e != nil {
		return e
	}
	if a, err := mail.ParseAddress(*s); err != nil || a.Address != *s {
		return &errcode.FieldError{Field: field, Message: "is not an email address"}
	}
	return nil
}

func checkBasis(s *string) *errcode.FieldError {
	if s == nil {
		return &errcode.FieldError{Field: "basis", Message: "is required"}
	}
	if !slices.Contains(privacyBases, *s) {
		return &errcode.FieldError{Field: "basis", Message: "is not data_subject_request or legal_instruction"}
	}
	return nil
}
