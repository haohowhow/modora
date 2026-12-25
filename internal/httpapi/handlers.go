package httpapi

import (
	"crypto/rand"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"modora.local/server/internal/auth"
	"modora.local/server/internal/mcp"
	"modora.local/server/internal/release"
	"modora.local/server/internal/surge"
	"modora.local/server/internal/unattended"
)

func registerSessionRoutes(api *gin.RouterGroup, opts Options) {
	api.GET("/sessions/current", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if !opts.ConsoleAuth.Password() {
			mode := opts.ConsoleAuth.Mode
			if consoleActor(c, opts.ConsoleAuth) == "" {
				c.JSON(http.StatusOK, gin.H{"authenticated": false, "authMode": mode})
				return
			}
			token, _ := c.Cookie(csrfCookieName)
			if token == "" {
				token = rand.Text()
				setCSRFCookie(c, token, time.Now().Add(30*24*time.Hour), opts)
			}
			c.JSON(http.StatusOK, gin.H{"authenticated": true, "authMode": mode, "csrfToken": token})
			return
		}
		rawSession := sessionTokenFromRequest(c)
		if opts.Auth != nil {
			ok, err := opts.Auth.ValidateSession(c.Request.Context(), rawSession)
			if err == nil && ok {
				csrfToken := auth.CSRFTokenForSession(rawSession)
				if existing, err := c.Cookie(csrfCookieName); err != nil || existing != csrfToken {
					setCSRFCookie(c, csrfToken, time.Now().UTC().Add(30*24*time.Hour), opts)
				}
				c.JSON(http.StatusOK, gin.H{"authenticated": true, "csrfToken": csrfToken})
				return
			}
		}
		c.JSON(http.StatusOK, gin.H{"authenticated": false})
	})

	api.POST("/sessions", func(c *gin.Context) {
		if !opts.ConsoleAuth.Password() {
			writeError(c, http.StatusForbidden, "PASSWORD_AUTH_DISABLED", "控制台密码登录未启用")
			return
		}
		if !checkCrossOrigin(c) {
			writeError(c, http.StatusForbidden, "CSRF_ORIGIN_REJECTED", "cross-origin write request rejected")
			return
		}
		var body struct {
			Password string `json:"password"`
		}
		if !decodeStrictJSON(c, &body) {
			return
		}
		if opts.Auth == nil {
			writeError(c, http.StatusServiceUnavailable, "AUTH_UNAVAILABLE", "authentication service is not configured")
			return
		}
		clientIP := c.ClientIP()
		if allowed, retryAfter := opts.LoginLimiter.Allow(clientIP); !allowed {
			secs := int(math.Ceil(retryAfter.Seconds()))
			if secs < 1 {
				secs = 1
			}
			c.Header("Retry-After", strconv.Itoa(secs))
			if opts.LoginLimiter.ShouldAuditBlock(clientIP) {
				_ = opts.Auth.RecordAudit(c.Request.Context(), "anonymous", "session.rate_limited", "session", "login", "管理员会话", "blocked", "登录失败次数过多，已暂时限流")
			}
			writeError(c, http.StatusTooManyRequests, "RATE_LIMITED", "登录尝试过于频繁，请稍后再试")
			return
		}
		if strings.TrimSpace(body.Password) == "" {
			opts.LoginLimiter.RecordFailure(clientIP)
			writeError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS", "请输入管理员密码")
			return
		}
		rawToken, expires, err := opts.Auth.Authenticate(c.Request.Context(), body.Password)
		if err != nil {
			switch {
			case errors.Is(err, auth.ErrAdminNotInitialized):
				writeError(c, http.StatusServiceUnavailable, "ADMIN_NOT_INITIALIZED", "administrator has not been initialized; run modora admin init")
			case errors.Is(err, auth.ErrInvalidCredentials):
				opts.LoginLimiter.RecordFailure(clientIP)
				writeError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS", "管理员密码不正确")
			default:
				writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to create session")
			}
			return
		}
		opts.LoginLimiter.Reset(clientIP)
		csrfToken := auth.CSRFTokenForSession(rawToken)
		setSessionCookie(c, rawToken, expires, opts)
		setCSRFCookie(c, csrfToken, expires, opts)
		c.JSON(http.StatusOK, gin.H{"authenticated": true, "csrfToken": csrfToken})
	})

	api.DELETE("/sessions/current", func(c *gin.Context) {
		if !opts.ConsoleAuth.Password() {
			writeError(c, http.StatusForbidden, "PASSWORD_AUTH_DISABLED", "控制台密码登录未启用")
			return
		}
		if !checkCrossOrigin(c) {
			writeError(c, http.StatusForbidden, "CSRF_ORIGIN_REJECTED", "cross-origin write request rejected")
			return
		}
		rawSession := sessionTokenFromRequest(c)
		if opts.Auth != nil && rawSession != "" {
			ok, err := opts.Auth.ValidateSession(c.Request.Context(), rawSession)
			if err == nil && ok {
				if !auth.ValidateCSRFToken(rawSession, strings.TrimSpace(c.GetHeader(csrfHeaderName))) {
					writeError(c, http.StatusForbidden, "CSRF_TOKEN_INVALID", "invalid or missing CSRF token")
					return
				}
			}
			_ = opts.Auth.RevokeSession(c.Request.Context(), rawSession)
		}
		clearSessionCookie(c, opts)
		clearCSRFCookie(c, opts)
		c.Status(http.StatusNoContent)
	})
}

