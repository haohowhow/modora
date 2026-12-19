package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"modora.local/server/internal/auth"
	"modora.local/server/internal/release"
	"modora.local/server/internal/unattended"
)

func registerSessionRoutes(api *gin.RouterGroup, opts Options) {
	api.GET("/sessions/current", func(c *gin.Context) {
		authenticated := false
		if opts.Auth != nil {
			ok, err := opts.Auth.ValidateSession(c.Request.Context(), sessionTokenFromRequest(c))
			if err == nil && ok {
				authenticated = true
			}
		}
		c.JSON(http.StatusOK, gin.H{"authenticated": authenticated})
	})

	api.POST("/sessions", func(c *gin.Context) {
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
		if strings.TrimSpace(body.Password) == "" {
			writeError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS", "请输入管理员密码")
			return
		}
		rawToken, expires, err := opts.Auth.Authenticate(c.Request.Context(), body.Password)
		if err != nil {
			switch {
			case errors.Is(err, auth.ErrAdminNotInitialized):
				writeError(c, http.StatusServiceUnavailable, "ADMIN_NOT_INITIALIZED", "administrator has not been initialized; run modora admin init")
			case errors.Is(err, auth.ErrInvalidCredentials):
				writeError(c, http.StatusUnauthorized, "INVALID_CREDENTIALS", "管理员密码不正确")
			default:
				writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to create session")
			}
			return
		}
		setSessionCookie(c, rawToken, expires, opts)
		c.JSON(http.StatusOK, gin.H{"authenticated": true})
	})

	api.DELETE("/sessions/current", func(c *gin.Context) {
		if opts.Auth != nil {
			_ = opts.Auth.RevokeSession(c.Request.Context(), sessionTokenFromRequest(c))
		}
		clearSessionCookie(c, opts)
		c.Status(http.StatusNoContent)
	})
}

func secureRequest(c *gin.Context, opts Options) bool {
	if c.Request.TLS != nil {
		return true
	}
	if strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
		return true
	}
	return false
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

func registerReleaseRoutes(api *gin.RouterGroup, svc *release.Service, authSvc *auth.Service) {
	modules := api.Group("/modules")
	modules.GET("", func(c *gin.Context) {
		items, err := svc.ListModules(c.Request.Context())
		if err != nil {
			writeServiceError(c, err)
			return
		}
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
		items, err := svc.ListSubscriptions(c.Request.Context())
		if err != nil {
			writeServiceError(c, err)
			return
		}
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
		items, err := svc.ListReleases(c.Request.Context(), c.Param("id"))
		if err != nil {
			writeServiceError(c, err)
			return
		}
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
		rec, secret, err := authSvc.CreateAPIToken(c.Request.Context(), actorFromContext(c), body.Name, body.Scopes, body.ExpiresInDays)
		if err != nil {
			switch {
			case errors.Is(err, auth.ErrInvalidTokenName), errors.Is(err, auth.ErrInvalidTokenScopes):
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

	api.GET("/audit-events", func(c *gin.Context) {
		events, err := svc.ListAuditEvents(c.Request.Context(), 100)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, events)
	})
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
	c.Data(http.StatusOK, "text/plain; charset=utf-8", result.Artifact)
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
			Enabled *bool `json:"enabled"`
		}
		if !decodeStrictJSON(c, &req) {
			return
		}
		if req.Enabled == nil {
			writeError(c, http.StatusBadRequest, "INVALID_REQUEST", "enabled is required")
			return
		}
		status, err := svc.SetEnabled(c.Request.Context(), *req.Enabled, actorFromContext(c))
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
