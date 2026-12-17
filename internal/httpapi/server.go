// Package httpapi provides the Gin HTTP server for health checks, management
// REST API (/api/v1), subscription downloads (/sub), and optional embedded UI.
package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/gin-gonic/gin"

	"modora.local/server/internal/auth"
	"modora.local/server/internal/config"
)

// ReadinessStore defines the minimal store operations required by health and meta endpoints.
type ReadinessStore interface {
	Ping(ctx context.Context) error
	SchemaVersion(ctx context.Context) (string, error)
}

// Options configures the HTTP router.
type Options struct {
	Build     config.BuildInfo
	Store     ReadinessStore
	KeyFile   string
	WebAssets fs.FS
}

// ErrorResponse is the standard Modora JSON error payload.
type ErrorResponse struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

const requestIDKey = "request_id"

// NewRouter constructs the Gin engine for Modora.
func NewRouter(opts Options) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(requestIDMiddleware())

	// Liveness probe: process status only.
	r.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	// Readiness probe: verifies database connectivity, migration version, and key status.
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
		c.JSON(status, gin.H{
			"status": state,
			"checks": checks,
		})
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

	r.NoRoute(func(c *gin.Context) {
		reqPath := c.Request.URL.Path
		if strings.HasPrefix(reqPath, "/api/") || strings.HasPrefix(reqPath, "/sub/") {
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
	reqID, _ := c.Get(requestIDKey)
	idStr, _ := reqID.(string)
	c.JSON(status, ErrorResponse{
		Code:      code,
		Message:   msg,
		RequestID: idStr,
	})
}
