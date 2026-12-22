package http

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/client"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/clients"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

// ClientService is what the client routes need of the client register.
type ClientService interface {
	List(ctx context.Context, id identity.Identity, q client.ListQuery) (clients.Page, error)
	Get(ctx context.Context, id identity.Identity, clientID uuid.UUID) (clients.Result, error)
	Create(ctx context.Context, id identity.Identity, key *write.Key, f client.Fields) (clients.Result, error)
	Update(ctx context.Context, id identity.Identity, clientID uuid.UUID, version int64, f client.Fields) (clients.Result, error)
	Archive(ctx context.Context, id identity.Identity, clientID uuid.UUID, version int64) (clients.Result, error)
	Restore(ctx context.Context, id identity.Identity, clientID uuid.UUID, version int64) (clients.Result, error)
}

// ClientRoutes are the six operations of the client register (LLD §4.6).
func ClientRoutes(svc ClientService) Routes {
	h := clientHandlers{svc: svc}
	return Routes{User: []Route{
		{Method: http.MethodGet, Path: "/clients", Handlers: []gin.HandlerFunc{h.list}},
		{Method: http.MethodPost, Path: "/clients", Handlers: []gin.HandlerFunc{h.create}},
		{Method: http.MethodGet, Path: "/clients/:client_id", Handlers: []gin.HandlerFunc{h.get}},
		{Method: http.MethodPatch, Path: "/clients/:client_id", Handlers: []gin.HandlerFunc{h.update}},
		{Method: http.MethodPost, Path: "/clients/:client_id/archive", Handlers: []gin.HandlerFunc{h.archive}},
		{Method: http.MethodPost, Path: "/clients/:client_id/restore", Handlers: []gin.HandlerFunc{h.restore}},
	}}
}

type clientHandlers struct{ svc ClientService }

// Limits of the Client schemas in api/openapi.yaml.
const (
	maxClientName    = 200
	maxClientTag     = 64
	maxPortalURL     = 2048
	maxContactName   = 200
	maxContactEmail  = 320
	maxContactPhone  = 50
	maxContactRole   = 100
	maxAddressLength = 500
	// The longest cursor a list gives: a name key of 200 characters that JSON writes in six bytes each ('<', U+2028),
	// with the 51 bytes around it, in unpadded base64.
	maxCursor     = 1668
	maxNamePrefix = 200
)

// clientBody is the Client schema. Contacts and addresses are left out for a caller who does not read them.
type clientBody struct {
	ID                      uuid.UUID         `json:"id"`
	Name                    string            `json:"name"`
	Kind                    string            `json:"kind"`
	Sector                  *string           `json:"sector"`
	Region                  *string           `json:"region"`
	PortalURL               *string           `json:"portal_url"`
	PackagingRules          json.RawMessage   `json:"packaging_rules"`
	Contacts                *[]client.Contact `json:"contacts,omitempty"`
	CorrespondenceAddresses *[]string         `json:"correspondence_addresses,omitempty"`
	ArchivedAt              *time.Time        `json:"archived_at"`
	RecordVersion           int64             `json:"record_version"`
	CreatedAt               time.Time         `json:"created_at"`
	UpdatedAt               time.Time         `json:"updated_at"`
}

func bodyOfClient(c client.Client, held *client.Protected) clientBody {
	b := clientBody{
		ID: c.ID, Name: c.Name, Kind: c.Kind, Sector: c.Sector, Region: c.Region, PortalURL: c.PortalURL,
		PackagingRules: c.PackagingRules, ArchivedAt: c.ArchivedAt, RecordVersion: c.RecordVersion,
		CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	}
	if held != nil {
		contacts, addresses := held.Contacts, held.CorrespondenceAddresses
		if contacts == nil {
			contacts = []client.Contact{}
		}
		if addresses == nil {
			addresses = []string{}
		}
		b.Contacts, b.CorrespondenceAddresses = &contacts, &addresses
	}
	return b
}

func (h clientHandlers) list(c *gin.Context) {
	q, err := listQuery(c)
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
		Items      []clientBody `json:"items"`
		NextCursor *string      `json:"next_cursor"`
	}{Items: make([]clientBody, 0, len(page.Items))}
	for _, it := range page.Items {
		out.Items = append(out.Items, bodyOfClient(it, nil))
	}
	if page.Next != nil {
		cursor := encodeCursor(*page.Next)
		out.NextCursor = &cursor
	}
	c.JSON(http.StatusOK, out)
}

func (h clientHandlers) get(c *gin.Context) {
	id, ok := clientID(c)
	if !ok {
		return
	}
	res, err := h.svc.Get(c.Request.Context(), Caller(c), id)
	answer(c, http.StatusOK, res, err)
}

