// Package desktopproxy manages credentials for the restricted Codex desktop relay.
package desktopproxy

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

type apiKeyReader interface {
	GetByID(context.Context, int64) (*service.APIKey, error)
}

type routes struct {
	store    deviceStore
	keys     apiKeyReader
	settings config.DesktopProxyConfig
}

func Register(v1 *gin.RouterGroup, keys *service.APIKeyService, client *redis.Client, cfg config.DesktopProxyConfig,
	apiKey middleware.APIKeyAuthMiddleware, user middleware.JWTAuthMiddleware, admin middleware.AdminAuthMiddleware, audit middleware.AuditLogMiddleware, limit *middleware.PanelRateLimiter, settings *service.SettingService,
) {
	if len(cfg.EdgeSecret) < 32 || keys == nil || client == nil {
		return
	}
	h := routes{store: deviceStore{redis: client}, keys: keys, settings: cfg}
	v1.POST("/desktop-proxy/setup-code", gin.HandlerFunc(apiKey), h.issueSetup)
	v1.POST("/desktop-proxy/enroll", limit.PublicIP(), h.enroll)
	v1.POST("/desktop-proxy/authorize", h.authorize)
	v1.DELETE("/desktop-proxy/enrollment", h.revokeEnrollment)
	panel := v1.Group("/desktop-proxy", gin.HandlerFunc(user), middleware.BackendModeUserGuard(settings), limit.Global())
	panel.GET("/devices", h.list(false))
	panel.DELETE("/devices/:device_id", h.revoke(false))
	ops := v1.Group("/admin/desktop-proxy/users/:user_id", gin.HandlerFunc(admin), limit.Global(), gin.HandlerFunc(audit), middleware.AdminComplianceGuard(settings))
	ops.GET("/devices", h.list(true))
	ops.DELETE("/devices/:device_id", h.revoke(true))
	ops.PUT("/block", h.block(true))
	ops.DELETE("/block", h.block(false))
}

func eligible(k *service.APIKey) bool {
	return k != nil && k.IsActive() && !k.IsExpired() && !k.IsQuotaExhausted() && k.User != nil && k.User.IsActive() &&
		k.Group != nil && k.Group.Status == service.StatusActive && domain.UsesOpenAIGateway(k.Group.Platform) &&
		len(k.IPWhitelist) == 0 && len(k.IPBlacklist) == 0
}

func (h routes) issueSetup(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	k, _ := middleware.GetAPIKeyFromContext(c)
	if !eligible(k) {
		response.Forbidden(c, "An active OpenAI-compatible API key without IP restrictions is required")
		return
	}
	code, err := h.store.issueSetup(c.Request.Context(), k.UserID, k.ID)
	switch {
	case errors.Is(err, errBlocked):
		response.Forbidden(c, "Desktop proxy is disabled for this user")
	case errors.Is(err, errSetupRate):
		response.Error(c, http.StatusTooManyRequests, "Too many desktop proxy setup codes")
	case err != nil:
		unavailable(c, err)
	default:
		response.Success(c, gin.H{"setup_code": code, "expires_in": int(setupTTL.Seconds())})
	}
}

func (h routes) enroll(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	method, code, _ := strings.Cut(c.GetHeader("Authorization"), " ")
	if !strings.EqualFold(method, "Bearer") {
		response.Unauthorized(c, "Invalid, expired or used setup code")
		return
	}
	ctx := c.Request.Context()
	grant, err := h.store.takeSetup(ctx, code)
	if errors.Is(err, redis.Nil) {
		response.Unauthorized(c, "Invalid, expired or used setup code")
		return
	}
	if err != nil {
		unavailable(c, err)
		return
	}
	k, err := h.keys.GetByID(ctx, grant.KeyID)
	if errors.Is(err, service.ErrAPIKeyNotFound) || (err == nil && (!eligible(k) || k.UserID != grant.UserID)) {
		response.Forbidden(c, "The API key linked to this setup code is no longer eligible")
		return
	}
	if err != nil {
		unavailable(c, err)
		return
	}
	d, credential, err := h.store.enroll(ctx, grant.UserID, grant.KeyID)
	switch {
	case errors.Is(err, errBlocked):
		response.Forbidden(c, "Desktop proxy is disabled for this user")
	case errors.Is(err, errDeviceLimit):
		response.Error(c, http.StatusConflict, "Revoke an existing desktop proxy device before enrolling another")
	case err != nil:
		unavailable(c, err)
	default:
		response.Success(c, gin.H{"username": strconv.FormatInt(grant.UserID, 10), "credential": credential, "expires_at": d.ExpiresAt})
	}
}

