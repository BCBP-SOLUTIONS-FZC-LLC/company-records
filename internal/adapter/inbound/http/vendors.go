package http

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/contact"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/field"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/vendor"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/vendors"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

// VendorService is what the vendor routes need of the vendor register.
type VendorService interface {
	List(ctx context.Context, id identity.Identity, q vendor.ListQuery) (vendors.Page, error)
	Get(ctx context.Context, id identity.Identity, vendorID uuid.UUID) (vendors.Result, error)
	Create(ctx context.Context, id identity.Identity, key write.Key, f vendor.Fields) (vendors.Result, error)
	Update(ctx context.Context, id identity.Identity, vendorID uuid.UUID, version int64, f vendor.Fields) (vendors.Result, error)
	Archive(ctx context.Context, id identity.Identity, vendorID uuid.UUID, version int64) (vendors.Result, error)
	Restore(ctx context.Context, id identity.Identity, vendorID uuid.UUID, version int64) (vendors.Result, error)
}

// VendorRoutes are the six operations of the vendor register (LLD §4.7).
func VendorRoutes(svc VendorService) Routes {
	h := vendorHandlers{svc: svc}
	return Routes{User: []Route{
		{Method: http.MethodGet, Path: "/vendors", Handlers: []gin.HandlerFunc{h.list}},
		{Method: http.MethodPost, Path: "/vendors", Handlers: []gin.HandlerFunc{h.create}},
		{Method: http.MethodGet, Path: "/vendors/:vendor_id", Handlers: []gin.HandlerFunc{h.get}},
		{Method: http.MethodPatch, Path: "/vendors/:vendor_id", Handlers: []gin.HandlerFunc{h.update}},
		{Method: http.MethodPost, Path: "/vendors/:vendor_id/archive", Handlers: []gin.HandlerFunc{h.archive}},
		{Method: http.MethodPost, Path: "/vendors/:vendor_id/restore", Handlers: []gin.HandlerFunc{h.restore}},
	}}
}

type vendorHandlers struct{ svc VendorService }

type vendorTradeBody struct {
	ID      uuid.UUID `json:"id"`
	Name    string    `json:"name"`
	Retired bool      `json:"retired"`
}

// vendorBody is the Vendor schema. Contacts and notes are left out for a caller who does not read them; a reader of a
// vendor without notes gets null, which the second pointer carries.
type vendorBody struct {
	ID                          uuid.UUID          `json:"id"`
	Name                        string             `json:"name"`
	ERPReference                *string            `json:"erp_reference"`
	Trades                      []vendorTradeBody  `json:"trades"`
	ClientApprovals             map[string]string  `json:"client_approvals"`
	PrequalifiedUntil           *string            `json:"prequalified_until"`
	PrequalificationDocumentIDs []uuid.UUID        `json:"prequalification_document_ids"`
	Contacts                    *[]contact.Contact `json:"contacts,omitempty"`
	Notes                       **string           `json:"notes,omitempty"`
	ArchivedAt                  *time.Time         `json:"archived_at"`
	RecordVersion               int64              `json:"record_version"`
	CreatedAt                   time.Time          `json:"created_at"`
	UpdatedAt                   time.Time          `json:"updated_at"`
}

func bodyOfVendor(v vendor.Vendor, held *vendor.Protected) vendorBody {
	b := vendorBody{
		ID: v.ID, Name: v.Name, ERPReference: v.ERPReference, Trades: make([]vendorTradeBody, len(v.Trades)),
		ClientApprovals: v.ClientApprovals, PrequalifiedUntil: v.PrequalifiedUntil, PrequalificationDocumentIDs: v.DocumentIDs,
		ArchivedAt: v.ArchivedAt, RecordVersion: v.RecordVersion, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
	}
	for i, t := range v.Trades {
		b.Trades[i] = vendorTradeBody{ID: t.ID, Name: t.Name, Retired: t.Retired}
	}
	if b.ClientApprovals == nil {
		b.ClientApprovals = map[string]string{}
	}
	if b.PrequalificationDocumentIDs == nil {
		b.PrequalificationDocumentIDs = []uuid.UUID{}
	}
	if held != nil {
		contacts := held.Contacts
		if contacts == nil {
			contacts = []contact.Contact{}
		}
		b.Contacts, b.Notes = &contacts, &held.Notes
	}
	return b
}

