package http

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/library"
	libsvc "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/library"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

// LibraryService is what the library routes need of the content library.
type LibraryService interface {
	List(ctx context.Context, id identity.Identity, q library.ListQuery) (libsvc.Page, error)
	Get(ctx context.Context, id identity.Identity, itemID uuid.UUID) (libsvc.Shown, error)
	Versions(ctx context.Context, id identity.Identity, itemID uuid.UUID, q library.VersionQuery) (libsvc.VersionPage, error)
	Expiring(ctx context.Context, id identity.Identity, q library.ExpiryQuery) (libsvc.ExpiryPage, error)
	Create(ctx context.Context, id identity.Identity, key write.Key, d libsvc.Draft) (libsvc.Result, error)
	NewVersion(ctx context.Context, id identity.Identity, key write.Key, itemID uuid.UUID, expected int, c library.Content) (libsvc.Result, error)
	Retire(ctx context.Context, id identity.Identity, key write.Key, itemID uuid.UUID, expected int) (libsvc.Result, error)
	Restore(ctx context.Context, id identity.Identity, key write.Key, itemID uuid.UUID, expected int) (libsvc.Result, error)
}

// LibraryRoutes are the seven user operations of the content library and the expiry work list (LLD §4.8).
func LibraryRoutes(svc LibraryService) Routes {
	h := libraryHandlers{svc: svc}
	return Routes{User: []Route{
		{Method: http.MethodGet, Path: "/library/items", Handlers: []gin.HandlerFunc{h.list}},
		{Method: http.MethodPost, Path: "/library/items", Handlers: []gin.HandlerFunc{h.create}},
		{Method: http.MethodGet, Path: "/library/items/:item_id", Handlers: []gin.HandlerFunc{h.get}},
		{Method: http.MethodGet, Path: "/library/items/:item_id/versions", Handlers: []gin.HandlerFunc{h.versions}},
		{Method: http.MethodPost, Path: "/library/items/:item_id/versions", Handlers: []gin.HandlerFunc{h.newVersion}},
		{Method: http.MethodPost, Path: "/library/items/:item_id/retire", Handlers: []gin.HandlerFunc{h.retire}},
		{Method: http.MethodPost, Path: "/library/items/:item_id/restore", Handlers: []gin.HandlerFunc{h.restore}},
		{Method: http.MethodGet, Path: "/work-lists/library-expiry", Handlers: []gin.HandlerFunc{h.expiry}},
	}}
}

type libraryHandlers struct{ svc LibraryService }

// libraryVersionBody is the LibraryVersion schema. A list leaves summary and answer_text out, and a read of a version
// without them gets null, which the second pointer carries.
type libraryVersionBody struct {
	ID                  uuid.UUID   `json:"id"`
	ItemID              uuid.UUID   `json:"item_id"`
	VersionNo           int         `json:"version_no"`
	Title               string      `json:"title"`
	Summary             **string    `json:"summary,omitempty"`
	AnswerText          **string    `json:"answer_text,omitempty"`
	ValidUntil          *string     `json:"valid_until"`
	ReviewBy            *string     `json:"review_by"`
	DocumentVersionIDs  []uuid.UUID `json:"document_version_ids"`
	Retired             bool        `json:"retired"`
	RecordedBySubjectID uuid.UUID   `json:"recorded_by_subject_id"`
	CreatedAt           time.Time   `json:"created_at"`
}

func bodyOfVersion(v library.Version, held *library.Protected) libraryVersionBody {
	b := libraryVersionBody{
		ID: v.ID, ItemID: v.ItemID, VersionNo: v.No, Title: v.Title, ValidUntil: v.ValidUntil, ReviewBy: v.ReviewBy,
		DocumentVersionIDs: v.DocumentIDs, Retired: v.Retired, RecordedBySubjectID: v.RecordedBy, CreatedAt: v.CreatedAt,
	}
	if b.DocumentVersionIDs == nil {
		b.DocumentVersionIDs = []uuid.UUID{}
	}
	if held != nil {
		b.Summary, b.AnswerText = &held.Summary, &held.AnswerText
	}
	return b
}

// libraryItemBody is the LibraryItem schema.
type libraryItemBody struct {
	ID                     uuid.UUID          `json:"id"`
	Kind                   string             `json:"kind"`
	OwningDepartmentID     uuid.UUID          `json:"owning_department_id"`
	ClientID               *uuid.UUID         `json:"client_id"`
	SourceContentVersionID *uuid.UUID         `json:"source_content_version_id"`
	SourceTenderID         *uuid.UUID         `json:"source_tender_id"`
	Retired                bool               `json:"retired"`
	ExpiresOn              string             `json:"expires_on"`
	Expired                bool               `json:"expired"`
	Version                libraryVersionBody `json:"version"`
}