func requestIsHTTPS(c *gin.Context) bool {
	if c.Request.TLS != nil {
		return true
	}
	remoteIP := c.RemoteIP()
	// Trust X-Forwarded-Proto only from loopback/local proxies (or standard test peer).
	if remoteIP == "127.0.0.1" || remoteIP == "::1" || remoteIP == "" {
		first := strings.TrimSpace(strings.Split(c.GetHeader("X-Forwarded-Proto"), ",")[0])
		if strings.EqualFold(first, "https") {
			return true
		}
	}
	return false
}

func secureRequest(c *gin.Context, opts Options) bool {
	_ = opts
	return requestIsHTTPS(c)
}

func setSessionCookie(c *gin.Context, token string, expires time.Time, opts Options) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  expires,
		MaxAge:   int(time.Until(expires).Seconds()),
		HttpOnly: true,
		Secure:   secureRequest(c, opts),
		SameSite: http.SameSiteLaxMode,
	})
}

func clearSessionCookie(c *gin.Context, opts Options) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secureRequest(c, opts),
		SameSite: http.SameSiteLaxMode,
	})
}

func setCSRFCookie(c *gin.Context, token string, expires time.Time, opts Options) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     csrfCookieName,
		Value:    token,
		Path:     "/",
		Expires:  expires,
		MaxAge:   int(time.Until(expires).Seconds()),
		HttpOnly: false,
		Secure:   secureRequest(c, opts),
		SameSite: http.SameSiteLaxMode,
	})
}

func clearCSRFCookie(c *gin.Context, opts Options) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     csrfCookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
		HttpOnly: false,
		Secure:   secureRequest(c, opts),
		SameSite: http.SameSiteLaxMode,
	})
}

