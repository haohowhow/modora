package httpapi

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

var (
	subPathSecretRE = regexp.MustCompile(`(/sub(?:-asset)?/)[^/\s?#]+`)
	rawTokenRE      = regexp.MustCompile(`\b(sub_tok_|mod_tok_|sess_)[0-9a-fA-F]+\b`)
)

// RedactPath replaces the token segment in /sub/<token>/... and /sub-asset/<token>/... paths.
func RedactPath(rawPath string) string {
	for _, prefix := range []string{"/sub-asset/", "/sub/"} {
		if strings.HasPrefix(rawPath, prefix) {
			rest := rawPath[len(prefix):]
			if slash := strings.IndexByte(rest, '/'); slash >= 0 {
				return prefix + "[REDACTED]" + rest[slash:]
			}
			if rest != "" {
				return prefix + "[REDACTED]"
			}
		}
	}
	return rawPath
}

// RedactSecrets masks /sub/<token>/ paths and known Modora token prefixes in log strings.
func RedactSecrets(s string) string {
	s = subPathSecretRE.ReplaceAllString(s, "${1}[REDACTED]")
	s = rawTokenRE.ReplaceAllString(s, "${1}[REDACTED]")
	return s
}

func accessLogMiddleware(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		if logger == nil {
			return
		}
		reqID, _ := c.Get(requestIDKey)
		idStr, _ := reqID.(string)
		logger.Info("http_request",
			"method", c.Request.Method,
			"path", RedactPath(c.Request.URL.Path),
			"status", c.Writer.Status(),
			"latency_ms", time.Since(start).Milliseconds(),
			"request_id", idStr,
			"client_ip", c.ClientIP(),
		)
	}
}

func safeRecoveryMiddleware(logger *slog.Logger) gin.HandlerFunc {
	return gin.CustomRecoveryWithWriter(io.Discard, func(c *gin.Context, recovered any) {
		reqID, _ := c.Get(requestIDKey)
		idStr, _ := reqID.(string)
		if logger != nil {
			logger.Error("http_panic",
				"request_id", idStr,
				"method", c.Request.Method,
				"path", RedactPath(c.Request.URL.Path),
				"error", RedactSecrets(fmt.Sprint(recovered)),
			)
		}
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
		c.Abort()
	})
}