func bodyOfItem(s libsvc.Shown, withProtected bool) libraryItemBody {
	i := s.Entry.Item
	var held *library.Protected
	if withProtected {
		held = &s.Protected
	}
	return libraryItemBody{
		ID: i.ID, Kind: i.Kind, OwningDepartmentID: i.OwningDepartmentID, ClientID: i.ClientID,
		SourceContentVersionID: i.SourceContentVersionID, SourceTenderID: i.SourceTenderID, Retired: i.Retired,
		ExpiresOn: i.ExpiresOn, Expired: s.Expired, Version: bodyOfVersion(s.Entry.Version, held),
	}
}

// libraryExpiryBody is the LibraryExpiryItem schema.
type libraryExpiryBody struct {
	ItemID             uuid.UUID `json:"item_id"`
	Kind               string    `json:"kind"`
	OwningDepartmentID uuid.UUID `json:"owning_department_id"`
	Title              string    `json:"title"`
	VersionNo          int       `json:"version_no"`
	ExpiresOn          string    `json:"expires_on"`
	Expired            bool      `json:"expired"`
}

type libraryPage[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

// Cursors name the last row of a page. An item list is ordered by item id, a version list by number, and the expiry
// list by date and item id (LLD §4.4).
type (
	libraryItemPosition    position
	libraryVersionPosition position
	libraryExpiryPosition  position
)

func (h libraryHandlers) list(c *gin.Context) {
	q, err := libraryListQuery(c)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	page, err := h.svc.List(c.Request.Context(), Caller(c), q)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	out := libraryPage[libraryItemBody]{Items: make([]libraryItemBody, 0, len(page.Items))}
	for _, s := range page.Items {
		out.Items = append(out.Items, bodyOfItem(s, false))
	}
	if page.Next != nil {
		next := encodeCursor(libraryItemPosition{ID: *page.Next})
		out.NextCursor = &next
	}
	c.JSON(http.StatusOK, out)
}

func (h libraryHandlers) get(c *gin.Context) {
	id, ok := libraryItemID(c)
	if !ok {
		return
	}
	s, err := h.svc.Get(c.Request.Context(), Caller(c), id)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, bodyOfItem(s, true))
}

func (h libraryHandlers) versions(c *gin.Context) {
	id, ok := libraryItemID(c)
	if !ok {
		return
	}
	q, err := libraryVersionQuery(c, id)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	page, err := h.svc.Versions(c.Request.Context(), Caller(c), id, q)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	out := libraryPage[libraryVersionBody]{Items: make([]libraryVersionBody, 0, len(page.Items))}
	for _, v := range page.Items {
		out.Items = append(out.Items, bodyOfVersion(v.Version, &v.Protected))
	}
	if page.Next != nil {
		next := encodeCursor(libraryVersionPosition{NameKey: strconv.Itoa(*page.Next), ID: id})
		out.NextCursor = &next
	}
	c.JSON(http.StatusOK, out)
}

func (h libraryHandlers) expiry(c *gin.Context) {
	q, err := libraryExpiryQuery(c)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	page, err := h.svc.Expiring(c.Request.Context(), Caller(c), q)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	out := libraryPage[libraryExpiryBody]{Items: make([]libraryExpiryBody, 0, len(page.Items))}
	for _, s := range page.Items {
		i := s.Entry.Item
		out.Items = append(out.Items, libraryExpiryBody{
			ItemID: i.ID, Kind: i.Kind, OwningDepartmentID: i.OwningDepartmentID, Title: s.Entry.Version.Title,
			VersionNo: s.Entry.Version.No, ExpiresOn: i.ExpiresOn, Expired: s.Expired,
		})
	}
	if page.Next != nil {
		next := encodeCursor(libraryExpiryPosition{NameKey: page.Next.ExpiresOn, ID: page.Next.ItemID})
		out.NextCursor = &next
	}
	c.JSON(http.StatusOK, out)
}

// libraryContentBody is the content a create and a new version share.
type libraryContentBody struct {
	Title       *string      `json:"title"`
	Summary     *string      `json:"summary"`
	AnswerText  *string      `json:"answer_text"`
	ValidUntil  *string      `json:"valid_until"`
	ReviewBy    *string      `json:"review_by"`
	DocumentIDs *[]uuid.UUID `json:"document_version_ids"`
}

func (b libraryContentBody) content() library.Content {
	c := library.Content{Summary: b.Summary, AnswerText: b.AnswerText, ValidUntil: b.ValidUntil, ReviewBy: b.ReviewBy}
	if b.Title != nil {
		c.Title = *b.Title
	}
	if b.DocumentIDs != nil {
		c.DocumentIDs = *b.DocumentIDs
	}
	return c
}