func registerReleaseRoutes(api *gin.RouterGroup, svc *release.Service, authSvc *auth.Service) {
	modules := api.Group("/modules")
	modules.GET("", func(c *gin.Context) {
		limit, offset, ok := readPaginationQuery(c, 0, 200)
		if !ok {
			return
		}
		kind := strings.ToLower(strings.TrimSpace(c.Query("kind")))
		if kind != "" && kind != "url" && kind != "text" && kind != "file" {
			writeError(c, http.StatusBadRequest, "INVALID_REQUEST", "kind must be url, text, or file")
			return
		}
		enabled, ok := readOptionalBoolQuery(c, "enabled")
		if !ok {
			return
		}
		hasUpdate, ok := readOptionalBoolQuery(c, "has_update")
		if !ok {
			return
		}
		items, total, err := svc.ListModulesFiltered(c.Request.Context(), release.ModuleFilter{
			Query:     c.Query("q"),
			Kind:      kind,
			Enabled:   enabled,
			HasUpdate: hasUpdate,
			Limit:     limit,
			Offset:    offset,
		})
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.Header("X-Total-Count", strconv.Itoa(total))
		c.JSON(http.StatusOK, items)
	})
	modules.POST("", func(c *gin.Context) {
		var body struct {
			Mode                string   `json:"mode"`
			URLs                []string `json:"urls"`
			SourceModuleID      string   `json:"source_module_id"`
			SourceModuleIDCamel string   `json:"sourceModuleId"`
			Kind                string   `json:"kind"`
			Alias               string   `json:"alias"`
			SourceLabel         string   `json:"sourceLabel"`
			RawContent          string   `json:"rawContent"`
		}
		if !decodeStrictJSON(c, &body) {
			return
		}
		actor := actorFromContext(c)
		switch body.Mode {
		case "batch_urls":
			results := svc.BatchImportURLs(c.Request.Context(), actor, body.URLs)
			c.JSON(http.StatusOK, results)
			return
		case "clone_source":
			sourceID := body.SourceModuleID
			if sourceID == "" {
				sourceID = body.SourceModuleIDCamel
			}
			if strings.TrimSpace(sourceID) == "" {
				writeError(c, http.StatusBadRequest, "INVALID_REQUEST", "source_module_id is required")
				return
			}
			item, err := svc.DuplicateModule(c.Request.Context(), actor, sourceID, body.Alias)
			if err != nil {
				writeServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, item)
			return
		}
		item, err := svc.ImportText(c.Request.Context(), actor, release.ImportTextRequest{
			Kind:        body.Kind,
			Alias:       body.Alias,
			SourceLabel: body.SourceLabel,
			RawContent:  body.RawContent,
		})
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusCreated, item)
	})
	modules.POST("/updates/check-all", func(c *gin.Context) {
		result, err := svc.CheckAllUpdates(c.Request.Context(), actorFromContext(c))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, result)
	})
	modules.GET("/:id", func(c *gin.Context) {
		item, err := svc.GetModule(c.Request.Context(), c.Param("id"))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, item)
	})
	modules.PATCH("/:id", func(c *gin.Context) {
		var body struct {
			Alias   *string `json:"alias"`
			Enabled *bool   `json:"enabled"`
		}
		if !decodeStrictJSON(c, &body) {
			return
		}
		item, err := svc.UpdateModule(c.Request.Context(), actorFromContext(c), c.Param("id"), body.Alias, body.Enabled)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, item)
	})
	modules.DELETE("/:id", func(c *gin.Context) {
		if err := svc.ArchiveModule(c.Request.Context(), actorFromContext(c), c.Param("id")); err != nil {
			writeServiceError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	modules.POST("/:id/updates", func(c *gin.Context) {
		item, err := svc.CheckModuleUpdate(c.Request.Context(), actorFromContext(c), c.Param("id"))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, item)
	})
	modules.POST("/:id/updates/accept", func(c *gin.Context) {
		item, err := svc.AcceptModuleCandidate(c.Request.Context(), actorFromContext(c), c.Param("id"))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, item)
	})
	modules.POST("/:id/updates/dismiss", func(c *gin.Context) {
		item, err := svc.DismissModuleCandidate(c.Request.Context(), actorFromContext(c), c.Param("id"))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, item)
	})
	modules.GET("/:id/arguments", func(c *gin.Context) {
		views, err := svc.GetModuleArguments(c.Request.Context(), c.Param("id"))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, views)
	})
	modules.PATCH("/:id/arguments", func(c *gin.Context) {
		var body release.PatchArgumentsRequest
		if !decodeStrictJSON(c, &body) {
			return
		}
		if body.Set == nil {
			body.Set = map[string]string{}
		}
		if body.Unset == nil {
			body.Unset = []string{}
		}
		resp, err := svc.PatchModuleArguments(c.Request.Context(), actorFromContext(c), c.Param("id"), body)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, resp)
	})

	subs := api.Group("/subscriptions")
	subs.GET("", func(c *gin.Context) {
		limit, offset, ok := readPaginationQuery(c, 0, 200)
		if !ok {
			return
		}
		items, total, err := svc.ListSubscriptionsFiltered(c.Request.Context(), release.SubscriptionFilter{
			Query:  c.Query("q"),
			Limit:  limit,
			Offset: offset,
		})
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.Header("X-Total-Count", strconv.Itoa(total))
		c.JSON(http.StatusOK, items)
	})
	subs.POST("", func(c *gin.Context) {
		var body struct {
			Name              string `json:"name"`
			Slug              string `json:"slug"`
			Platform          string `json:"platform"`
			CoreVersion       string `json:"coreVersion"`
			AutoPublishPolicy string `json:"autoPublishPolicy"`
		}
		if !decodeStrictJSON(c, &body) {
			return
		}
		resp, err := svc.CreateSubscription(c.Request.Context(), actorFromContext(c), body.Name, body.Slug, body.Platform, body.CoreVersion, body.AutoPublishPolicy)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusCreated, resp)
	})
	subs.GET("/:id", func(c *gin.Context) {
		item, err := svc.GetSubscription(c.Request.Context(), c.Param("id"))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, item)
	})
	subs.PATCH("/:id", func(c *gin.Context) {
		var body struct {
			Name              *string `json:"name"`
			Platform          *string `json:"platform"`
			CoreVersion       *string `json:"coreVersion"`
			AutoPublishPolicy *string `json:"autoPublishPolicy"`
		}
		if !decodeStrictJSON(c, &body) {
			return
		}
		if body.AutoPublishPolicy != nil && *body.AutoPublishPolicy == "safe" {
			if kind, _ := c.Get(authKindKey); kind == "api" {
				tokScopes, _ := c.Get(tokenScopesKey)
				cast, _ := tokScopes.([]string)
				if !containsScope(cast, string(auth.ScopePublish)) {
					writeError(c, http.StatusForbidden, "FORBIDDEN", "API token is missing required scope: "+string(auth.ScopePublish))
					return
				}
			}
		}
		item, err := svc.UpdateSubscription(c.Request.Context(), actorFromContext(c), c.Param("id"), body.Name, body.Platform, body.CoreVersion, body.AutoPublishPolicy)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, item)
	})
	subs.POST("/:id/token/rotate", func(c *gin.Context) {
		resp, err := svc.RotateSubscriptionToken(c.Request.Context(), actorFromContext(c), c.Param("id"))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, resp)
	})
	subs.PUT("/:id/members", func(c *gin.Context) {
		var body struct {
			Members []release.SubscriptionMember `json:"members"`
		}
		if !decodeStrictJSON(c, &body) {
			return
		}
		rawIfMatch := strings.TrimSpace(c.GetHeader("If-Match"))
		if rawIfMatch == "" {
			writeError(c, http.StatusBadRequest, "IF_MATCH_REQUIRED", "If-Match header with draft revision is required")
			return
		}
		rawIfMatch = strings.Trim(rawIfMatch, `"`)
		ifMatch, err := strconv.Atoi(rawIfMatch)
		if err != nil {
			writeError(c, http.StatusBadRequest, "INVALID_IF_MATCH", "If-Match header must be a draft revision number")
			return
		}
		if body.Members == nil {
			body.Members = []release.SubscriptionMember{}
		}
		item, err := svc.UpdateSubscriptionMembers(c.Request.Context(), actorFromContext(c), c.Param("id"), body.Members, ifMatch)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, item)
	})
	subs.PUT("/:id/overrides", func(c *gin.Context) {
		var body struct {
			Overrides []surge.OverrideRule `json:"overrides"`
		}
		if !decodeStrictJSON(c, &body) {
			return
		}
		rawIfMatch := strings.TrimSpace(c.GetHeader("If-Match"))
		if rawIfMatch == "" {
			writeError(c, http.StatusBadRequest, "IF_MATCH_REQUIRED", "If-Match header with draft revision is required")
			return
		}
		rawIfMatch = strings.Trim(rawIfMatch, `"`)
		ifMatch, err := strconv.Atoi(rawIfMatch)
		if err != nil {
			writeError(c, http.StatusBadRequest, "INVALID_IF_MATCH", "If-Match header must be a draft revision number")
			return
		}
		if body.Overrides == nil {
			body.Overrides = []surge.OverrideRule{}
		}
		item, err := svc.UpdateSubscriptionOverrides(c.Request.Context(), actorFromContext(c), c.Param("id"), body.Overrides, ifMatch)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, item)
	})
	subs.GET("/:id/scripts", func(c *gin.Context) {
		items, err := svc.ListSubscriptionScripts(c.Request.Context(), c.Param("id"))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, items)
	})
	subs.POST("/:id/scripts/lock", func(c *gin.Context) {
		var body struct {
			ScriptName  string `json:"scriptName"`
			OriginalURL string `json:"originalUrl"`
			LockAll     bool   `json:"lockAll"`
		}
		if !decodeStrictJSON(c, &body) {
			return
		}
		if body.LockAll {
			locks, err := svc.LockAllSubscriptionScripts(c.Request.Context(), actorFromContext(c), c.Param("id"))
			if err != nil {
				writeServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, locks)
			return
		}
		if strings.TrimSpace(body.OriginalURL) == "" {
			writeError(c, http.StatusBadRequest, "INVALID_REQUEST", "originalUrl is required when lockAll is false")
			return
		}
		rec, err := svc.LockSubscriptionScript(c.Request.Context(), actorFromContext(c), c.Param("id"), body.ScriptName, body.OriginalURL)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, rec)
	})
	subs.DELETE("/:id/scripts/:lockId", func(c *gin.Context) {
		if err := svc.UnlockSubscriptionScript(c.Request.Context(), actorFromContext(c), c.Param("id"), c.Param("lockId")); err != nil {
			writeServiceError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	subs.POST("/:id/previews", func(c *gin.Context) {
		preview, err := svc.CreatePreview(c.Request.Context(), actorFromContext(c), c.Param("id"))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusCreated, preview)
	})
	subs.POST("/:id/releases", func(c *gin.Context) {
		var body release.PublishRequest
		if !decodeStrictJSON(c, &body) {
			return
		}
		if strings.TrimSpace(body.IdempotencyKey) == "" {
			body.IdempotencyKey = strings.TrimSpace(c.GetHeader("Idempotency-Key"))
		}
		resp, err := svc.PublishRelease(c.Request.Context(), actorFromContext(c), c.Param("id"), body)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusCreated, resp)
	})
	subs.GET("/:id/releases", func(c *gin.Context) {
		limit, offset, ok := readPaginationQuery(c, 0, 200)
		if !ok {
			return
		}
		items, total, err := svc.ListReleasesPaged(c.Request.Context(), c.Param("id"), limit, offset)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.Header("X-Total-Count", strconv.Itoa(total))
		c.JSON(http.StatusOK, items)
	})
	subs.POST("/:id/releases/:releaseId/pin", func(c *gin.Context) {
		item, err := svc.TogglePinRelease(c.Request.Context(), actorFromContext(c), c.Param("id"), c.Param("releaseId"))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, item)
	})
	subs.POST("/:id/rollback", func(c *gin.Context) {
		var body struct {
			ReleaseID string `json:"release_id"`
		}
		if !decodeStrictJSON(c, &body) {
			return
		}
		if strings.TrimSpace(body.ReleaseID) == "" {
			writeError(c, http.StatusBadRequest, "INVALID_REQUEST", "release_id is required")
			return
		}
		resp, err := svc.RollbackSubscription(c.Request.Context(), actorFromContext(c), c.Param("id"), body.ReleaseID)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, resp)
	})

	api.GET("/policies", func(c *gin.Context) {
		policies, err := svc.GetPolicyAllowlist(c.Request.Context())
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, policies)
	})
	api.PUT("/policies", func(c *gin.Context) {
		var body struct {
			Policies []string `json:"policies"`
		}
		if !decodeStrictJSON(c, &body) {
			return
		}
		if body.Policies == nil {
			body.Policies = []string{}
		}
		policies, err := svc.UpdatePolicyAllowlist(c.Request.Context(), actorFromContext(c), body.Policies)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, policies)
	})

	api.GET("/tokens", func(c *gin.Context) {
		if authSvc == nil {
			writeError(c, http.StatusServiceUnavailable, "AUTH_UNAVAILABLE", "authentication service is not configured")
			return
		}
		records, err := authSvc.ListAPITokens(c.Request.Context())
		if err != nil {
			writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to list tokens")
			return
		}
		c.JSON(http.StatusOK, records)
	})
	api.POST("/tokens", func(c *gin.Context) {
		var body struct {
			Name          string   `json:"name"`
			Scopes        []string `json:"scopes"`
			ExpiresInDays *int     `json:"expiresInDays"`
		}
		if !decodeStrictJSON(c, &body) {
			return
		}
		if authSvc == nil {
			writeError(c, http.StatusServiceUnavailable, "AUTH_UNAVAILABLE", "authentication service is not configured")
			return
		}
		if kind, _ := c.Get(authKindKey); kind == "api" {
			tokScopes, _ := c.Get(tokenScopesKey)
			cast, _ := tokScopes.([]string)
			for _, requested := range body.Scopes {
				if !containsScope(cast, strings.TrimSpace(requested)) {
					writeError(c, http.StatusForbidden, "FORBIDDEN", "API token cannot grant scope it does not possess: "+strings.TrimSpace(requested))
					return
				}
			}
		}
		rec, secret, err := authSvc.CreateAPIToken(c.Request.Context(), actorFromContext(c), body.Name, body.Scopes, body.ExpiresInDays)
		if err != nil {
			switch {
			case errors.Is(err, auth.ErrInvalidTokenName), errors.Is(err, auth.ErrInvalidTokenScopes), errors.Is(err, auth.ErrInvalidTokenExpiry):
				writeError(c, http.StatusBadRequest, "INVALID_TOKEN_REQUEST", err.Error())
			default:
				writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to create token")
			}
			return
		}
		c.JSON(http.StatusCreated, gin.H{"token": rec, "oneTimeSecret": secret})
	})
	api.POST("/tokens/:id/revoke", func(c *gin.Context) {
		if authSvc == nil {
			writeError(c, http.StatusServiceUnavailable, "AUTH_UNAVAILABLE", "authentication service is not configured")
			return
		}
		rec, err := authSvc.RevokeAPIToken(c.Request.Context(), actorFromContext(c), c.Param("id"))
		if err != nil {
			if errors.Is(err, auth.ErrTokenNotFound) {
				writeError(c, http.StatusNotFound, "TOKEN_NOT_FOUND", "未找到指定 API 令牌")
				return
			}
			writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to revoke token")
			return
		}
		c.JSON(http.StatusOK, rec)
	})

	api.GET("/notifications", func(c *gin.Context) {
		view, err := svc.GetNotificationConfig(c.Request.Context())
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, view)
	})
	api.PUT("/notifications", func(c *gin.Context) {
		var body release.UpdateNotificationConfigRequest
		if !decodeStrictJSON(c, &body) {
			return
		}
		view, err := svc.UpdateNotificationConfig(c.Request.Context(), actorFromContext(c), body)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, view)
	})
	api.POST("/notifications/test", func(c *gin.Context) {
		results, err := svc.TestNotification(c.Request.Context(), actorFromContext(c))
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, results)
	})

	api.GET("/audit-events", func(c *gin.Context) {
		limit, offset, ok := readPaginationQuery(c, 100, 200)
		if !ok {
			return
		}
		events, total, err := svc.ListAuditEventsFiltered(c.Request.Context(), release.AuditFilter{
			Query:  c.Query("q"),
			Action: c.Query("action"),
			Actor:  c.Query("actor"),
			Limit:  limit,
			Offset: offset,
		})
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.Header("X-Total-Count", strconv.Itoa(total))
		c.JSON(http.StatusOK, events)
	})
}

