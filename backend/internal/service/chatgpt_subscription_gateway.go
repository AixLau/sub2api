package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/gin-gonic/gin"
)

func isChatGPTSubscriptionModel(model string) bool {
	model = strings.TrimSpace(model)
	return model != "" && isOpenAIOAuthServableModel(model) && !isOpenAIImageModel(model) &&
		!strings.HasPrefix(model, "text-embedding-") && !strings.HasPrefix(model, "omni-moderation-")
}

func normalizeChatGPTSubscriptionBody(body []byte) ([]byte, error) {
	var data map[string]json.RawMessage
	if err := json.Unmarshal(body, &data); err != nil || data == nil {
		return nil, fmt.Errorf("invalid Responses request body")
	}
	var model string
	if json.Unmarshal(data["model"], &model) != nil || !isChatGPTSubscriptionModel(model) {
		return nil, fmt.Errorf("model is not supported by ChatGPT subscription accounts")
	}
	if value := data["previous_response_id"]; len(value) != 0 && !bytes.Equal(value, []byte("null")) && !bytes.Equal(value, []byte(`""`)) {
		return nil, fmt.Errorf("ChatGPT subscription accounts need the full conversation in input; previous_response_id is not supported over HTTP")
	}
	delete(data, "previous_response_id")
	for _, field := range []string{
		"background", "conversation", "max_output_tokens", "max_tokens", "max_completion_tokens", "max_tool_calls", "metadata",
		"moderation", "multi_agent", "prompt", "prompt_cache_retention", "prompt_cache_options", "safety_identifier",
		"temperature", "top_logprobs", "top_p", "truncation", "user",
	} {
		delete(data, field)
	}
	data["store"], data["stream"] = json.RawMessage("false"), json.RawMessage("true")
	input := data["input"]
	switch {
	case len(input) == 0 || bytes.Equal(input, []byte("null")):
		data["input"] = json.RawMessage("[]")
	case input[0] == '"':
		data["input"], _ = json.Marshal([]map[string]any{{"type": "message", "role": "user", "content": input}})
	case input[0] == '[':
		var items []json.RawMessage
		if json.Unmarshal(input, &items) != nil {
			return nil, fmt.Errorf("invalid ChatGPT subscription input")
		}
		for i, raw := range items {
			var item map[string]json.RawMessage
			if json.Unmarshal(raw, &item) != nil || item == nil {
				return nil, fmt.Errorf("invalid ChatGPT subscription input item")
			}
			var typ, role string
			_ = json.Unmarshal(item["type"], &typ)
			_ = json.Unmarshal(item["role"], &role)
			if typ == "configuration_update" || typ == "item_reference" || typ == "compaction" || typ == "compaction_trigger" {
				return nil, fmt.Errorf("ChatGPT subscription accounts do not support input item %q over HTTP", typ)
			}
			if role == "system" {
				item["role"] = json.RawMessage(`"developer"`)
			}
			if typ == "additional_tools" {
				if err := validateChatGPTSubscriptionTools(item["tools"], 0); err != nil {
					return nil, err
				}
			}
			items[i], _ = json.Marshal(item)
		}
		data["input"], _ = json.Marshal(items)
	default:
		return nil, fmt.Errorf("ChatGPT subscription input must be text or an array")
	}
	if err := validateChatGPTSubscriptionTools(data["tools"], 0); err != nil {
		return nil, err
	}
	if raw := data["tool_choice"]; len(raw) > 0 && raw[0] == '{' {
		var choice struct{ Type string }
		if json.Unmarshal(raw, &choice) == nil && choice.Type != "" && choice.Type != "allowed_tools" && !chatGPTSubscriptionToolSupported(choice.Type) {
			return nil, fmt.Errorf("ChatGPT subscription accounts do not support tool choice %q", choice.Type)
		}
	}
	return json.Marshal(data)
}

func chatGPTSubscriptionToolSupported(typ string) bool {
	switch typ {
	case "function", "custom", "namespace", "web_search", "web_search_preview", "web_search_preview_2025_03_11":
		return true
	}
	return false
}