func (h routes) revokeEnrollment(c *gin.Context) {
	username, token, ok := c.Request.BasicAuth()
	id, valid := tokenID(token)
	userID, err := strconv.ParseInt(username, 10, 64)
	if !ok || !valid || err != nil || userID <= 0 {
		c.Status(http.StatusUnauthorized)
		return
	}
	// The device can remove only the entry it authenticates as. Unused or already
	// removed credentials receive the same result so the endpoint cannot enumerate devices.
	if err := h.store.redis.HDel(c.Request.Context(), deviceKey(userID), id).Err(); err != nil {
		unavailable(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h routes) authorize(c *gin.Context) {
	if subtle.ConstantTimeCompare([]byte(c.GetHeader("X-Desktop-Proxy-Secret")), []byte(h.settings.EdgeSecret)) != 1 {
		c.Status(http.StatusNotFound)
		return
	}
	username, token, ok := c.Request.BasicAuth()
	id, valid := tokenID(token)
	userID, err := strconv.ParseInt(username, 10, 64)
	if !ok || !valid || err != nil || userID <= 0 {
		c.Status(http.StatusUnauthorized)
		return
	}
	d, err := h.store.get(c.Request.Context(), userID, id)
	if errors.Is(err, redis.Nil) || errors.Is(err, errBlocked) {
		c.Status(http.StatusUnauthorized)
		return
	}
	if err != nil {
		unavailable(c, err)
		return
	}
	k, err := h.keys.GetByID(c.Request.Context(), d.KeyID)
	if errors.Is(err, service.ErrAPIKeyNotFound) || (err == nil && (!eligible(k) || k.UserID != userID)) {
		c.Status(http.StatusUnauthorized)
		return
	}
	if err != nil {
		unavailable(c, err)
		return
	}
	quota, err := h.store.charge(c.Request.Context(), userID, id)
	if err != nil {
		unavailable(c, err)
		return
	}
	if quota == -1 {
		c.Status(http.StatusUnauthorized)
		return
	}
	if quota == 0 {
		c.Status(http.StatusTooManyRequests)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Status(http.StatusNoContent)
}

func (h routes) list(admin bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, ok := scopedUser(c, admin)
		if !ok {
			return
		}
		ctx := c.Request.Context()
		devices, err := h.store.list(ctx, userID)
		if err != nil {
			unavailable(c, err)
			return
		}
		blocked, err := h.store.redis.Exists(ctx, blockedKey(userID)).Result()
		if err != nil {
			unavailable(c, err)
			return
		}
		c.Header("Cache-Control", "no-store")
		response.Success(c, gin.H{
			"devices":             devices,
			"blocked":             blocked != 0,
			"download_url":        h.settings.DownloadURL,
			"download_sha256":     h.settings.DownloadSHA256,
			"mac_download_url":    h.settings.MacDownloadURL,
			"mac_download_sha256": h.settings.MacDownloadSHA256,
		})
	}
}

func (h routes) revoke(admin bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, ok := scopedUser(c, admin)
		if !ok {
			return
		}
		id := c.Param("device_id")
		if len(id) != 64 || strings.IndexFunc(id, func(c rune) bool { return !strings.ContainsRune("0123456789abcdef", c) }) >= 0 {
			response.BadRequest(c, "Invalid device ID")
			return
		}
		if err := h.store.redis.HDel(c.Request.Context(), deviceKey(userID), id).Err(); err != nil {
			unavailable(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

func (h routes) block(disable bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, ok := scopedUser(c, true)
		if !ok {
			return
		}
		ctx := c.Request.Context()
		if disable {
			_, err := h.store.redis.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
				pipe.Set(ctx, blockedKey(userID), "1", 0)
				pipe.Del(ctx, deviceKey(userID))
				return nil
			})
			if err != nil {
				unavailable(c, err)
				return
			}
		} else if err := h.store.redis.Del(ctx, blockedKey(userID)).Err(); err != nil {
			unavailable(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

func scopedUser(c *gin.Context, admin bool) (int64, bool) {
	if admin {
		id, err := strconv.ParseInt(c.Param("user_id"), 10, 64)
		if err != nil || id <= 0 {
			response.BadRequest(c, "Invalid user ID")
			return 0, false
		}
		return id, true
	}
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "Authentication required")
		return 0, false
	}
	return subject.UserID, true
}

func unavailable(c *gin.Context, err error) {
	slog.ErrorContext(c.Request.Context(), "desktop proxy request failed", "route", c.FullPath(), "error", err)
	response.Error(c, http.StatusServiceUnavailable, "Desktop proxy is temporarily unavailable")
}
