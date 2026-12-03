package admin

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func chatGPTSubscriptionAdmin(c *gin.Context) (int64, bool) {
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 || adminaccess.RestrictedFromContext(c.Request.Context()) != nil {
		response.Error(c, http.StatusForbidden, "ChatGPT subscription authorization requires a panel administrator")
		return 0, false
	}
	c.Header("Cache-Control", "no-store")
	return subject.UserID, true
}

func (h *OpenAIOAuthHandler) ChatGPTSubscriptionCapabilities(c *gin.Context) {
	if _, ok := chatGPTSubscriptionAdmin(c); !ok {
		return
	}
	response.Success(c, gin.H{"enabled": h.openaiOAuthService != nil && h.openaiOAuthService.ChatGPTSubscriptionEnabled()})
}

func (h *OpenAIOAuthHandler) GenerateChatGPTSubscriptionURL(c *gin.Context) {
	adminID, ok := chatGPTSubscriptionAdmin(c)
	if !ok {
		return
	}
	var req struct {
		ProxyID   *int64 `json:"proxy_id"`
		AccountID int64  `json:"account_id" binding:"omitempty,min=1"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid ChatGPT subscription authorization request")
		return
	}
	var account *service.Account
	if req.AccountID > 0 {
		var err error
		account, err = h.adminService.GetAccount(c.Request.Context(), req.AccountID)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
	}
	result, err := h.openaiOAuthService.GenerateChatGPTSubscriptionURL(c.Request.Context(), adminID, req.ProxyID, account)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

type chatGPTSubscriptionCallback struct {
	SessionID string `json:"session_id" binding:"required"`
	Callback  string `json:"callback_url" binding:"required"`
}

func (h *OpenAIOAuthHandler) CreateChatGPTSubscriptionAccount(c *gin.Context) {
	adminID, ok := chatGPTSubscriptionAdmin(c)
	if !ok {
		return
	}
	var req struct {
		chatGPTSubscriptionCallback
		Name                    string            `json:"name" binding:"required"`
		Notes                   *string           `json:"notes"`
		Concurrency             int               `json:"concurrency" binding:"min=0"`
		Priority                int               `json:"priority" binding:"min=0"`
		RateMultiplier          *float64          `json:"rate_multiplier" binding:"omitempty,min=0"`
		LoadFactor              *int              `json:"load_factor" binding:"omitempty,max=10000"`
		GroupIDs                []int64           `json:"group_ids"`
		ExpiresAt               *int64            `json:"expires_at"`
		AutoPauseOnExpired      *bool             `json:"auto_pause_on_expired"`
		ConfirmMixedChannelRisk bool              `json:"confirm_mixed_channel_risk"`
		ModelMapping            map[string]string `json:"model_mapping"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Name) == "" {
		response.BadRequest(c, "Invalid ChatGPT subscription account settings")
		return
	}
	ctx := c.Request.Context()
	token, proxyID, err := h.openaiOAuthService.ExchangeChatGPTSubscription(ctx, adminID, 0, req.SessionID, req.Callback)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	credentials := h.openaiOAuthService.BuildAccountCredentials(token)
	if len(req.ModelMapping) != 0 {
		mapping := make(map[string]any, len(req.ModelMapping))
		for name, target := range req.ModelMapping {
			mapping[name] = target
		}
		credentials["model_mapping"] = mapping
	}
	account, err := h.adminService.CreateAccount(service.WithChatGPTSubscriptionAuthorization(ctx), &service.CreateAccountInput{
		Name: strings.TrimSpace(req.Name), Notes: req.Notes, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Credentials: credentials, ProxyID: proxyID, Concurrency: req.Concurrency, Priority: req.Priority,
		LoadFactor: req.LoadFactor, RateMultiplier: req.RateMultiplier, GroupIDs: req.GroupIDs,
		ExpiresAt: req.ExpiresAt, AutoPauseOnExpired: req.AutoPauseOnExpired, SkipMixedChannelCheck: req.ConfirmMixedChannelRisk,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.AccountFromService(account))
}

func (h *OpenAIOAuthHandler) ReauthorizeChatGPTSubscription(c *gin.Context) {
	adminID, ok := chatGPTSubscriptionAdmin(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	var req chatGPTSubscriptionCallback
	if err != nil || id <= 0 || c.ShouldBindJSON(&req) != nil {
		response.BadRequest(c, "Invalid ChatGPT subscription authorization request")
		return
	}
	ctx := c.Request.Context()
	if err := h.openaiOAuthService.ReauthorizeChatGPTSubscription(ctx, adminID, id, req.SessionID, req.Callback); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"reauthorized": true})
}

func (h *OpenAIOAuthHandler) DisconnectChatGPTSubscription(c *gin.Context) {
	if _, ok := chatGPTSubscriptionAdmin(c); !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid account ID")
		return
	}
	revoked, err := h.openaiOAuthService.DisconnectChatGPTSubscription(c.Request.Context(), id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"disconnected": true, "remote_revocation_confirmed": revoked})
}