func (h vendorHandlers) list(c *gin.Context) {
	q, err := vendorListQuery(c)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	page, err := h.svc.List(c.Request.Context(), Caller(c), q)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	out := struct {
		Items      []vendorBody `json:"items"`
		NextCursor *string      `json:"next_cursor"`
	}{Items: make([]vendorBody, 0, len(page.Items))}
	for _, it := range page.Items {
		out.Items = append(out.Items, bodyOfVendor(it, nil))
	}
	if page.Next != nil {
		cursor := encodeCursor(*page.Next)
		out.NextCursor = &cursor
	}
	c.JSON(http.StatusOK, out)
}

func (h vendorHandlers) get(c *gin.Context) {
	id, ok := vendorID(c)
	if !ok {
		return
	}
	res, err := h.svc.Get(c.Request.Context(), Caller(c), id)
	answerVendor(c, http.StatusOK, res, err)
}

func (h vendorHandlers) create(c *gin.Context) {
	raw, err := ReadBody(c)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	key, err := IdempotencyKey(c, raw)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	var f vendor.Fields
	if err := DecodeJSON(raw, &f); err != nil {
		AbortWithError(c, err)
		return
	}
	f.Name = trimmed(f.Name)
	if err := Fields(checkVendorFields(f, true)...); err != nil {
		AbortWithError(c, err)
		return
	}
	res, err := h.svc.Create(c.Request.Context(), Caller(c), *key, f)
	answerVendor(c, http.StatusCreated, res, err)
}

// vendorUpdate is the VendorUpdate schema: the version read, and the fields to change.
type vendorUpdate struct {
	RecordVersion *int64 `json:"record_version"`
	vendor.Fields
}

func (h vendorHandlers) update(c *gin.Context) {
	id, ok := vendorID(c)
	if !ok {
		return
	}
	raw, err := ReadBody(c)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	var b vendorUpdate
	if err := DecodeJSON(raw, &b); err != nil {
		AbortWithError(c, err)
		return
	}
	b.Name = trimmed(b.Name)
	if err := Fields(append(checkVendorFields(b.Fields, false), checkVersion(b.RecordVersion))...); err != nil {
		AbortWithError(c, err)
		return
	}
	res, err := h.svc.Update(c.Request.Context(), Caller(c), id, *b.RecordVersion, b.Fields)
	answerVendor(c, http.StatusOK, res, err)
}

func (h vendorHandlers) archive(c *gin.Context) { h.transition(c, h.svc.Archive) }
func (h vendorHandlers) restore(c *gin.Context) { h.transition(c, h.svc.Restore) }

// transition reads the RecordVersionRequest of an archive or a restore.
func (h vendorHandlers) transition(c *gin.Context, do func(context.Context, identity.Identity, uuid.UUID, int64) (vendors.Result, error)) {
	id, ok := vendorID(c)
	if !ok {
		return
	}
	version, ok := recordVersion(c)
	if !ok {
		return
	}
	res, err := do(c.Request.Context(), Caller(c), id, version)
	answerVendor(c, http.StatusOK, res, err)
}

// answerVendor renders a vendor, and marks a replay of a create key (LLD §4.3 item 3).
func answerVendor(c *gin.Context, status int, res vendors.Result, err error) {
	if err != nil {
		AbortWithError(c, err)
		return
	}
	if res.Replayed {
		c.Header("Idempotent-Replayed", "true")
	}
	c.JSON(status, bodyOfVendor(res.Vendor, res.Protected))
}

func vendorID(c *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("vendor_id"))
	if err != nil {
		AbortWithError(c, Validation("vendor_id", "is not a UUID"))
		return uuid.Nil, false
	}
	return id, true
}

// checkVendorFields holds the limits of the VendorCreate and VendorUpdate schemas. A create names a name.
func checkVendorFields(f vendor.Fields, create bool) []*errcode.FieldError {
	bad := []*errcode.FieldError{
		checkText("name", f.Name, vendor.MaxName, create, false),
		checkMayBeEmpty("erp_reference", f.ERPReference, vendor.MaxERP, true),
		checkMayBeEmpty("notes", f.Notes, vendor.MaxNotes, true),
		checkList("trade_ids", f.TradeIDs.Present, f.TradeIDs.Value == nil, listLen(f.TradeIDs.Value), vendor.MaxTrades),
		checkList("prequalification_document_ids", f.DocumentIDs.Present, f.DocumentIDs.Value == nil, listLen(f.DocumentIDs.Value), vendor.MaxDocuments),
		checkList("contacts", f.Contacts.Present, f.Contacts.Value == nil, listLen(f.Contacts.Value), vendor.MaxContacts),
		checkApprovals(f),
		checkDate(f),
	}
	if f.Contacts.Value != nil {
		bad = append(bad, checkContacts(*f.Contacts.Value)...)
	}
	return bad
}