func validateChatGPTSubscriptionTools(raw json.RawMessage, depth int) error {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	var tools []struct {
		Type    string
		Tools   json.RawMessage
		Callers []string `json:"allowed_callers"`
	}
	if depth > 8 || json.Unmarshal(raw, &tools) != nil {
		return fmt.Errorf("invalid ChatGPT subscription tool declarations")
	}
	for _, tool := range tools {
		if !chatGPTSubscriptionToolSupported(tool.Type) {
			return fmt.Errorf("ChatGPT subscription accounts do not support tool %q", tool.Type)
		}
		for _, caller := range tool.Callers {
			if caller != "direct" {
				return fmt.Errorf("ChatGPT subscription accounts do not support programmatic tool calling")
			}
		}
		if err := validateChatGPTSubscriptionTools(tool.Tools, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func (s *OpenAIGatewayService) chatGPTSubscriptionUserAgent() string {
	if s != nil && s.openAITokenProvider != nil && s.openAITokenProvider.openAIOAuthService != nil {
		if sub := s.openAITokenProvider.openAIOAuthService.subscription; sub != nil {
			return sub.client.UserAgent()
		}
	}
	return openai.ChatGPTSubscriptionApp + "/dev"
}

func (s *OpenAIGatewayService) buildChatGPTSubscriptionRequest(ctx context.Context, method, endpoint, token string, body []byte) (*http.Request, error) {
	ctx = WithHTTPUpstreamProfile(WithHTTPUpstreamRedirectsDisabled(ctx), HTTPUpstreamProfileOpenAI)
	req, err := http.NewRequestWithContext(ctx, method, openai.ChatGPTSubscriptionResource+endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", s.chatGPTSubscriptionUserAgent())
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}
	return req, nil
}

func writeChatGPTSubscriptionRequestError(c *gin.Context, err error) {
	setOpsUpstreamError(c, http.StatusBadRequest, err.Error(), "")
	writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
}

func (s *OpenAIGatewayService) getChatGPTSubscriptionRequestCredential(ctx context.Context, account *Account) (string, string, error) {
	token, typ, err := s.GetAccessToken(ctx, account)
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return token, typ, err
	}
	status, message := http.StatusServiceUnavailable, "ChatGPT subscription credentials are temporarily unavailable"
	if infraerrors.Reason(err) == "CHATGPT_SUBSCRIPTION_REAUTHORIZE" {
		status, message = http.StatusUnauthorized, "The ChatGPT subscription account needs reauthorization"
	}
	return "", "", &UpstreamFailoverError{
		StatusCode: status, ClientStatusCode: http.StatusServiceUnavailable, ClientMessage: message,
		Stage: GatewayFailureStageAccountAuth, Scope: GatewayFailureScopeAccount,
		Reason: GatewayFailureReason("chatgpt_subscription_credential"), NextAccountAction: NextAccountRetry,
	}
}

func (s *OpenAIGatewayService) fetchChatGPTSubscriptionModels(ctx context.Context, account *Account) (*OpenAIModelsResponse, error) {
	token, _, err := s.GetAccessToken(ctx, account)
	if err != nil {
		return nil, err
	}
	req, err := s.buildChatGPTSubscriptionRequest(ctx, http.MethodGet, "/models", token, nil)
	if err != nil {
		return nil, err
	}
	request := openAIModelsRequest{
		url: req.URL.String(), headers: req.Header, proxyURL: upstreamModelsProxyURL(account),
		accountID: account.ID, credentialAccountID: account.ID, credentialAccount: account,
		accountConcurrency: account.Concurrency, useAPIKeyUpstream: true, standardModelsList: true,
	}
	return s.fetchCachedOpenAIModels(ctx, request, func(fetchCtx context.Context, etag string) (*OpenAIModelsResponse, error) {
		response, err := s.fetchOpenAIModelsUpstream(WithHTTPUpstreamRedirectsDisabled(fetchCtx), request, etag)
		if err != nil || response.NotModified {
			return response, err
		}
		body, err := standardOpenAIModelsBody(response.Body, false)
		if err != nil {
			return nil, invalidOpenAIModelsList(err)
		}
		var list struct {
			Object string            `json:"object"`
			Data   []json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(body, &list); err != nil {
			return nil, invalidOpenAIModelsList(err)
		}
		filtered := make([]json.RawMessage, 0, len(list.Data))
		for _, item := range list.Data {
			var model struct{ ID string }
			if json.Unmarshal(item, &model) == nil && isChatGPTSubscriptionModel(model.ID) {
				filtered = append(filtered, item)
			}
		}
		list.Data = filtered
		response.Body, err = json.Marshal(list)
		if err != nil {
			return nil, err
		}
		response.ETag = codexModelsManifestBodyETag(response.Body)
		return response, nil
	}, "")
}

func (s *AccountTestService) testChatGPTSubscription(c *gin.Context, account *Account, model, prompt, mode string) error {
	if s.openaiGatewayService == nil || mode == AccountTestModeCompact || !isChatGPTSubscriptionModel(model) {
		return s.sendErrorAndEnd(c, "This test is not supported by ChatGPT subscription accounts")
	}
	ctx := c.Request.Context()
	token, _, err := s.openaiGatewayService.GetAccessToken(ctx, account)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	payload := createOpenAITestPayload(model, false, prompt, s.accountTestPresetPromptEnabled(ctx))
	body, err := json.Marshal(payload)
	if err != nil {
		return s.sendErrorAndEnd(c, "Could not build ChatGPT subscription test")
	}
	body, err = normalizeChatGPTSubscriptionBody(body)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	req, err := s.openaiGatewayService.buildChatGPTSubscriptionRequest(ctx, http.MethodPost, "/responses", token, body)
	if err != nil {
		return s.sendErrorAndEnd(c, "Could not build ChatGPT subscription request")
	}
	metrics := newAccountTestMetrics()
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("X-Accel-Buffering", "no")
	s.sendEvent(c, TestEvent{Type: "test_start", Model: model})
	resp, err := s.openaiGatewayService.doOpenAIUpstream(req, upstreamModelsProxyURL(account), account)
	if err != nil {
		return s.sendErrorAndEnd(c, "ChatGPT subscription request failed")
	}
	defer func() { _ = resp.Body.Close() }()
	metrics.markResponse()
	if resp.StatusCode != http.StatusOK {
		return s.sendErrorAndEnd(c, fmt.Sprintf("ChatGPT subscription returned HTTP %d", resp.StatusCode))
	}
	return s.processOpenAIStream(c, resp.Body, metrics, &openAIAccountTestUsage{
		account: account, model: model, userAgent: req.UserAgent(), upstreamEndpoint: req.URL.Path, stream: true,
	})
}
