// Package httpapi provides the Gin HTTP server for health checks, management
// REST API (/api/v1), subscription downloads (/sub), and optional embedded UI.
package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"modora.local/server/internal/auditctx"
	"modora.local/server/internal/auth"
	"modora.local/server/internal/config"
	"modora.local/server/internal/mcp"
	"modora.local/server/internal/release"
	"modora.local/server/internal/secret"
	"modora.local/server/internal/unattended"
)

// ReadinessStore defines the minimal store operations required by health and meta endpoints.
type ReadinessStore interface {
	Ping(ctx context.Context) error
	SchemaVersion(ctx context.Context) (string, error)
}

// UnattendedService exposes unattended-mode operations to the HTTP layer.
type UnattendedService interface {
	Status(ctx context.Context) (unattended.Status, error)
	SetEnabled(ctx context.Context, enabled bool, actor string) (unattended.Status, error)
	RunOnce(ctx context.Context, trigger unattended.Trigger) (unattended.Run, error)
	ListRuns(ctx context.Context, limit int) ([]unattended.Run, error)
	GetRun(ctx context.Context, id string) (unattended.Run, []unattended.Decision, error)
}

type keyCanaryVerifier interface {
	VerifyKeyCanary(ctx context.Context, box *secret.Box) error
}

// Options configures the HTTP router.
type Options struct {
	Build        config.BuildInfo
	Store        ReadinessStore
	KeyFile      string
	Box          *secret.Box
	Logger       *slog.Logger
	LoginLimiter *auth.LoginRateLimiter
	WebAssets    fs.FS
	Unattended   UnattendedService
	Auth         *auth.Service
	Release      *release.Service
	MCP          *mcp.Server
}

// ErrorResponse is the standard Modora JSON error payload.
type ErrorResponse struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	RequestID string         `json:"request_id"`
	Details   map[string]any `json:"details,omitempty"`
}

const (
	requestIDKey      = "request_id"
	actorKey          = "actor"
	authKindKey       = "auth_kind"
	tokenScopesKey    = "token_scopes"
	sessionCookieName = "modora_session"
	csrfCookieName    = "modora_csrf"
	csrfHeaderName    = "X-CSRF-Token"
)

// NewRouter constructs the Gin engine for Modora.
func NewRouter(opts Options) *gin.Engine {
	if opts.LoginLimiter == nil {
		opts.LoginLimiter = auth.NewLoginRateLimiter(0, 0, 0, nil)
	}
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(safeRecoveryMiddleware(opts.Logger))
	r.Use(requestIDMiddleware())
	r.Use(accessLogMiddleware(opts.Logger))

	r.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	r.GET("/readyz", func(c *gin.Context) {
		ctx := c.Request.Context()
		checks := gin.H{}
		ready := true

		if opts.Store == nil {
			checks["database"] = "unconfigured"
			ready = false
		} else if err := opts.Store.Ping(ctx); err != nil {
			checks["database"] = "unavailable"
			ready = false
		} else {
			checks["database"] = "ok"
			ver, err := opts.Store.SchemaVersion(ctx)
			if err != nil || ver == "" {
				checks["migrations"] = "pending"
				ready = false
			} else {
				checks["migrations"] = ver
			}
		}

		keyStatus := auth.ValidateKeyFile(opts.KeyFile)
		if keyStatus.Valid && opts.Box != nil {
			if verifier, ok := opts.Store.(keyCanaryVerifier); ok {
				if err := verifier.VerifyKeyCanary(ctx, opts.Box); err != nil {
					keyStatus = auth.KeyStatus{
						Configured: opts.KeyFile != "",
						Valid:      false,
						Error:      err.Error(),
					}
				}
			}
		}
		checks["key"] = keyStatus
		if !keyStatus.Valid {
			ready = false
		}

		status := http.StatusOK
		state := "ready"
		if !ready {
			status = http.StatusServiceUnavailable
			state = "not_ready"
		}
		c.JSON(status, gin.H{"status": state, "checks": checks})
	})

	api := r.Group("/api/v1")
	api.GET("/meta", func(c *gin.Context) {
		schemaVer := ""
		if opts.Store != nil {
			if v, err := opts.Store.SchemaVersion(c.Request.Context()); err == nil {
				schemaVer = v
			}
		}
		c.JSON(http.StatusOK, gin.H{
			"name":           "Modora",
			"version":        opts.Build.Version,
			"commit":         opts.Build.Commit,
			"build_time":     opts.Build.BuildTime,
			"schema_version": schemaVer,
			"webui_embedded": opts.WebAssets != nil,
		})
	})

	registerSessionRoutes(api, opts)

	protected := api.Group("")
	protected.Use(authMiddleware(opts.Auth))
	if opts.Release != nil {
		registerReleaseRoutes(protected, opts.Release, opts.Auth)
	}
	if opts.Unattended != nil {
		registerUnattendedRoutes(protected, opts.Unattended)
	}
	if opts.MCP != nil {
		registerMCPRoutes(protected, opts.MCP)
	}

	r.GET("/sub/:token/:file", func(c *gin.Context) {
		handleSubscriptionDownload(c, opts.Release)
	})
	r.GET("/sub-asset/:token/:file", func(c *gin.Context) {
		handleScriptAssetDownload(c, opts.Release)
	})

	r.NoRoute(func(c *gin.Context) {
		reqPath := c.Request.URL.Path
		if strings.HasPrefix(reqPath, "/api/") || strings.HasPrefix(reqPath, "/sub/") || strings.HasPrefix(reqPath, "/sub-asset/") {
			writeError(c, http.StatusNotFound, "NOT_FOUND", "resource not found")
			return
		}
		if opts.WebAssets == nil {
			writeError(c, http.StatusNotFound, "WEBUI_NOT_EMBEDDED", "frontend assets are served by Vite in development mode")
			return
		}
		serveSPA(c, opts.WebAssets)
	})

	return r
}

