package http

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/domain/trade"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/trades"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/write"
)

// TradeService is what the trade routes need of the trade list.
type TradeService interface {
	List(ctx context.Context, id identity.Identity, q trade.ListQuery) (trades.Page, error)
	Create(ctx context.Context, id identity.Identity, key *write.Key, name string) (trades.Result, error)
	Update(ctx context.Context, id identity.Identity, tradeID uuid.UUID, version int64, name string) (trades.Result, error)
	Retire(ctx context.Context, id identity.Identity, tradeID uuid.UUID, version int64) (trades.Result, error)
	Restore(ctx context.Context, id identity.Identity, tradeID uuid.UUID, version int64) (trades.Result, error)
}

// TradeRoutes are the five operations of the trade list (LLD §4.7).
func TradeRoutes(svc TradeService) Routes {
	h := tradeHandlers{svc: svc}
	return Routes{User: []Route{
		{Method: http.MethodGet, Path: "/trades", Handlers: []gin.HandlerFunc{h.list}},
		{Method: http.MethodPost, Path: "/trades", Handlers: []gin.HandlerFunc{h.create}},
		{Method: http.MethodPatch, Path: "/trades/:trade_id", Handlers: []gin.HandlerFunc{h.update}},
		{Method: http.MethodPost, Path: "/trades/:trade_id/retire", Handlers: []gin.HandlerFunc{h.retire}},
		{Method: http.MethodPost, Path: "/trades/:trade_id/restore", Handlers: []gin.HandlerFunc{h.restore}},
	}}
}

type tradeHandlers struct{ svc TradeService }

// tradeBody is the Trade schema.
type tradeBody struct {
	ID            uuid.UUID  `json:"id"`
	Name          string     `json:"name"`
	RetiredAt     *time.Time `json:"retired_at"`
	RecordVersion int64      `json:"record_version"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

func bodyOfTrade(t trade.Trade) tradeBody {
	return tradeBody{ID: t.ID, Name: t.Name, RetiredAt: t.RetiredAt, RecordVersion: t.RecordVersion, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt}
}

func (h tradeHandlers) list(c *gin.Context) {
	q, err := tradeListQuery(c)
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
		Items      []tradeBody `json:"items"`
		NextCursor *string     `json:"next_cursor"`
	}{Items: make([]tradeBody, 0, len(page.Items))}
	for _, it := range page.Items {
		out.Items = append(out.Items, bodyOfTrade(it))
	}
	if page.Next != nil {
		cursor := encodeCursor(*page.Next)
		out.NextCursor = &cursor
	}
	c.JSON(http.StatusOK, out)
}

func tradeListQuery(c *gin.Context) (trade.ListQuery, error) {
	var bad []*errcode.FieldError
	var q trade.ListQuery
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
		after, ok := decodeCursor[trade.Position](raw)
		if !ok {
			return q, errcode.New(errcode.InvalidCursor, "")
		}
		q.After = &after
	}
	return q, nil
}

// tradeName trims a name and checks it against the 1 to 100 characters of the schemas.
func tradeName(name *string) (string, *errcode.FieldError) {
	if name == nil {
		return "", &errcode.FieldError{Field: "name", Message: "is required"}
	}
	s := strings.TrimSpace(*name)
	return s, Required("name", &s, trade.MaxName)
}

func (h tradeHandlers) create(c *gin.Context) {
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
	var b struct {
		Name *string `json:"name"`
	}
	if err := DecodeJSON(raw, &b); err != nil {
		AbortWithError(c, err)
		return
	}
	name, bad := tradeName(b.Name)
	if err := Fields(bad); err != nil {
		AbortWithError(c, err)
		return
	}
	res, err := h.svc.Create(c.Request.Context(), Caller(c), key, name)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	if res.Replayed {
		c.Header("Idempotent-Replayed", "true")
	}
	c.JSON(http.StatusCreated, bodyOfTrade(res.Trade))
}

func (h tradeHandlers) update(c *gin.Context) {
	id, ok := tradeID(c)
	if !ok {
		return
	}
	raw, err := ReadBody(c)
	if err != nil {
		AbortWithError(c, err)
		return
	}
	var b struct {
		RecordVersion *int64  `json:"record_version"`
		Name          *string `json:"name"`
	}
	if err := DecodeJSON(raw, &b); err != nil {
		AbortWithError(c, err)
		return
	}
	name, bad := tradeName(b.Name)
	if err := Fields(checkVersion(b.RecordVersion), bad); err != nil {
		AbortWithError(c, err)
		return
	}
	res, err := h.svc.Update(c.Request.Context(), Caller(c), id, *b.RecordVersion, name)
	answerTrade(c, res, err)
}

func (h tradeHandlers) retire(c *gin.Context)  { h.transition(c, h.svc.Retire) }
func (h tradeHandlers) restore(c *gin.Context) { h.transition(c, h.svc.Restore) }

// transition reads the RecordVersionRequest of a retirement or a return.
func (h tradeHandlers) transition(c *gin.Context, do func(context.Context, identity.Identity, uuid.UUID, int64) (trades.Result, error)) {
	id, ok := tradeID(c)
	if !ok {
		return
	}
	version, ok := recordVersion(c)
	if !ok {
		return
	}
	res, err := do(c.Request.Context(), Caller(c), id, version)
	answerTrade(c, res, err)
}

func answerTrade(c *gin.Context, res trades.Result, err error) {
	if err != nil {
		AbortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, bodyOfTrade(res.Trade))
}

// recordVersion reads the body of an archive, a restore or a retirement: the version the caller read.
func recordVersion(c *gin.Context) (int64, bool) {
	raw, err := ReadBody(c)
	if err != nil {
		AbortWithError(c, err)
		return 0, false
	}
	var b struct {
		RecordVersion *int64 `json:"record_version"`
	}
	if err := DecodeJSON(raw, &b); err != nil {
		AbortWithError(c, err)
		return 0, false
	}
	if err := Fields(checkVersion(b.RecordVersion)); err != nil {
		AbortWithError(c, err)
		return 0, false
	}
	return *b.RecordVersion, true
}

func tradeID(c *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("trade_id"))
	if err != nil {
		AbortWithError(c, Validation("trade_id", "is not a UUID"))
		return uuid.Nil, false
	}
	return id, true
}