func (h clientHandlers) create(c *gin.Context) {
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
	var f client.Fields
	if err := DecodeJSON(raw, &f); err != nil {
		AbortWithError(c, err)
		return
	}
	f.Name = trimmed(f.Name)
	if err := Fields(checkFields(f, true)...); err != nil {
		AbortWithError(c, err)
		return
	}
	res, err := h.svc.Create(c.Request.Context(), Caller(c), key, f)
	answer(c, http.StatusCreated, res, err)
}

// updateBody is the ClientUpdate schema: the version read, and the fields to change.
type updateBody struct {
	RecordVersion *int64 `json:"record_version"`
	client.Fields
}

func (h clientHandlers) update(c *gin.Context) {
	id, ok := clientID(c)
	if !ok {
		return
	}
	raw, err := ReadBody(c)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	var b updateBody
	if err := DecodeJSON(raw, &b); err != nil {
		AbortWithError(c, err)
		return
	}
	b.Name = trimmed(b.Name)
	if err := Fields(append(checkFields(b.Fields, false), checkVersion(b.RecordVersion))...); err != nil {
		AbortWithError(c, err)
		return
	}
	res, err := h.svc.Update(c.Request.Context(), Caller(c), id, *b.RecordVersion, b.Fields)
	answer(c, http.StatusOK, res, err)
}

func (h clientHandlers) archive(c *gin.Context) {
	h.transition(c, h.svc.Archive)
}

func (h clientHandlers) restore(c *gin.Context) {
	h.transition(c, h.svc.Restore)
}

// transition reads the RecordVersionRequest of an archive or a restore.
func (h clientHandlers) transition(c *gin.Context, do func(context.Context, identity.Identity, uuid.UUID, int64) (clients.Result, error)) {
	id, ok := clientID(c)
	if !ok {
		return
	}
	raw, err := ReadBody(c)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	var b struct {
		RecordVersion *int64 `json:"record_version"`
	}
	if err := DecodeJSON(raw, &b); err != nil {
		AbortWithError(c, err)
		return
	}
	if err := Fields(checkVersion(b.RecordVersion)); err != nil {
		AbortWithError(c, err)
		return
	}
	res, err := do(c.Request.Context(), Caller(c), id, *b.RecordVersion)
	answer(c, http.StatusOK, res, err)
}

// answer renders a client, and marks a replay of a create key (LLD §4.3 item 3).
func answer(c *gin.Context, status int, res clients.Result, err error) {
	if err != nil {
		AbortWithError(c, err)
		return
	}
	if res.Replayed {
		c.Header("Idempotent-Replayed", "true")
	}
	c.JSON(status, bodyOfClient(res.Client, res.Protected))
}

func clientID(c *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("client_id"))
	if err != nil {
		AbortWithError(c, Validation("client_id", "is not a UUID"))
		return uuid.Nil, false
	}
	return id, true
}

func checkVersion(v *int64) *errcode.FieldError {
	if v == nil || *v < 1 {
		return &errcode.FieldError{Field: "record_version", Message: "is required and at least 1"}
	}
	return nil
}

func trimmed(f client.Field[string]) client.Field[string] {
	if f.Value != nil {
		s := strings.TrimSpace(*f.Value)
		f.Value = &s
	}
	return f
}

// checkFields holds the limits of the ClientCreate and ClientUpdate schemas. A create names a name and a kind.
func checkFields(f client.Fields, create bool) []*errcode.FieldError {
	var bad []*errcode.FieldError
	bad = append(bad,
		checkText("name", f.Name, maxClientName, create, false),
		checkKind(f.Kind, create),
		checkText("sector", f.Sector, maxClientTag, false, true),
		checkText("region", f.Region, maxClientTag, false, true),
		checkPortal(f.PortalURL),
		checkList("contacts", f.Contacts.Present, f.Contacts.Value == nil, listLen(f.Contacts.Value), client.MaxContacts),
		checkList("correspondence_addresses", f.CorrespondenceAddresses.Present, f.CorrespondenceAddresses.Value == nil, listLen(f.CorrespondenceAddresses.Value), client.MaxAddresses),
	)
	if f.Contacts.Value != nil {
		bad = append(bad, checkContacts(*f.Contacts.Value)...)
	}
	if f.CorrespondenceAddresses.Value != nil {
		for i, a := range *f.CorrespondenceAddresses.Value {
			bad = append(bad, Required(fmt.Sprintf("correspondence_addresses[%d]", i), &a, maxAddressLength))
		}
	}
	return bad
}

func listLen[T any](v *[]T) int {
	if v == nil {
		return 0
	}
	return len(*v)
}