// check holds the limits of the content in the LibraryItemCreate and LibraryVersionCreate schemas.
func (b *libraryContentBody) check() []*errcode.FieldError {
	if b.Title != nil {
		title := strings.TrimSpace(*b.Title)
		b.Title = &title
	}
	return []*errcode.FieldError{
		Required("title", b.Title, library.MaxTitle),
		optionalText("summary", b.Summary, library.MaxSummary),
		optionalText("answer_text", b.AnswerText, library.MaxAnswerText),
		checkDay("valid_until", b.ValidUntil),
		checkDay("review_by", b.ReviewBy),
		checkList("document_version_ids", b.DocumentIDs != nil, false, listLen(b.DocumentIDs), library.MaxDocuments),
	}
}

// optionalText checks a text the schema bounds above only, so an empty one is valid.
func optionalText(name string, s *string, max int) *errcode.FieldError {
	if s == nil {
		return nil
	}
	return CheckText(name, *s, max)
}

func checkDay(name string, s *string) *errcode.FieldError {
	if s == nil {
		return nil
	}
	if _, err := time.Parse(library.DateLayout, *s); err != nil {
		return &errcode.FieldError{Field: name, Message: "is not a date of the form YYYY-MM-DD"}
	}
	return nil
}

func checkExpected(v *int) *errcode.FieldError {
	if v == nil || *v < 1 {
		return &errcode.FieldError{Field: "expected_version_no", Message: "is required and at least 1"}
	}
	return nil
}

// libraryCreateBody is the LibraryItemCreate schema.
type libraryCreateBody struct {
	Kind         *string    `json:"kind"`
	DepartmentID *uuid.UUID `json:"owning_department_id"`
	ClientID     *uuid.UUID `json:"client_id"`
	libraryContentBody
}

func (h libraryHandlers) create(c *gin.Context) {
	raw, key, ok := keyedBody(c)
	if !ok {
		return
	}
	var b libraryCreateBody
	if err := DecodeJSON(raw, &b); err != nil {
		AbortWithError(c, err)
		return
	}
	bad := append(b.check(), checkLibraryKind(b.Kind), requiredID("owning_department_id", b.DepartmentID))
	if err := Fields(bad...); err != nil {
		AbortWithError(c, err)
		return
	}
	d := libsvc.Draft{Kind: *b.Kind, DepartmentID: *b.DepartmentID, ClientID: b.ClientID, Content: b.content()}
	res, err := h.svc.Create(c.Request.Context(), Caller(c), *key, d)
	answerLibrary(c, res, err)
}

func checkLibraryKind(kind *string) *errcode.FieldError {
	if kind == nil {
		return &errcode.FieldError{Field: "kind", Message: "is required"}
	}
	if !library.ValidKind(*kind) {
		return &errcode.FieldError{Field: "kind", Message: "is not a library kind"}
	}
	return nil
}

func requiredID(name string, id *uuid.UUID) *errcode.FieldError {
	if id == nil {
		return &errcode.FieldError{Field: name, Message: "is required"}
	}
	return nil
}

// libraryVersionCreateBody is the LibraryVersionCreate schema.
type libraryVersionCreateBody struct {
	ExpectedVersionNo *int `json:"expected_version_no"`
	libraryContentBody
}

func (h libraryHandlers) newVersion(c *gin.Context) {
	id, ok := libraryItemID(c)
	if !ok {
		return
	}
	raw, key, ok := keyedBody(c)
	if !ok {
		return
	}
	var b libraryVersionCreateBody
	if err := DecodeJSON(raw, &b); err != nil {
		AbortWithError(c, err)
		return
	}
	if err := Fields(append(b.check(), checkExpected(b.ExpectedVersionNo))...); err != nil {
		AbortWithError(c, err)
		return
	}
	res, err := h.svc.NewVersion(c.Request.Context(), Caller(c), *key, id, *b.ExpectedVersionNo, b.content())
	answerLibrary(c, res, err)
}

func (h libraryHandlers) retire(c *gin.Context) { h.flip(c, h.svc.Retire) }

func (h libraryHandlers) restore(c *gin.Context) { h.flip(c, h.svc.Restore) }

type libraryFlip func(context.Context, identity.Identity, write.Key, uuid.UUID, int) (libsvc.Result, error)

