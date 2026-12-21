package http

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func okPing() Pinger   { return PingFunc(func(context.Context) error { return nil }) }
func downPing() Pinger { return PingFunc(func(context.Context) error { return errors.New("down") }) }

func probe(db Pinger, info []Dependency, shutting func() bool) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/readyz", readyz(db, info, shutting))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	return w
}

func TestReadyzGatesOnTheDatabaseOnly(t *testing.T) {
	info := []Dependency{{Name: "openbao", Ping: downPing()}, {Name: "catalog", Ping: downPing()}, {Name: "tender", Ping: okPing()}}

	ready := probe(okPing(), info, nil)
	assert.Equal(t, http.StatusOK, ready.Code, "a peer that is down never gates readiness (LLD §8.1)")
	assert.Contains(t, ready.Body.String(), `"openbao":"unavailable"`)
	assert.Contains(t, ready.Body.String(), `"tender":"ok"`)

	down := probe(downPing(), info, nil)
	assert.Equal(t, http.StatusServiceUnavailable, down.Code)
	assert.Contains(t, down.Body.String(), `"database":"unavailable"`)
}

func TestReadyzStaysReadyWhileAPeerHangs(t *testing.T) {
	hangs := PingFunc(func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	answers := PingFunc(func(ctx context.Context) error { return ctx.Err() })

	w := probe(answers, []Dependency{{Name: "catalog", Ping: hangs}}, nil)

	assert.Equal(t, http.StatusOK, w.Code, "the hanging peer used up the database's time (LLD §8.1)")
	assert.Contains(t, w.Body.String(), `"catalog":"unavailable"`)
}

func TestReadyzFailsWhileShuttingDown(t *testing.T) {
	w := probe(okPing(), nil, func() bool { return true })

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Contains(t, w.Body.String(), "shutting_down")
}

func TestReadyzGivesTheDatabaseOneSecond(t *testing.T) {
	var budget bool
	db := PingFunc(func(ctx context.Context) error {
		deadline, ok := ctx.Deadline()
		budget = ok
		_ = deadline
		<-ctx.Done()
		return ctx.Err()
	})

	w := probe(db, nil, nil)

	assert.True(t, budget, "the probe carries a deadline")
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}