func readPaginationQuery(c *gin.Context, defaultLimit, maxLimit int) (int, int, bool) {
	limit := defaultLimit
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > maxLimit {
			writeError(c, http.StatusBadRequest, "INVALID_REQUEST", "limit must be an integer between 1 and "+strconv.Itoa(maxLimit))
			return 0, 0, false
		}
		limit = parsed
	}
	offset := 0
	if raw := strings.TrimSpace(c.Query("offset")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			writeError(c, http.StatusBadRequest, "INVALID_REQUEST", "offset must be a non-negative integer")
			return 0, 0, false
		}
		offset = parsed
	}
	return limit, offset, true
}

func readOptionalBoolQuery(c *gin.Context, name string) (*bool, bool) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return nil, true
	}
	val, err := strconv.ParseBool(raw)
	if err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_REQUEST", name+" must be a boolean")
		return nil, false
	}
	return &val, true
}

func handleSubscriptionDownload(c *gin.Context, svc *release.Service) {
	if svc == nil {
		writeError(c, http.StatusNotFound, "NOT_FOUND", "subscription service is not configured")
		return
	}
	file := c.Param("file")
	if !strings.HasSuffix(file, ".sgmodule") {
		writeError(c, http.StatusNotFound, "SUBSCRIPTION_NOT_FOUND", "订阅地址无效或已失效")
		return
	}
	slug := strings.TrimSuffix(file, ".sgmodule")
	if slug == "" {
		writeError(c, http.StatusNotFound, "SUBSCRIPTION_NOT_FOUND", "订阅地址无效或已失效")
		return
	}
	result, err := svc.DownloadByToken(c.Request.Context(), c.Param("token"), slug, c.GetHeader("If-None-Match"))
	if err != nil {
		writeServiceError(c, err)
		return
	}
	c.Header("ETag", result.ETag)
	c.Header("Cache-Control", "private, max-age=0, must-revalidate")
	c.Header("X-Content-Type-Options", "nosniff")
	if result.NotModified {
		c.Status(http.StatusNotModified)
		return
	}
	if c.Request.Method == http.MethodHead {
		c.Header("Content-Type", "text/plain; charset=utf-8")
		c.Header("Content-Length", strconv.Itoa(len(result.Artifact)))
		c.Status(http.StatusOK)
		return
	}
	c.Data(http.StatusOK, "text/plain; charset=utf-8", result.Artifact)
}