// flip reads the LibraryRetireRequest of a retirement or a return.
func (h libraryHandlers) flip(c *gin.Context, do libraryFlip) {
	id, ok := libraryItemID(c)
	if !ok {
		return
	}
	raw, key, ok := keyedBody(c)
	if !ok {
		return
	}
	var b struct {
		ExpectedVersionNo *int `json:"expected_version_no"`
	}
	if err := DecodeJSON(raw, &b); err != nil {
		AbortWithError(c, err)
		return
	}
	if err := Fields(checkExpected(b.ExpectedVersionNo)); err != nil {
		AbortWithError(c, err)
		return
	}
	res, err := do(c.Request.Context(), Caller(c), *key, id, *b.ExpectedVersionNo)
	answerLibrary(c, res, err)
}

// keyedBody reads the body and the Idempotency-Key of a write, and answers the failure itself.
func keyedBody(c *gin.Context) ([]byte, *write.Key, bool) {
	raw, err := ReadBody(c)
	if err != nil {
		AbortWithError(c, err)
		return nil, nil, false
	}
	key, err := IdempotencyKey(c, raw)
	if err != nil {
		AbortWithError(c, err)
		return nil, nil, false
	}
	return raw, key, true
}

// answerLibrary renders the item a write produced, and marks a replay of its key (LLD §4.3 item 3).
func answerLibrary(c *gin.Context, res libsvc.Result, err error) {
	if err != nil {
		AbortWithError(c, err)
		return
	}
	if res.Replayed {
		c.Header("Idempotent-Replayed", "true")
	}
	c.JSON(http.StatusCreated, bodyOfItem(res.Shown, true))
}

func libraryItemID(c *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("item_id"))
	if err != nil {
		AbortWithError(c, Validation("item_id", "is not a UUID"))
		return uuid.Nil, false
	}
	return id, true
}

// libraryListQuery reads the query of the item list (LLD §4.8).
func libraryListQuery(c *gin.Context) (library.ListQuery, error) {
	var bad []*errcode.FieldError
	q := library.ListQuery{Kind: c.Query("kind"), TitlePrefix: c.Query("title_prefix")}
	if q.Kind != "" && !library.ValidKind(q.Kind) {
		bad = append(bad, &errcode.FieldError{Field: "kind", Message: "is not a library kind"})
	}
	bad = append(bad, CheckText("title_prefix", q.TitlePrefix, library.MaxTitle))
	q.DepartmentID = queryUUID(c, "department_id", &bad)
	q.ClientID = queryUUID(c, "client_id", &bad)
	if raw, given := c.GetQuery("expiring_before"); given {
		bad = append(bad, checkDay("expiring_before", &raw))
		q.ExpiringBefore = &raw
	}
	switch c.Query("include_retired") {
	case "", "false":
	case "true":
		q.IncludeRetired = true
	default:
		bad = append(bad, &errcode.FieldError{Field: "include_retired", Message: "is not true or false"})
	}
	q.Limit = ParseLimit(c, &bad)
	if err := Fields(bad...); err != nil {
		return q, err
	}
	if raw := c.Query("cursor"); raw != "" {
		after, ok := decodeCursor[libraryItemPosition](raw)
		if !ok || after.NameKey != "" {
			return q, errcode.New(errcode.InvalidCursor, "")
		}
		q.After = &after.ID
	}
	return q, nil
}

// libraryVersionQuery reads the query of a version list. A cursor made for another item is not valid.
func libraryVersionQuery(c *gin.Context, itemID uuid.UUID) (library.VersionQuery, error) {
	var bad []*errcode.FieldError
	q := library.VersionQuery{Limit: ParseLimit(c, &bad)}
	if err := Fields(bad...); err != nil {
		return q, err
	}
	if raw := c.Query("cursor"); raw != "" {
		after, ok := decodeCursor[libraryVersionPosition](raw)
		no, err := strconv.Atoi(after.NameKey)
		if !ok || err != nil || no < 1 || after.ID != itemID {
			return q, errcode.New(errcode.InvalidCursor, "")
		}
		q.After = &no
	}
	return q, nil
}

// libraryExpiryQuery reads the query of the expiry work list.
func libraryExpiryQuery(c *gin.Context) (library.ExpiryQuery, error) {
	var bad []*errcode.FieldError
	q := library.ExpiryQuery{Limit: ParseLimit(c, &bad)}
	if err := Fields(bad...); err != nil {
		return q, err
	}
	if raw := c.Query("cursor"); raw != "" {
		after, ok := decodeCursor[libraryExpiryPosition](raw)
		if !ok || checkDay("cursor", &after.NameKey) != nil {
			return q, errcode.New(errcode.InvalidCursor, "")
		}
		q.After = &library.ExpiryPosition{ExpiresOn: after.NameKey, ItemID: after.ID}
	}
	return q, nil
}