func serveSPA(c *gin.Context, assets fs.FS) {
	cleaned := strings.TrimPrefix(path.Clean("/"+c.Request.URL.Path), "/")
	if cleaned == "" {
		cleaned = "index.html"
	}

	if info, err := fs.Stat(assets, cleaned); err == nil && !info.IsDir() {
		http.FileServer(http.FS(assets)).ServeHTTP(c.Writer, c.Request)
		return
	}

	raw, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		writeError(c, http.StatusNotFound, "NOT_FOUND", "index.html missing from embedded assets")
		return
	}
	c.Data(http.StatusOK, "text/html; charset=utf-8", raw)
}

func requestIDMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		reqID := strings.TrimSpace(c.GetHeader("X-Request-ID"))
		if reqID == "" || len(reqID) > 64 {
			reqID = newRequestID()
		}
		c.Set(requestIDKey, reqID)
		c.Request = c.Request.WithContext(auditctx.WithRequestID(c.Request.Context(), reqID))
		c.Header("X-Request-ID", reqID)
		c.Next()
	}
}

func newRequestID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "req-fallback"
	}
	return hex.EncodeToString(b[:])
}

func writeError(c *gin.Context, status int, code, msg string) {
	writeErrorDetails(c, status, code, msg, nil)
}

func writeErrorDetails(c *gin.Context, status int, code, msg string, details map[string]any) {
	reqID, _ := c.Get(requestIDKey)
	idStr, _ := reqID.(string)
	c.JSON(status, ErrorResponse{
		Code:      code,
		Message:   msg,
		RequestID: idStr,
		Details:   details,
	})
}

func writeServiceError(c *gin.Context, err error) {
	var relErr *release.Error
	if errors.As(err, &relErr) {
		writeErrorDetails(c, relErr.Status, relErr.Code, relErr.Message, relErr.Details)
		return
	}
	writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
}

func decodeStrictJSON(c *gin.Context, dst any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8*1024*1024)
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_JSON", "request body must be valid JSON with expected fields")
		return false
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(c, http.StatusBadRequest, "INVALID_JSON", "request body must contain a single JSON object")
		return false
	}
	return true
}

func readLimitQuery(c *gin.Context) (int, bool) {
	limit := 20
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100 {
			writeError(c, http.StatusBadRequest, "INVALID_REQUEST", "limit must be an integer between 1 and 100")
			return 0, false
		}
		limit = parsed
	}
	return limit, true
}

func sessionTokenFromRequest(c *gin.Context) string {
	cookie, err := c.Cookie(sessionCookieName)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(cookie)
}