func handleScriptAssetDownload(c *gin.Context, svc *release.Service) {
	if svc == nil {
		writeError(c, http.StatusNotFound, "NOT_FOUND", "subscription service is not configured")
		return
	}
	file := c.Param("file")
	if !strings.HasSuffix(file, ".js") {
		writeError(c, http.StatusNotFound, "ASSET_NOT_FOUND", "脚本资源地址无效")
		return
	}
	sha := strings.TrimSuffix(file, ".js")
	result, err := svc.DownloadScriptAsset(c.Request.Context(), c.Param("token"), sha, c.GetHeader("If-None-Match"))
	if err != nil {
		writeServiceError(c, err)
		return
	}
	c.Header("ETag", result.ETag)
	c.Header("Cache-Control", "private, max-age=31536000, immutable")
	c.Header("X-Content-Type-Options", "nosniff")
	if result.NotModified {
		c.Status(http.StatusNotModified)
		return
	}
	if c.Request.Method == http.MethodHead {
		c.Header("Content-Type", "application/javascript; charset=utf-8")
		c.Header("Content-Length", strconv.Itoa(len(result.Artifact)))
		c.Status(http.StatusOK)
		return
	}
	c.Data(http.StatusOK, "application/javascript; charset=utf-8", result.Artifact)
}

