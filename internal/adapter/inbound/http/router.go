package http

import (
	"net/http"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/gin-gonic/gin"

	apispec "github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/api"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

const (
	UserPrefix     = "/api/v1"
	InternalPrefix = "/api/v1/internal"
)

type Config struct {
	Gin             gincommon.Config
	AppEnv          string
	RequestDeadline time.Duration
	DB              Pinger
	Info            []Dependency
	ShuttingDown    func() bool
	Routes          Routes
	FreshAuthMaxAge time.Duration
	Now             func() time.Time
	Log             port.Logger
	// Metrics counts the security events of LLD §7.4. Nil counts nothing.
	Metrics port.Metrics
}

func NewRouter(cfg Config) (*gin.Engine, error) {
	if cfg.AppEnv != "dev" {
		gin.SetMode(gin.ReleaseMode)
	}
	r := gin.New()
	r.UseRawPath = true
	r.RedirectTrailingSlash = false
	r.RedirectFixedPath = false
	r.HandleMethodNotAllowed = true

	cfg.Gin.RequestTimeout = cfg.RequestDeadline
	r.Use(gincommon.ObservabilityMiddlewares(cfg.Gin)...)

	ready := readyz(cfg.DB, cfg.Info, cfg.ShuttingDown)
	live := gincommon.HealthHandler()
	r.GET("/healthz", live)
	r.HEAD("/healthz", live)
	r.GET("/readyz", ready)
	r.HEAD("/readyz", ready)

	ops, err := apispec.Operations()
	if err != nil {
		return nil, err
	}
	protected := gincommon.ProtectedMiddlewares(cfg.Gin)
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	metrics := cfg.Metrics
	if metrics == nil {
		metrics = port.NopMetrics{}
	}
	// The service's own identity checks run first, so a refusal carries the codes of LLD §4.1; the platform's
	// protected chain then builds the request context for logging and propagation.
	internalChain := func(rt Route) []gin.HandlerFunc {
		chain := []gin.HandlerFunc{securityEvents(metrics), meshRoute, SystemIdentity(rt.Callers...), PathTenant("tenant_id", cfg.Log)}
		chain = append(chain, protected...)
		return append(chain, rt.Handlers...)
	}
	userChain := func(rt Route) []gin.HandlerFunc {
		chain := append([]gin.HandlerFunc{securityEvents(metrics), UserIdentity()}, protected...)
		if rt.FreshAuth {
			chain = append(chain, FreshAuthentication(cfg.FreshAuthMaxAge, now))
		}
		return append(chain, rt.Handlers...)
	}
	if err := register(r.Group(InternalPrefix), ops, cfg.Routes.Internal, internalChain); err != nil {
		return nil, err
	}
	if err := register(r.Group(UserPrefix), ops, cfg.Routes.User, userChain); err != nil {
		return nil, err
	}
	return r, nil
}

func meshRoute(c *gin.Context) {
	c.Set(meshKey, true)
	c.Next()
}

// securityEvents counts, once the chain has answered, a refusal that is a security event, whichever layer refused it.
func securityEvents(m port.Metrics) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
		if code, ok := c.Get(refusalKey); ok {
			if event, ok := securityEventOf[code.(string)]; ok {
				m.SecurityEvent(event)
			}
		}
	}
}

// MetricsHandler serves /metrics on the metrics port.
func MetricsHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/metrics", gincommon.MetricsHandler())
	return mux
}