func authMiddleware(authSvc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		if authSvc == nil {
			writeError(c, http.StatusServiceUnavailable, "AUTH_UNAVAILABLE", "authentication service is not configured")
			c.Abort()
			return
		}
		if rawAuth := strings.TrimSpace(c.GetHeader("Authorization")); strings.HasPrefix(strings.ToLower(rawAuth), "bearer ") {
			rawToken := strings.TrimSpace(rawAuth[len("Bearer "):])
			info, ok, err := authSvc.VerifyAPIToken(c.Request.Context(), rawToken)
			if err != nil {
				writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to verify token")
				c.Abort()
				return
			}
			if !ok {
				writeError(c, http.StatusUnauthorized, "UNAUTHENTICATED", "invalid or revoked API token")
				c.Abort()
				return
			}
			required := requiredScope(c.Request.Method, c.Request.URL.Path)
			if !containsScope(info.Scopes, required) {
				writeError(c, http.StatusForbidden, "FORBIDDEN", "API token is missing required scope: "+required)
				c.Abort()
				return
			}
			actor := info.Name
			if actor == "" {
				actor = "api"
			}
			c.Set(actorKey, actor)
			c.Set(authKindKey, "api")
			c.Set(tokenScopesKey, info.Scopes)
			c.Next()
			return
		}
		if isUnsafeMethod(c.Request.Method) && !checkCrossOrigin(c) {
			writeError(c, http.StatusForbidden, "CSRF_ORIGIN_REJECTED", "cross-origin write request rejected")
			c.Abort()
			return
		}
		rawSession := sessionTokenFromRequest(c)
		ok, err := authSvc.ValidateSession(c.Request.Context(), rawSession)
		if err != nil {
			writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to verify session")
			c.Abort()
			return
		}
		if !ok {
			writeError(c, http.StatusUnauthorized, "UNAUTHENTICATED", "请先登录")
			c.Abort()
			return
		}
		if isUnsafeMethod(c.Request.Method) && !auth.ValidateCSRFToken(rawSession, strings.TrimSpace(c.GetHeader(csrfHeaderName))) {
			writeError(c, http.StatusForbidden, "CSRF_TOKEN_INVALID", "invalid or missing CSRF token")
			c.Abort()
			return
		}
		c.Set(actorKey, "admin")
		c.Set(authKindKey, "session")
		c.Next()
	}
}

func isUnsafeMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	default:
		return true
	}
}

func checkCrossOrigin(c *gin.Context) bool {
	if strings.EqualFold(strings.TrimSpace(c.GetHeader("Sec-Fetch-Site")), "cross-site") {
		return false
	}
	if origin := strings.TrimSpace(c.GetHeader("Origin")); origin != "" {
		return sameOrigin(origin, c.Request.Host)
	}
	if referer := strings.TrimSpace(c.GetHeader("Referer")); referer != "" {
		u, err := url.Parse(referer)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return false
		}
		return sameOrigin(u.Scheme+"://"+u.Host, c.Request.Host)
	}
	return true
}

func sameOrigin(origin, host string) bool {
	origin = strings.TrimRight(strings.ToLower(strings.TrimSpace(origin)), "/")
	host = strings.ToLower(strings.TrimSpace(host))
	if origin == "null" || origin == "" {
		return false
	}
	for _, prefix := range []string{"https://", "http://"} {
		if strings.HasPrefix(origin, prefix) {
			return origin[len(prefix):] == host
		}
	}
	return false
}

func requiredScope(method, path string) string {
	if method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions {
		return string(auth.ScopeRead)
	}
	clean := strings.TrimSuffix(path, "/")
	if clean == "/api/v1/mcp" {
		// Per-tool scopes are enforced inside mcp.Server on tools/call.
		return string(auth.ScopeRead)
	}
	parts := strings.Split(clean, "/")
	// /api/v1/subscriptions/{id}/releases or /rollback
	if len(parts) >= 6 && parts[1] == "api" && parts[2] == "v1" && parts[3] == "subscriptions" {
		switch parts[5] {
		case "releases":
			if len(parts) == 6 {
				return string(auth.ScopePublish)
			}
			if len(parts) >= 8 && parts[7] == "pin" {
				return string(auth.ScopePublish)
			}
		case "rollback":
			return string(auth.ScopeRollback)
		}
	}
	return string(auth.ScopeWriteDraft)
}

func containsScope(scopes []string, required string) bool {
	for _, scope := range scopes {
		if scope == required {
			return true
		}
	}
	return false
}

func actorFromContext(c *gin.Context) string {
	if actor, ok := c.Get(actorKey); ok {
		if s, ok := actor.(string); ok && s != "" {
			return s
		}
	}
	return "admin"
}