func registerMCPRoutes(api *gin.RouterGroup, mcpSrv *mcp.Server) {
	api.POST("/mcp", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4*1024*1024)
		raw, err := io.ReadAll(c.Request.Body)
		if err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				writeError(c, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "MCP request body exceeds 4 MiB limit")
				return
			}
			writeError(c, http.StatusBadRequest, "INVALID_REQUEST", "failed to read MCP request body")
			return
		}
		scopes := []string{
			string(auth.ScopeRead),
			string(auth.ScopeWriteDraft),
			string(auth.ScopePublish),
			string(auth.ScopeRollback),
		}
		if kind, _ := c.Get(authKindKey); kind == "api" {
			if tokScopes, ok := c.Get(tokenScopesKey); ok {
				if cast, ok := tokScopes.([]string); ok {
					scopes = cast
				}
			}
		}
		respBytes, isNotif := mcpSrv.HandleRequest(c.Request.Context(), raw, actorFromContext(c), scopes)
		if isNotif || len(respBytes) == 0 {
			c.Status(http.StatusNoContent)
			return
		}
		c.Data(http.StatusOK, "application/json; charset=utf-8", respBytes)
	})
}

func registerUnattendedRoutes(api *gin.RouterGroup, svc UnattendedService) {
	group := api.Group("/unattended")

	group.GET("", func(c *gin.Context) {
		status, err := svc.Status(c.Request.Context())
		if err != nil {
			writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to load unattended status")
			return
		}
		c.JSON(http.StatusOK, status)
	})

	group.PUT("", func(c *gin.Context) {
		var req struct {
			Enabled      *bool `json:"enabled"`
			DirectUpdate *bool `json:"direct_update"`
		}
		if !decodeStrictJSON(c, &req) {
			return
		}
		if req.Enabled == nil {
			writeError(c, http.StatusBadRequest, "INVALID_REQUEST", "enabled is required")
			return
		}
		status, err := svc.UpdateMode(c.Request.Context(), *req.Enabled, req.DirectUpdate, actorFromContext(c))
		if err != nil {
			writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to update unattended mode")
			return
		}
		c.JSON(http.StatusOK, status)
	})

	group.GET("/runs", func(c *gin.Context) {
		limit, ok := readLimitQuery(c)
		if !ok {
			return
		}
		runs, err := svc.ListRuns(c.Request.Context(), limit)
		if err != nil {
			writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to list unattended runs")
			return
		}
		c.JSON(http.StatusOK, runs)
	})

	group.POST("/runs", func(c *gin.Context) {
		run, err := svc.RunOnce(c.Request.Context(), unattended.TriggerManual)
		if err != nil {
			switch {
			case errors.Is(err, unattended.ErrDisabled):
				writeError(c, http.StatusConflict, "UNATTENDED_DISABLED", "enable unattended mode before starting a manual run")
			case errors.Is(err, unattended.ErrAlreadyRunning):
				writeError(c, http.StatusConflict, "UNATTENDED_RUN_IN_PROGRESS", "an unattended run is already in progress")
			default:
				writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to execute unattended run")
			}
			return
		}
		c.JSON(http.StatusCreated, run)
	})

	group.GET("/runs/:id", func(c *gin.Context) {
		run, decisions, err := svc.GetRun(c.Request.Context(), c.Param("id"))
		if err != nil {
			if errors.Is(err, unattended.ErrRunNotFound) {
				writeError(c, http.StatusNotFound, "RUN_NOT_FOUND", "unattended run not found")
				return
			}
			writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to load unattended run")
			return
		}
		c.JSON(http.StatusOK, gin.H{"run": run, "decisions": decisions})
	})
}
