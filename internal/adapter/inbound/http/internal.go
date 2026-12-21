package http

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/library"
	libsvc "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/library"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/records"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

// PromotionService is what the promotion route needs of the content library.
type PromotionService interface {
	Promote(ctx context.Context, tenantID uuid.UUID, key write.Key, p libsvc.Promotion) (libsvc.Promoted, error)
}

// RecordsService is what the match, records read and deletion routes need.
type RecordsService interface {
	Match(ctx context.Context, tenantID uuid.UUID, address string) ([]uuid.UUID, error)
	Read(ctx context.Context, tenantID uuid.UUID, from records.Position) (records.Page, error)
	Delete(ctx context.Context, tenantID uuid.UUID) error
}

// MeshCallers are the mesh principals the internal routes admit (LLD §6.3, contract §6).
type MeshCallers struct {
	TenderService   string
	TenderDeparture string
}

// InternalRoutes are the four mesh operations of the Tender Service (LLD §4.10, contract §4).
func InternalRoutes(promotions PromotionService, recs RecordsService, callers MeshCallers) Routes {
	h := internalHandlers{promotions: promotions, records: recs}
	tender, departure := []string{callers.TenderService}, []string{callers.TenderDeparture}
	return Routes{Internal: []Route{
		{Method: http.MethodPost, Path: "/tenants/:tenant_id/library/items", Handlers: []gin.HandlerFunc{h.promote}, Callers: tender},
		{Method: http.MethodPost, Path: "/tenants/:tenant_id/clients\\:match", Handlers: []gin.HandlerFunc{h.match}, Callers: tender},
		{Method: http.MethodGet, Path: "/tenants/:tenant_id/records", Handlers: []gin.HandlerFunc{h.read}, Callers: tender},
		{Method: http.MethodDelete, Path: "/tenants/:tenant_id/records", Handlers: []gin.HandlerFunc{h.delete}, Callers: departure},
	}}
}

type internalHandlers struct {
	promotions PromotionService
	records    RecordsService
}

// promotionRequest is the LibraryPromotionCreate schema.
type promotionRequest struct {
	Kind                   *string    `json:"kind"`
	Title                  *string    `json:"title"`
	Text                   *string    `json:"text"`
	DepartmentID           *uuid.UUID `json:"owning_department_id"`
	ValidUntil             *string    `json:"valid_until"`
	ReviewBy               *string    `json:"review_by"`
	SourceContentVersionID *uuid.UUID `json:"source_content_version_id"`
	SourceTenderID         *uuid.UUID `json:"source_tender_id"`
	RequestedByUserID      *uuid.UUID `json:"requested_by_user_id"`
}

func (b *promotionRequest) check() error {
	if b.Title != nil {
		title := strings.TrimSpace(*b.Title)
		b.Title = &title
	}
	return Fields(
		checkPromotionKind(b.Kind),
		Required("title", b.Title, library.MaxTitle),
		Required("text", b.Text, library.MaxAnswerText),
		requiredID("owning_department_id", b.DepartmentID),
		checkDay("valid_until", b.ValidUntil),
		checkDay("review_by", b.ReviewBy),
		requiredID("source_content_version_id", b.SourceContentVersionID),
		requiredID("source_tender_id", b.SourceTenderID),
		requiredID("requested_by_user_id", b.RequestedByUserID),
	)
}

func checkPromotionKind(kind *string) *errcode.FieldError {
	if kind == nil || *kind != library.KindApprovedAnswer {
		return &errcode.FieldError{Field: "kind", Message: "is required and is approved_answer"}
	}
	return nil
}

func (b promotionRequest) promotion() libsvc.Promotion {
	return libsvc.Promotion{
		Title: *b.Title, Text: *b.Text, DepartmentID: *b.DepartmentID, ValidUntil: b.ValidUntil, ReviewBy: b.ReviewBy,
		SourceContentVersionID: *b.SourceContentVersionID, SourceTenderID: *b.SourceTenderID, RequestedBy: *b.RequestedByUserID,
	}
}

func (h internalHandlers) promote(c *gin.Context) {
	raw, key, ok := keyedBody(c)
	if !ok {
		return
	}
	var b promotionRequest
	if err := DecodeJSON(raw, &b); err != nil {
		AbortWithError(c, err)
		return
	}
	if err := b.check(); err != nil {
		AbortWithError(c, err)
		return
	}
	res, err := h.promotions.Promote(c.Request.Context(), Caller(c).TenantID, *key, b.promotion())
	if err != nil {
		AbortWithError(c, err)
		return
	}
	if res.Replayed {
		c.Header("Idempotent-Replayed", "true")
	}
	status := http.StatusOK
	if res.Created {
		status = http.StatusCreated
	}
	c.JSON(status, gin.H{"item_id": res.ItemID, "version_id": res.VersionID, "version_no": res.VersionNo})
}

func (h internalHandlers) match(c *gin.Context) {
	raw, err := ReadBody(c)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	var b struct {
		Address *string `json:"address"`
	}
	if err := DecodeJSON(raw, &b); err != nil {
		AbortWithError(c, err)
		return
	}
	if err := Fields(checkEmail("address", b.Address)); err != nil {
		AbortWithError(c, err)
		return
	}
	ids, err := h.records.Match(c.Request.Context(), Caller(c).TenantID, *b.Address)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	if ids == nil {
		ids = []uuid.UUID{}
	}
	c.JSON(http.StatusOK, gin.H{"client_ids": ids})
}

// recordsPosition is the cursor of a records read. It names the kind and the last id read of it.
type recordsPosition position

type recordsPage struct {
	Items        []recordItem `json:"items"`
	NextCursor   *string      `json:"next_cursor"`
	RestoreEpoch int64        `json:"restore_epoch"`
}

// recordItem is an event payload with its type name in front.
type recordItem records.Item

func (i recordItem) MarshalJSON() ([]byte, error) {
	raw, err := json.Marshal(i.Payload)
	if err != nil {
		return nil, err
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	fields["type"], _ = json.Marshal(i.Type)
	return json.Marshal(fields)
}

func (h internalHandlers) read(c *gin.Context) {
	from, err := recordsFrom(c.Query("cursor"))
	if err != nil {
		AbortWithError(c, err)
		return
	}
	page, err := h.records.Read(c.Request.Context(), Caller(c).TenantID, from)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	out := recordsPage{Items: make([]recordItem, len(page.Items)), RestoreEpoch: page.RestoreEpoch}
	for i, it := range page.Items {
		out.Items[i] = recordItem(it)
	}
	if page.Next != nil {
		next := encodeCursor(recordsPosition{NameKey: page.Next.Kind, ID: page.Next.After})
		out.NextCursor = &next
	}
	c.JSON(http.StatusOK, out)
}

func recordsFrom(raw string) (records.Position, error) {
	if raw == "" {
		return records.Position{}, nil
	}
	pos, ok := decodeCursor[recordsPosition](raw)
	if !ok || !slices.Contains(records.Kinds(), pos.NameKey) {
		return records.Position{}, errcode.New(errcode.InvalidCursor, "")
	}
	return records.Position{Kind: pos.NameKey, After: pos.ID}, nil
}

func (h internalHandlers) delete(c *gin.Context) {
	if err := h.records.Delete(c.Request.Context(), Caller(c).TenantID); err != nil {
		AbortWithError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