// checkText checks a text field that is absent, null or set. required is for a create's name; nullable for the
// fields the schema marks nullable.
func checkText(field string, f client.Field[string], max int, required, nullable bool) *errcode.FieldError {
	switch {
	case !f.Present && required:
		return &errcode.FieldError{Field: field, Message: "is required"}
	case !f.Present:
		return nil
	case f.Value == nil && nullable:
		return nil
	case f.Value == nil:
		return &errcode.FieldError{Field: field, Message: "must not be null"}
	}
	return Required(field, f.Value, max)
}

func checkKind(f client.Field[string], required bool) *errcode.FieldError {
	if e := checkText("kind", f, maxClientName, required, false); e != nil || !f.Present {
		return e
	}
	if *f.Value != client.KindOwner && *f.Value != client.KindConsultant {
		return &errcode.FieldError{Field: "kind", Message: "is not owner or consultant"}
	}
	return nil
}

func checkPortal(f client.Field[string]) *errcode.FieldError {
	if e := checkText("portal_url", f, maxPortalURL, false, true); e != nil || f.Value == nil {
		return e
	}
	u, err := url.Parse(*f.Value)
	if err != nil || !strings.HasPrefix(*f.Value, "https://") || u.Host == "" {
		return &errcode.FieldError{Field: "portal_url", Message: "is not an https address"}
	}
	return nil
}

func checkList(field string, present, null bool, n, max int) *errcode.FieldError {
	switch {
	case !present:
		return nil
	case null:
		return &errcode.FieldError{Field: field, Message: "must not be null"}
	case n > max:
		return &errcode.FieldError{Field: field, Message: fmt.Sprintf("holds more than %d items", max)}
	}
	return nil
}

// checkContacts checks each contact and refuses an address that two contacts share, ignoring case and spaces
// (LLD §2.3 item 1).
func checkContacts(list []client.Contact) []*errcode.FieldError {
	var bad []*errcode.FieldError
	first := map[string]int{}
	for i, ct := range list {
		at := func(name string) string { return fmt.Sprintf("contacts[%d].%s", i, name) }
		bad = append(bad, Required(at("name"), &ct.Name, maxContactName), CheckText(at("phone"), ct.Phone, maxContactPhone), CheckText(at("role"), ct.Role, maxContactRole))
		if e := Required(at("email"), &ct.Email, maxContactEmail); e != nil {
			bad = append(bad, e)
			continue
		}
		if a, err := mail.ParseAddress(ct.Email); err != nil || a.Address != ct.Email {
			bad = append(bad, &errcode.FieldError{Field: at("email"), Message: "is not an email address"})
			continue
		}
		key := client.NormalizeEmail(ct.Email)
		if j, seen := first[key]; seen {
			bad = append(bad, &errcode.FieldError{Field: at("email"), Message: fmt.Sprintf("repeats contacts[%d].email", j)})
			continue
		}
		first[key] = i
	}
	return bad
}

// listQuery reads the query of the list: its filters, its page size and its cursor.
func listQuery(c *gin.Context) (client.ListQuery, error) {
	var bad []*errcode.FieldError
	q := client.ListQuery{Prefix: c.Query("name_prefix"), Kind: c.Query("kind")}
	bad = append(bad, CheckText("name_prefix", q.Prefix, maxNamePrefix))
	if q.Kind != "" && q.Kind != client.KindOwner && q.Kind != client.KindConsultant {
		bad = append(bad, &errcode.FieldError{Field: "kind", Message: "is not owner or consultant"})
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
		after, ok := decodeCursor[client.Position](raw)
		if !ok {
			return q, errcode.New(errcode.InvalidCursor, "")
		}
		q.After = &after
	}
	return q, nil
}

// cursor is the position a page ends at. It is opaque to callers (LLD §4.4).
type cursor struct {
	NameKey string    `json:"k"`
	ID      uuid.UUID `json:"i"`
}

// position is the shape of the position type of every name-ordered list.
type position = struct {
	NameKey string
	ID      uuid.UUID
}

func encodeCursor[P ~position](p P) string {
	pos := position(p)
	raw, _ := json.Marshal(cursor{NameKey: pos.NameKey, ID: pos.ID})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor[P ~position](s string) (P, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	// The JSON decoder turns bytes that are not UTF-8 into the replacement character, so they are refused before it.
	if err != nil || len(s) > maxCursor || !utf8.Valid(raw) {
		return P{}, false
	}
	var cur cursor
	// PostgreSQL holds no NUL in text, so a name key with one is no position a list gave.
	if err := DecodeJSON(raw, &cur); err != nil || cur.ID == uuid.Nil || strings.ContainsRune(cur.NameKey, 0) {
		return P{}, false
	}
	return P(position{NameKey: cur.NameKey, ID: cur.ID}), true
}