// checkMayBeEmpty checks a text the schema bounds above only.
func checkMayBeEmpty(name string, f field.Field[string], max int, nullable bool) *errcode.FieldError {
	switch {
	case !f.Present, f.Value == nil && nullable:
		return nil
	case f.Value == nil:
		return &errcode.FieldError{Field: name, Message: "must not be null"}
	}
	return CheckText(name, *f.Value, max)
}

// checkApprovals holds the three statuses of the client_approvals schema. A key is not checked here: the schema allows
// any text, and one that names no client of the tenant answers 422 CLIENT_REFERENCE_INVALID (LLD §4.7 item 2).
func checkApprovals(f vendor.Fields) *errcode.FieldError {
	if f.ClientApprovals.Present && f.ClientApprovals.Value == nil {
		return &errcode.FieldError{Field: "client_approvals", Message: "must not be null"}
	}
	if f.ClientApprovals.Value == nil {
		return nil
	}
	keys := make([]string, 0, len(*f.ClientApprovals.Value))
	for k := range *f.ClientApprovals.Value {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if !vendor.ValidStatus((*f.ClientApprovals.Value)[k]) {
			return &errcode.FieldError{Field: "client_approvals", Message: fmt.Sprintf("holds a status that is not approved, not_approved or pending_prequalification for %q", k)}
		}
	}
	return nil
}

func checkDate(f vendor.Fields) *errcode.FieldError {
	if !f.PrequalifiedUntil.Present || f.PrequalifiedUntil.Value == nil {
		return nil
	}
	if _, err := time.Parse(vendor.DateLayout, *f.PrequalifiedUntil.Value); err != nil {
		return &errcode.FieldError{Field: "prequalified_until", Message: "is not a date of the form YYYY-MM-DD"}
	}
	return nil
}

// queryUUID reads an optional id of the format the spec states, 36 characters with hyphens; the parser alone also takes
// braces, a URN prefix and 32 digits.
func queryUUID(c *gin.Context, name string, bad *[]*errcode.FieldError) *uuid.UUID {
	raw, given := c.GetQuery(name)
	if !given {
		return nil
	}
	id, err := uuid.Parse(raw)
	if err != nil || len(raw) != 36 {
		*bad = append(*bad, &errcode.FieldError{Field: name, Message: "is not a UUID"})
		return nil
	}
	return &id
}

// vendorListQuery reads the query of the list. approval needs client_id (LLD §4.7 item 3).
func vendorListQuery(c *gin.Context) (vendor.ListQuery, error) {
	var bad []*errcode.FieldError
	q := vendor.ListQuery{Prefix: c.Query("name_prefix"), Approval: c.Query("approval")}
	bad = append(bad, CheckText("name_prefix", q.Prefix, maxNamePrefix))
	q.TradeID = queryUUID(c, "trade_id", &bad)
	q.ClientID = queryUUID(c, "client_id", &bad)
	switch {
	case q.Approval != "" && !vendor.ValidStatus(q.Approval):
		bad = append(bad, &errcode.FieldError{Field: "approval", Message: "is not approved, not_approved or pending_prequalification"})
	case q.Approval != "" && q.ClientID == nil:
		bad = append(bad, &errcode.FieldError{Field: "approval", Message: "needs client_id"})
	}
	switch c.Query("include_archived") {
	case "", "false":
	case "true":
		q.IncludeArchived = true
	default:
		bad = append(bad, &errcode.FieldError{Field: "include_archived", Message: "is not true or false"})
	}
	q.Limit = ParseLimit(c, &bad)
	if err := Fields(bad...); err != nil {
		return q, err
	}
	if raw := c.Query("cursor"); raw != "" {
		after, ok := decodeCursor[vendor.Position](raw)
		if !ok {
			return q, errcode.New(errcode.InvalidCursor, "")
		}
		q.After = &after
	}
	return q, nil
}
