package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

const (
	// OpenAIRequestScopedRetryWindow bounds provider-capacity retries while
	// keeping them independent from account pool retry counts.
	OpenAIRequestScopedRetryWindow               = 2 * time.Minute
	openAI429ErrorBodyReadLimit    int64         = 64 << 10
	openAI429ErrorBodyReadTimeout  time.Duration = 250 * time.Millisecond
)

type upstreamReadCanceler interface {
	CancelRead()
}

// readOpenAI429ErrorBody bounds only the error path after a 429 response has
// already arrived. The production HTTP body is cancelable through the request
// context, so the timer cancels the active read in place instead of starting a
// goroutine that could outlive the request.
func (s *OpenAIGatewayService) readOpenAI429ErrorBody(ctx context.Context, resp *http.Response) ([]byte, bool) {
	if resp == nil || resp.Body == nil {
		return nil, true
	}
	if ctx == nil {
		ctx = context.Background()
	}
	canceler, cancelable := resp.Body.(upstreamReadCanceler)
	if !cancelable {
		// Custom transports without a cancelable body retain the safe size bound;
		// silently spawning a reader goroutine would leak work on timeout.
		select {
		case <-ctx.Done():
			return nil, false
		default:
		}
		limited := &io.LimitedReader{R: resp.Body, N: openAI429ErrorBodyReadLimit + 1}
		body, _ := io.ReadAll(limited)
		complete := int64(len(body)) <= openAI429ErrorBodyReadLimit && limited.N > 0
		if len(body) > int(openAI429ErrorBodyReadLimit) {
			body = body[:openAI429ErrorBodyReadLimit]
		}
		return body, complete
	}
	stopContextCancel := context.AfterFunc(ctx, canceler.CancelRead)
	defer stopContextCancel()
	timer := time.AfterFunc(openAI429ErrorBodyReadTimeout, canceler.CancelRead)
	defer timer.Stop()
	limited := &io.LimitedReader{R: resp.Body, N: openAI429ErrorBodyReadLimit + 1}
	body, err := io.ReadAll(limited)
	complete := err == nil && int64(len(body)) <= openAI429ErrorBodyReadLimit && limited.N > 0
	if len(body) > int(openAI429ErrorBodyReadLimit) {
		body = body[:openAI429ErrorBodyReadLimit]
		complete = false
	}
	return body, complete
}

func logOpenAIInstructionsRequiredDebug(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	upstreamStatusCode int,
	upstreamMsg string,
	requestBody []byte,
	upstreamBody []byte,
) {
	msg := strings.TrimSpace(upstreamMsg)
	if !isOpenAIInstructionsRequiredError(upstreamStatusCode, msg, upstreamBody) {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	accountID := int64(0)
	accountName := ""
	if account != nil {
		accountID = account.ID
		accountName = strings.TrimSpace(account.Name)
	}

	userAgent := ""
	originator := ""
	if c != nil {
		userAgent = strings.TrimSpace(c.GetHeader("User-Agent"))
		originator = strings.TrimSpace(c.GetHeader("originator"))
	}

	fields := []zap.Field{
		zap.String("component", "service.openai_gateway"),
		zap.Int64("account_id", accountID),
		zap.String("account_name", accountName),
		zap.Int("upstream_status_code", upstreamStatusCode),
		zap.String("upstream_error_message", msg),
		zap.String("request_user_agent", userAgent),
		zap.Bool("codex_official_client_match", openai.IsCodexOfficialClientByHeaders(userAgent, originator)),
	}
	fields = appendCodexCLIOnlyRejectedRequestFields(fields, c, requestBody)

	logger.FromContext(ctx).With(fields...).Warn("OpenAI 上游返回 Instructions are required，已记录请求详情用于排查")
}

func isOpenAIInstructionsRequiredError(upstreamStatusCode int, upstreamMsg string, upstreamBody []byte) bool {
	if upstreamStatusCode != http.StatusBadRequest {
		return false
	}

	hasInstructionRequired := func(text string) bool {
		lower := strings.ToLower(strings.TrimSpace(text))
		if lower == "" {
			return false
		}
		if strings.Contains(lower, "instructions are required") {
			return true
		}
		if strings.Contains(lower, "required parameter: 'instructions'") {
			return true
		}
		if strings.Contains(lower, "required parameter: instructions") {
			return true
		}
		if strings.Contains(lower, "missing required parameter") && strings.Contains(lower, "instructions") {
			return true
		}
		return strings.Contains(lower, "instruction") && strings.Contains(lower, "required")
	}

	if hasInstructionRequired(upstreamMsg) {
		return true
	}
	if len(upstreamBody) == 0 {
		return false
	}

	errMsg := gjson.GetBytes(upstreamBody, "error.message").String()
	errMsgLower := strings.ToLower(strings.TrimSpace(errMsg))
	errCode := strings.ToLower(strings.TrimSpace(gjson.GetBytes(upstreamBody, "error.code").String()))
	errParam := strings.ToLower(strings.TrimSpace(gjson.GetBytes(upstreamBody, "error.param").String()))
	errType := strings.ToLower(strings.TrimSpace(gjson.GetBytes(upstreamBody, "error.type").String()))

	if errParam == "instructions" {
		return true
	}
	if hasInstructionRequired(errMsg) {
		return true
	}
	if strings.Contains(errCode, "missing_required_parameter") && strings.Contains(errMsgLower, "instructions") {
		return true
	}
	if strings.Contains(errType, "invalid_request") && strings.Contains(errMsgLower, "instructions") && strings.Contains(errMsgLower, "required") {
		return true
	}

	return false
}

// isOpenAITransientOverloadMessage recognizes the provider's transient overload
// and processing-failure wording on any error channel. Classification and client
// message extraction share it so both agree on what counts as an overload.
func isOpenAITransientOverloadMessage(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return false
	}
	if strings.Contains(lower, "an error occurred while processing your request") {
		return true
	}
	if strings.Contains(lower, "selected model is at capacity") {
		return true
	}
	if strings.Contains(lower, "currently overloaded") {
		return true
	}
	return strings.Contains(lower, "you can retry your request") &&
		strings.Contains(lower, "help.openai.com") &&
		strings.Contains(lower, "request id")
}

func isOpenAITransientProcessingError(upstreamStatusCode int, upstreamMsg string, upstreamBody []byte) bool {
	if upstreamStatusCode < http.StatusBadRequest {
		return false
	}

	switch openAIStreamFailedEventErrorCode(upstreamBody) {
	case "server_is_overloaded", "slow_down":
		return true
	}
	if isOpenAICapacityShedMessage(upstreamMsg) ||
		isOpenAICapacityShedMessage(gjson.GetBytes(upstreamBody, "error.message").String()) ||
		isOpenAICapacityShedMessage(gjson.GetBytes(upstreamBody, "response.error.message").String()) ||
		(!gjson.ValidBytes(upstreamBody) && isOpenAICapacityShedMessage(string(upstreamBody))) {
		return true
	}
	if upstreamStatusCode != http.StatusBadRequest && upstreamStatusCode != http.StatusServiceUnavailable {
		return false
	}
	if upstreamStatusCode != http.StatusBadRequest {
		return false
	}

	match := isOpenAITransientOverloadMessage

	if match(upstreamMsg) {
		return true
	}
	if len(upstreamBody) == 0 {
		return false
	}
	if match(gjson.GetBytes(upstreamBody, "error.message").String()) {
		return true
	}
	if match(gjson.GetBytes(upstreamBody, "response.error.message").String()) ||
		match(gjson.GetBytes(upstreamBody, "message").String()) {
		return true
	}
	// A valid JSON error may echo arbitrary request content. Only its explicit
	// error fields are authoritative; scan the whole body only for non-JSON
	// providers that return a plain-text error response.
	return !gjson.ValidBytes(upstreamBody) && match(string(upstreamBody))
}

func isOpenAICapacityShedMessage(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	return strings.Contains(lower, "server is overloaded") ||
		strings.Contains(lower, "server is currently overloaded") ||
		strings.Contains(lower, "servers are overloaded") ||
		strings.Contains(lower, "servers are currently overloaded")
}

const openAIConcurrentRequestsOverloadMessage = "Too many concurrent requests"

// The Codex upstream can wrap a concurrency rejection from its auth dependency
// in a 401. Require the explicit inner 503 and error before bypassing auth policy.
func isOpenAIWrappedConcurrencyOverload(statusCode int, body []byte) bool {
	if statusCode != http.StatusUnauthorized || gjson.GetBytes(body, "error.type").String() != "authentication_error" {
		return false
	}
	message := strings.TrimSpace(gjson.GetBytes(body, "error.message").String())
	inner, ok := strings.CutPrefix(message, "authentication failed (status=503):")
	if !ok || !gjson.Valid(inner) || gjson.Get(inner, "error").String() != openAIConcurrentRequestsOverloadMessage {
		return false
	}
	return gjson.ValidBytes(body) && extractUpstreamErrorCode(body) == "" &&
		gjson.GetBytes(body, "detail").String() != "Unauthorized" && !isOpenAIUpstreamAccessStateError("", body)
}

// isOpenAIProcessingFailure recognizes the provider's transient processing
// failure, including the semantic 502 carried inside an HTTP 200 SSE stream.
// Only error fields are authoritative; echoed request content is not evidence.
func isOpenAIProcessingFailure(statusCode int, message string, body []byte) bool {
	if statusCode != http.StatusBadRequest && (statusCode < 500 || statusCode >= 600) {
		return false
	}
	if isOpenAINonRetryableProtocolFailure(body) || isOpenAIContextWindowError(message, body) || isOpenAIUpstreamAccessStateError(message, body) {
		return false
	}
	if hit, _, _ := detectOpenAICyberPolicy(body); hit {
		return false
	}
	for _, path := range []string{"error.code", "response.error.code", "code"} {
		code := strings.ToLower(strings.TrimSpace(gjson.GetBytes(body, path).String()))
		switch code {
		case "", "server_error", "internal_error", "upstream_error":
		default:
			// Specific auth, rate-limit, policy and client errors keep their own
			// recovery policy even if their message includes the generic phrase.
			return false
		}
	}
	match := func(text string) bool {
		text = strings.ToLower(strings.TrimSpace(text))
		return strings.Contains(text, "an error occurred while processing your request") ||
			(strings.Contains(text, "you can retry your request") &&
				strings.Contains(text, "help.openai.com") && strings.Contains(text, "request id"))
	}
	if match(message) {
		return true
	}
	for _, path := range []string{"error.message", "response.error.message", "message"} {
		if match(gjson.GetBytes(body, path).String()) {
			return true
		}
	}
	return !gjson.ValidBytes(body) && match(string(body))
}

func isOpenAIRequestScopedCapacityShed(upstreamMsg string, upstreamBody []byte) bool {
	return isOpenAIUpstreamCapacityShedEvent(upstreamBody) ||
		isOpenAICapacityShedMessage(upstreamMsg) ||
		(!gjson.ValidBytes(upstreamBody) && isOpenAICapacityShedMessage(string(upstreamBody)))
}

// isOpenAIRequestScopedTransient reports whether a provider failure describes
// this request rather than the selected credential. Capacity shedding and the
// provider's transient overload signals are provider-wide: every account shares
// them, so switching credentials only burns the pool. They are retried on the
// same account inside the shared request-scoped retry window.
//
// The provider's explicit processing failure is wired on the HTTP 200 stream
// path instead (newOpenAIStreamFailoverErrorWithModel): non-2xx responses are
// already retried by the transport, and nesting both budgets would multiply the
// upstream calls.
func isOpenAIRequestScopedTransient(statusCode int, upstreamMsg string, upstreamBody []byte) bool {
	return isOpenAIRequestScopedCapacityShed(upstreamMsg, upstreamBody) ||
		isOpenAITransientProcessingError(statusCode, upstreamMsg, upstreamBody)
}

const openAIRequestScopedRetryMaxDelay = 8 * time.Second

func openAIRequestScopedRetryDelay(responseHeaders http.Header, responseBody []byte) time.Duration {
	type retryAfterValue struct {
		raw          string
		milliseconds bool
	}
	for _, value := range []retryAfterValue{
		{raw: responseHeaders.Get("Retry-After")},
		{raw: responseHeaders.Get("Retry-After-Ms"), milliseconds: true},
		{raw: gjson.GetBytes(responseBody, "error.headers.retry-after").String()},
		{raw: gjson.GetBytes(responseBody, "response.error.headers.retry-after").String()},
		{raw: gjson.GetBytes(responseBody, "error.headers.retry-after-ms").String(), milliseconds: true},
		{raw: gjson.GetBytes(responseBody, "response.error.headers.retry-after-ms").String(), milliseconds: true},
	} {
		raw := strings.TrimSpace(value.raw)
		if raw == "" {
			continue
		}
		var delay time.Duration
		var ok bool
		if value.milliseconds {
			delay, ok = parseOpenAIRequestScopedRetryDelayMilliseconds(raw)
		} else {
			delay, ok = parseOpenAIRequestScopedRetryDelay(raw)
		}
		if !ok || delay <= 0 {
			continue
		}
		if delay > openAIRequestScopedRetryMaxDelay {
			return openAIRequestScopedRetryMaxDelay
		}
		return delay
	}
	return 0
}

func parseOpenAIRequestScopedRetryDelay(raw string) (time.Duration, bool) {
	if seconds, err := strconv.ParseFloat(raw, 64); err == nil && seconds > 0 {
		return time.Duration(seconds * float64(time.Second)), true
	}
	if resetAt, err := http.ParseTime(raw); err == nil {
		delay := time.Until(resetAt)
		if delay > 0 {
			return delay, true
		}
	}
	return 0, false
}

func parseOpenAIRequestScopedRetryDelayMilliseconds(raw string) (time.Duration, bool) {
	if millis, err := strconv.ParseFloat(raw, 64); err == nil && millis > 0 {
		return time.Duration(millis * float64(time.Millisecond)), true
	}
	return 0, false
}

func isOpenAIContextWindowError(upstreamMsg string, upstreamBody []byte) bool {
	match := func(text string) bool {
		lower := strings.ToLower(strings.TrimSpace(text))
		if lower == "" {
			return false
		}
		if strings.Contains(lower, "context_too_large") || strings.Contains(lower, "context_length_exceeded") {
			return true
		}
		if strings.Contains(lower, "maximum context length") || strings.Contains(lower, "max context length") {
			return true
		}
		hasExceeded := strings.Contains(lower, "exceed") || strings.Contains(lower, "too large") || strings.Contains(lower, "too long")
		if strings.Contains(lower, "context window") && hasExceeded {
			return true
		}
		if strings.Contains(lower, "context length") && hasExceeded {
			return true
		}
		return strings.Contains(lower, "token limit") &&
			strings.Contains(lower, "context") &&
			hasExceeded
	}

	if match(upstreamMsg) {
		return true
	}
	if len(upstreamBody) == 0 {
		return false
	}
	for _, path := range []string{
		"error.message",
		"response.error.message",
		"message",
		"error.code",
		"response.error.code",
		"code",
	} {
		if match(gjson.GetBytes(upstreamBody, path).String()) {
			return true
		}
	}
	// Do not let echoed request content in a structured JSON error change the
	// retry/client-status classification. Plain-text upstream errors remain
	// supported by scanning the whole body only when it is not valid JSON.
	return !gjson.ValidBytes(upstreamBody) && match(string(upstreamBody))
}

func isOpenAIModelUnavailableForCodex(upstreamStatus int, upstreamMsg string, upstreamBody []byte) bool {
	if upstreamStatus != http.StatusBadRequest {
		return false
	}
	joined := strings.ToLower(strings.TrimSpace(upstreamMsg + " " + string(upstreamBody)))
	if joined == "" {
		return false
	}
	if strings.Contains(joined, "not supported when using codex with a chatgpt account") {
		return true
	}
	return strings.Contains(joined, "deprecated") && strings.Contains(joined, "no longer available")
}

func openAISubscriptionExhaustedMessage(c *gin.Context) string {
	if c == nil {
		return ""
	}
	var group *Group
	var sub *UserSubscription
	if value, ok := c.Get("subscription"); ok {
		if typed, ok := value.(*UserSubscription); ok {
			sub = typed
			group = typed.Group
		}
	}
	if group == nil {
		if apiKey := getAPIKeyFromContext(c); apiKey != nil {
			group = apiKey.Group
		}
	}
	if group == nil || !group.IsSubscriptionType() {
		return ""
	}
	name := strings.TrimSpace(group.Name)
	if name == "" {
		name = "订阅套餐"
	}
	remaining := 0.0
	if sub != nil {
		remaining = effectiveMonthlyLimit(group, sub) - sub.MonthlyUsageUSD
		if remaining < 0 {
			remaining = 0
		}
	}
	return fmt.Sprintf("套餐 %s 已无可用余额，剩余额度 %.2f USD，请续费或切换账号", name, remaining)
}

func openAIClientErrorForUpstream(c *gin.Context, upstreamStatus int, upstreamMsg string, body []byte) (int, string, string, bool) {
	if isOpenAIModelUnavailableForCodex(upstreamStatus, upstreamMsg, body) {
		return http.StatusBadRequest, "invalid_request_error", "该模型已被 OpenAI 官方弃用，请切换最新模型", true
	}

	// A non-transient upstream 400 is a client validation error. Returning it as
	// 502/upstream_error makes Codex retry the same invalid request, often several
	// times, while hiding the actionable validation message from the client.
	if upstreamStatus == http.StatusBadRequest && strings.TrimSpace(upstreamMsg) != "" {
		return http.StatusBadRequest, "invalid_request_error", upstreamMsg, true
	}

	errType := strings.ToLower(strings.TrimSpace(gjson.GetBytes(body, "error.type").String()))
	errMsg := strings.ToLower(strings.TrimSpace(gjson.GetBytes(body, "error.message").String()))

	if upstreamStatus == http.StatusTooManyRequests {
		if errType == "usage_limit_reached" {
			if msg := openAISubscriptionExhaustedMessage(c); msg != "" {
				return http.StatusTooManyRequests, "rate_limit_error", msg, true
			}
		}
		return http.StatusTooManyRequests, "rate_limit_error", "上游限流，请稍后重试", true
	}

	if upstreamStatus == http.StatusForbidden && (errType == "billing_error" || strings.Contains(errMsg, "insufficient balance")) {
		if msg := openAISubscriptionExhaustedMessage(c); msg != "" {
			return http.StatusForbidden, "billing_error", msg, true
		}
		return http.StatusForbidden, "billing_error", "上游计费失败，请检查余额或套餐状态", true
	}

	return 0, "", "", false
}

func (s *OpenAIGatewayService) shouldFailoverUpstreamError(statusCode int) bool {
	switch statusCode {
	case 401, 402, 403, 405, http.StatusRequestTimeout, 429, 529:
		return true
	default:
		return statusCode >= 500
	}
}

func (s *OpenAIGatewayService) shouldFailoverOpenAIUpstreamResponse(account *Account, statusCode int, upstreamMsg string, upstreamBody []byte) bool {
	if isOpenAIExplicitRefusal(upstreamBody) {
		return false
	}
	// cyber_policy is request-scoped even when an intermediary wraps the
	// provider response in a retryable 5xx status. Never punish or rotate the
	// selected credential for it.
	if hit, _, _ := detectOpenAICyberPolicy(upstreamBody); hit {
		return false
	}
	if isOpenAIContextWindowError(upstreamMsg, upstreamBody) {
		return false
	}
	if isOpenAIHTTPUpstreamAccessStateError(statusCode, upstreamMsg, upstreamBody) {
		return true
	}
	if isOpenAIRequestBodyTooLargeError(statusCode, upstreamMsg, upstreamBody) {
		return true
	}
	// A missing model is account/provider availability, not a malformed client
	// request. Keep this unconditional exception inside the OpenAI-compatible
	// gateway and require an eligible account so Anthropic/Gemini paths retain
	// their existing opt-in 400 behavior.
	// A bare forwarding service has no account-selection owner to consume a
	// failover sentinel. In that mode (used by direct/single-account callers),
	// preserve the deterministic upstream 400 instead of returning an unwritten
	// retry signal. Managed gateway instances always have an account repository;
	// their handler can exclude this account and actually select another one.
	if s != nil && s.accountRepo != nil && account != nil && account.IsOpenAICompatible() && statusCode == http.StatusBadRequest &&
		isOpenAICompatibleModelNotFound400(upstreamBody) {
		return true
	}
	if s.shouldFailoverUpstreamError(statusCode) {
		return true
	}
	return isOpenAITransientProcessingError(statusCode, upstreamMsg, upstreamBody)
}

func isOpenAICompatibleModelNotFound400(respBody []byte) bool {
	return isOpenAICompatibleModelNotFoundBody(respBody)
}

func isOpenAICompatibleModelNotFoundBody(respBody []byte) bool {
	code := strings.TrimSpace(extractUpstreamErrorCode(respBody))
	if code != "" {
		return strings.EqualFold(code, "model_not_found")
	}

	msg := strings.ToLower(strings.TrimSpace(extractUpstreamErrorMessage(respBody)))
	if msg == "" && !gjson.ValidBytes(respBody) {
		msg = strings.ToLower(strings.TrimSpace(string(respBody)))
	}
	return strings.Contains(msg, "unknown provider for model") ||
		strings.Contains(msg, "unknown model") ||
		strings.Contains(msg, "model not found") ||
		strings.Contains(msg, "model is not supported")
}

// IsOpenAICompatibleModelNotFound400 reports whether an OpenAI-compatible 400
// is an account-specific missing-model response eligible for failover.
func IsOpenAICompatibleModelNotFound400(respBody []byte) bool {
	return isOpenAICompatibleModelNotFound400(respBody)
}

// OpenAIRequestBodyTooLargeClientMessage is the fixed downstream message used
// after all account-specific request body limit failovers are exhausted.
const OpenAIRequestBodyTooLargeClientMessage = "Request payload is too large"

const openAIRequestBodyTooLargeReason = GatewayFailureReason("openai_request_body_too_large")

func isOpenAIRequestBodyTooLargeError(statusCode int, upstreamMsg string, upstreamBody []byte) bool {
	return statusCode == http.StatusRequestEntityTooLarge && !isOpenAIContextWindowError(upstreamMsg, upstreamBody)
}

func newOpenAIUpstreamFailoverError(
	statusCode int,
	responseHeaders http.Header,
	responseBody []byte,
	upstreamMsg string,
	retryableOnSameAccount bool,
) *UpstreamFailoverError {
	requestScopedCapacity := isOpenAIRequestScopedCapacityShed(upstreamMsg, responseBody)
	requestScopedTransient := isOpenAIRequestScopedTransient(statusCode, upstreamMsg, responseBody)
	failoverErr := &UpstreamFailoverError{
		StatusCode:             statusCode,
		ResponseBody:           responseBody,
		ResponseHeaders:        responseHeaders.Clone(),
		RetryableOnSameAccount: retryableOnSameAccount || requestScopedTransient,
		RequestScopedTransient: requestScopedTransient,
	}
	if requestScopedTransient {
		failoverErr.SameAccountRetryDeadline = time.Now().Add(OpenAIRequestScopedRetryWindow)
	}
	if requestScopedCapacity {
		failoverErr.SameAccountRetryDelay = openAIRequestScopedRetryDelay(responseHeaders, responseBody)
	}
	if isOpenAIRequestBodyTooLargeError(statusCode, upstreamMsg, responseBody) {
		failoverErr.RetryableOnSameAccount = false
		failoverErr.RequestScopedTransient = false
		failoverErr.Scope = GatewayFailureScopeAccount
		failoverErr.Reason = openAIRequestBodyTooLargeReason
		failoverErr.NextAccountAction = NextAccountRetry
		failoverErr.ClientStatusCode = http.StatusRequestEntityTooLarge
		failoverErr.ClientMessage = OpenAIRequestBodyTooLargeClientMessage
	}
	if isOpenAIResponseProtectionUnavailable(statusCode, upstreamMsg, responseBody) {
		setOpenAITransientFailureRetry(failoverErr, OpenAIResponseProtectionUnavailableReason, upstreamMsg)
	}
	if isOpenAIHTTPUpstreamAccessStateError(statusCode, upstreamMsg, responseBody) {
		failoverErr.RetryableOnSameAccount = false
		failoverErr.RequestScopedTransient = false
		failoverErr.Stage = GatewayFailureStageAccountAuth
		failoverErr.Scope = GatewayFailureScopeAccount
		failoverErr.Reason = OpenAIUpstreamAccessStateReason
		failoverErr.NextAccountAction = NextAccountRetry
		failoverErr.ClientStatusCode = http.StatusBadGateway
		failoverErr.ClientMessage = openAIUpstreamAccessUnavailableClientMessage
	} else if requestScopedCapacity {
		// Preserve the provider's actionable overload message; the raw body stays
		// available to Ops either way.
		failoverErr.ClientStatusCode = http.StatusServiceUnavailable
		failoverErr.ClientMessage = openAIProviderTransientClientMessage(upstreamMsg, responseBody, openAICapacityShedFallbackClientMessage)
	}
	return failoverErr
}

// setOpenAITransientFailureRetry assigns the handler-owned request retry budget,
// including non-pool OAuth accounts, independently of the account retry setting.
func setOpenAITransientFailureRetry(failure *UpstreamFailoverError, reason GatewayFailureReason, message string) {
	failure.RetryableOnSameAccount = true
	failure.RequestScopedTransient = true
	failure.SameAccountRetryMax = OpenAITransientFailureRetryLimit
	failure.Scope = GatewayFailureScopeRequest
	failure.Reason = reason
	failure.NextAccountAction = NextAccountRetry
	failure.ClientStatusCode = http.StatusBadGateway
	failure.ClientMessage = message
}

const (
	// OpenAIWrappedConcurrencyOverloadReason identifies the concurrency rejection
	// wrapped in a 401 by the provider's auth dependency.
	OpenAIWrappedConcurrencyOverloadReason = GatewayFailureReason("openai_upstream_concurrency_overload")

	// OpenAIResponseProtectionUnavailableReason identifies the provider-side
	// response protection dependency outage. It is deliberately exact: generic
	// 5xx responses retain the existing account failover policy.
	OpenAIResponseProtectionUnavailableReason = GatewayFailureReason("openai_response_protection_unavailable")
	// OpenAIProcessingFailureReason identifies the provider's explicit
	// "An error occurred while processing your request" stream failure.
	OpenAIProcessingFailureReason = GatewayFailureReason("openai_processing_failure")
	// OpenAIStreamReadFailureReason identifies a semantic stream_read_error
	// emitted before any client-visible output. It is request-scoped because the
	// upstream stream failed transiently, not because the OAuth credential is
	// unhealthy.
	OpenAIStreamReadFailureReason = GatewayFailureReason("openai_stream_read_failure")
	// OpenAITransientFailureRetryLimit is the number of additional attempts for
	// the typed provider failures above, before ordinary account failover.
	OpenAITransientFailureRetryLimit = 5
	// OpenAIStreamReadFailureRetryLimit keeps replay of a request whose upstream
	// stream failed bounded while covering the usual intermittent reset.
	OpenAIStreamReadFailureRetryLimit = 2
)

func isOpenAIResponseProtectionUnavailable(statusCode int, upstreamMsg string, upstreamBody []byte) bool {
	if statusCode != http.StatusBadGateway {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(upstreamMsg), "response protection is unavailable") {
		return true
	}
	for _, path := range []string{"error.message", "response.error.message", "message"} {
		if strings.EqualFold(strings.TrimSpace(gjson.GetBytes(upstreamBody, path).String()), "response protection is unavailable") {
			return true
		}
	}
	// Some upstreams return HTTP 502 with an SSE response.failed envelope rather
	// than a JSON error body. Match only the exact provider phrase in that body.
	return strings.Contains(strings.ToLower(string(upstreamBody)), "response protection is unavailable")
}

func (s *OpenAIGatewayService) newOpenAIAccountFailoverError(
	account *Account,
	statusCode int,
	responseHeaders http.Header,
	responseBody []byte,
	upstreamMsg string,
	shouldDisable bool,
	retryableOnSameAccount bool,
) *UpstreamFailoverError {
	return s.newOpenAIAccountFailoverErrorWithClassificationHeaders(account, statusCode, responseHeaders, responseHeaders, responseBody, upstreamMsg, shouldDisable, retryableOnSameAccount)
}

func (s *OpenAIGatewayService) newOpenAIAccountFailoverErrorWithClassificationHeaders(
	account *Account,
	statusCode int,
	responseHeaders http.Header,
	classificationHeaders http.Header,
	responseBody []byte,
	upstreamMsg string,
	shouldDisable bool,
	retryableOnSameAccount bool,
) *UpstreamFailoverError {
	if account != nil && account.Platform == PlatformOpenAI && isOpenAIWrappedConcurrencyOverload(statusCode, responseBody) {
		return &UpstreamFailoverError{
			StatusCode:             statusCode,
			ResponseBody:           responseBody,
			ResponseHeaders:        responseHeaders.Clone(),
			RetryableOnSameAccount: true,
			SameAccountRetryDelay:  5 * time.Second,
			SameAccountRetryMax:    1,
			RequestScopedTransient: true,
			Reason:                 OpenAIWrappedConcurrencyOverloadReason,
			NextAccountAction:      NextAccountRetry,
			ClientStatusCode:       http.StatusServiceUnavailable,
			ClientMessage:          openAIConcurrentRequestsOverloadMessage,
		}
	}
	oauth429Retry := s.shouldRetryOpenAIOAuth429OnSameAccountWithResponse(account, statusCode, shouldDisable, classificationHeaders, responseBody)
	failoverErr := newOpenAIUpstreamFailoverError(
		statusCode,
		responseHeaders,
		responseBody,
		upstreamMsg,
		retryableOnSameAccount || oauth429Retry,
	)
	if shouldDisable && account != nil && account.Platform == PlatformOpenAI && failoverErr.RequestScopedTransient {
		// A configured model cooldown takes precedence over capacity-shed replay.
		failoverErr.RetryableOnSameAccount = false
	}
	if oauth429Retry {
		failoverErr.SameAccountRetryDeadline = s.openAIOAuth429RetryDeadline(account)
		failoverErr.SameAccountRetryDelay = openAIOAuth429SameAccountRetryDelay(responseHeaders, failoverErr.SameAccountRetryDeadline)
	}
	return failoverErr
}

const (
	openAIUpstreamAccessUnavailableClientMessage = "Upstream access is temporarily unavailable, please retry later"
	// OpenAIUpstreamAccessStateReason marks a provider credential whose
	// account, workspace, or organization is unavailable.
	OpenAIUpstreamAccessStateReason = GatewayFailureReason("openai_upstream_access_state")
	// OpenAIHTTPContinuationUnsupportedReason identifies accounts that cannot
	// preserve an official Responses HTTP continuation without dropping state.
	OpenAIHTTPContinuationUnsupportedReason = GatewayFailureReason("openai_http_continuation_unsupported")
)

// isOpenAIUpstreamAccessStateError recognizes provider-side credential state
// failures only from explicit structured codes. Free-form messages may contain
// echoed user input, including inside stream terminal error.message fields.
func isOpenAIUpstreamAccessStateError(_ string, body []byte) bool {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return false
	}
	for _, path := range []string{"error.code", "response.error.code", "detail.code", "code"} {
		if isOpenAIUpstreamAccessStateCode(gjson.GetBytes(body, path).String()) {
			return true
		}
	}
	return false
}

func isOpenAIUpstreamAccessStateCode(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "deactivated_workspace" {
		return true
	}
	for _, subject := range []string{"workspace", "account", "organization", "org"} {
		for _, state := range []string{"deactivated", "disabled", "suspended"} {
			if value == subject+"_"+state || value == state+"_"+subject {
				return true
			}
		}
	}
	return false
}

// isOpenAIHTTPUpstreamAccessStateError is deliberately status-independent:
// known provider codes are durable evidence, while 401/403 messages without
// such a code must flow through the existing authentication/403 policies.
func isOpenAIHTTPUpstreamAccessStateError(_ int, _ string, body []byte) bool {
	return isOpenAIUpstreamAccessStateError("", body)
}

const (
	openAICapacityShedFallbackClientMessage      = "Upstream service is temporarily overloaded, please retry later"
	openAIProcessingFailureFallbackClientMessage = "Upstream request failed, please retry later"
)

// openAIProviderTransientClientMessage forwards the provider's own transient
// failure text so the client keeps the actionable upstream message instead of a
// gateway-authored replacement. The fallback only applies when the response
// carries no recognizable overload or processing-failure message at all.
func openAIProviderTransientClientMessage(upstreamMsg string, body []byte, fallback string) string {
	for _, candidate := range []string{
		upstreamMsg,
		gjson.GetBytes(body, "error.message").String(),
		gjson.GetBytes(body, "response.error.message").String(),
		gjson.GetBytes(body, "message").String(),
	} {
		candidate = sanitizeUpstreamErrorMessage(strings.TrimSpace(candidate))
		if candidate == "" {
			continue
		}
		if isOpenAICapacityShedMessage(candidate) || isOpenAITransientOverloadMessage(candidate) {
			return candidate
		}
	}
	return fallback
}

// IsOpenAIRequestBodyTooLarge reports whether another account may accept the
// same request even though the selected account rejected its serialized size.
func (e *UpstreamFailoverError) IsOpenAIRequestBodyTooLarge() bool {
	return e != nil && e.Reason == openAIRequestBodyTooLargeReason
}

// IsOpenAICapacityShed reports whether typed client fields were derived from a
// recognized provider overload rather than supplied by an unrelated failure.
func (e *UpstreamFailoverError) IsOpenAICapacityShed() bool {
	return e != nil && e.RequestScopedTransient &&
		(e.Reason == OpenAIWrappedConcurrencyOverloadReason || isOpenAIRequestScopedCapacityShed("", e.ResponseBody))
}

func marshalOpenAIUpstreamJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	out := buf.Bytes()
	if len(out) > 0 && out[len(out)-1] == '\n' {
		out = out[:len(out)-1]
	}
	return out, nil
}

func openAIUpstreamErrorBodyReadLimitForConfig(cfg *config.Config) int64 {
	limit := openAIUpstreamErrorBodyReadLimit
	if cfg != nil && cfg.Gateway.LogUpstreamErrorBody && cfg.Gateway.LogUpstreamErrorBodyMaxBytes > int(limit) {
		limit = int64(cfg.Gateway.LogUpstreamErrorBodyMaxBytes)
	}
	return limit
}

func (s *OpenAIGatewayService) readUpstreamErrorBody(resp *http.Response) []byte {
	if resp == nil || resp.Body == nil {
		return nil
	}
	cfg := (*config.Config)(nil)
	if s != nil {
		cfg = s.cfg
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, openAIUpstreamErrorBodyReadLimitForConfig(cfg)))
	return body
}

func (s *OpenAIGatewayService) handleFailoverSideEffects(ctx context.Context, resp *http.Response, account *Account, responseBody []byte, canonicalModel ...string) bool {
	if len(canonicalModel) > 0 {
		return s.handleOpenAIAccountUpstreamError(ctx, account, resp.StatusCode, resp.Header, responseBody, canonicalModel[0])
	}
	return s.handleOpenAIAccountUpstreamError(ctx, account, resp.StatusCode, resp.Header, responseBody)
}

func (s *OpenAIGatewayService) handleErrorResponse(
	ctx context.Context,
	resp *http.Response,
	c *gin.Context,
	account *Account,
	requestBody []byte,
	requestedModel ...string,
) (*OpenAIForwardResult, error) {
	body := s.readUpstreamErrorBody(resp)
	body = s.redactAgentIdentitySensitiveBody(ctx, account, body)
	markOpenAIExplicitRefusal(c, body, resp.StatusCode)

	// cyber_policy 硬阻断：透传上游原始错误体给客户端（不重包成通用 502），不冷却账号。
	// 当前请求恒透传（需求1）；标记供 handler 事后写风控/邮件。400 cyber 不可 failover
	// （shouldFailoverUpstreamError(400)=false），故走到此处即可安全早返回。
	if hit, code, cyberMsg := detectOpenAICyberPolicy(body); hit {
		s.maybeBlacklistCodexBiologicalRiskUser(ctx, c, account, cyberMsg, body)
		MarkOpsCyberPolicy(c, CyberPolicyMark{
			Code:           code,
			Message:        cyberMsg,
			Body:           truncateString(string(body), 4096),
			UpstreamStatus: resp.StatusCode,
		})
		setOpsUpstreamError(c, resp.StatusCode, cyberMsg, truncateString(string(body), 2048))
		writeOpenAIPassthroughResponseHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
		contentType := resp.Header.Get("Content-Type")
		if contentType == "" {
			contentType = "application/json"
		}
		c.Data(resp.StatusCode, contentType, body)
		if cyberMsg == "" {
			return nil, fmt.Errorf("openai cyber_policy: %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("openai cyber_policy: %s", cyberMsg)
	}
	// Grok 内容策略拒绝先于通用 refusal 透传：平台专用归一化（403 invalid_request_error）优先。
	if account != nil && account.Platform == PlatformGrok && isGrokContentPolicyRejection(resp.StatusCode, body) {
		clientMsg := grokContentPolicyClientMessage(body)
		setOpsUpstreamError(c, resp.StatusCode, clientMsg, truncateString(string(body), 2048))
		writeOpenAIPassthroughResponseHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
		MarkResponseCommitted(c)
		c.JSON(http.StatusForbidden, gin.H{
			"error": gin.H{
				"type":    "invalid_request_error",
				"message": clientMsg,
			},
		})
		return nil, fmt.Errorf("grok content policy rejection: %s", clientMsg)
	}
	if hit, _, refusalMsg := detectOpenAIExplicitRefusal(body); hit {
		// A structured content refusal is terminal for this request. Preserve
		// the upstream envelope and never enter account failover/health logic.
		if refusalMsg == "" {
			refusalMsg = "Request was refused by the upstream safety system"
		}
		writeOpenAIPassthroughResponseHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
		c.Data(resp.StatusCode, "application/json", body)
		return nil, fmt.Errorf("openai refusal: %s", refusalMsg)
	}

	upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(body))
	upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)
	s.maybeBlacklistCodexBiologicalRiskUser(ctx, c, account, upstreamMsg, body)
	upstreamDetail := ""
	if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
		if maxBytes <= 0 {
			maxBytes = 2048
		}
		upstreamDetail = truncateString(string(body), maxBytes)
	}
	setOpsUpstreamError(c, resp.StatusCode, upstreamMsg, upstreamDetail)
	logOpenAIInstructionsRequiredDebug(ctx, c, account, resp.StatusCode, upstreamMsg, requestBody, body)

	if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		logger.LegacyPrintf("service.openai_gateway",
			"OpenAI upstream error %d (account=%d platform=%s type=%s): %s",
			resp.StatusCode,
			account.ID,
			account.Platform,
			account.Type,
			truncateForLog(body, s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes),
		)
	}

	if isOpenAIRequestBodyTooLargeError(resp.StatusCode, upstreamMsg, body) {
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			ProxyID:            opsUpstreamProxyID(account),
			ProxyName:          opsUpstreamProxyName(account),
			Platform:           account.Platform,
			AccountID:          account.ID,
			AccountName:        account.Name,
			UpstreamStatusCode: resp.StatusCode,
			UpstreamRequestID:  resp.Header.Get("x-request-id"),
			Kind:               "failover",
			Message:            upstreamMsg,
			Detail:             upstreamDetail,
		})
		s.handleOpenAIAccountUpstreamError(ctx, account, resp.StatusCode, resp.Header, body, requestedModel...)
		return nil, newOpenAIUpstreamFailoverError(
			resp.StatusCode,
			resp.Header,
			body,
			upstreamMsg,
			false,
		)
	}

	if status, errType, errMsg, matched := applyErrorPassthroughRule(
		c,
		PlatformOpenAI,
		resp.StatusCode,
		body,
		http.StatusBadGateway,
		"upstream_error",
		"Upstream request failed",
	); matched {
		MarkResponseCommitted(c)
		c.JSON(status, gin.H{
			"error": gin.H{
				"type":    errType,
				"message": errMsg,
			},
		})
		if upstreamMsg == "" {
			upstreamMsg = errMsg
		}
		if upstreamMsg == "" {
			return nil, fmt.Errorf("upstream error: %d (passthrough rule matched)", resp.StatusCode)
		}
		return nil, fmt.Errorf("upstream error: %d (passthrough rule matched) message=%s", resp.StatusCode, upstreamMsg)
	}

	// Check custom error codes
	if !account.ShouldHandleErrorCode(resp.StatusCode) {
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			ProxyID:            opsUpstreamProxyID(account),
			ProxyName:          opsUpstreamProxyName(account),
			Platform:           account.Platform,
			AccountID:          account.ID,
			AccountName:        account.Name,
			UpstreamStatusCode: resp.StatusCode,
			UpstreamRequestID:  resp.Header.Get("x-request-id"),
			Kind:               "http_error",
			Message:            upstreamMsg,
			Detail:             upstreamDetail,
		})
		MarkResponseCommitted(c)
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": gin.H{
				"type":    "upstream_error",
				"message": "Upstream gateway error",
			},
		})
		if upstreamMsg == "" {
			return nil, fmt.Errorf("upstream error: %d (not in custom error codes)", resp.StatusCode)
		}
		return nil, fmt.Errorf("upstream error: %d (not in custom error codes) message=%s", resp.StatusCode, upstreamMsg)
	}

	// Handle upstream error (mark account status)
	var reqModel string
	if len(requestedModel) > 0 {
		reqModel = strings.TrimSpace(requestedModel[0])
	}
	if reqModel == "" {
		reqModel, _, _ = extractOpenAIRequestMetaFromBody(requestBody)
		reqModel = canonicalOpenAIAccountSchedulingModel(account, reqModel)
	}
	shouldDisable := s.handleOpenAIAccountUpstreamError(ctx, account, resp.StatusCode, resp.Header, body, reqModel)
	kind := "http_error"
	if shouldDisable {
		kind = "failover"
	}
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID:            opsUpstreamProxyID(account),
		ProxyName:          opsUpstreamProxyName(account),
		Platform:           account.Platform,
		AccountID:          account.ID,
		AccountName:        account.Name,
		UpstreamStatusCode: resp.StatusCode,
		UpstreamRequestID:  resp.Header.Get("x-request-id"),
		Kind:               kind,
		Message:            upstreamMsg,
		Detail:             upstreamDetail,
	})
	if shouldDisable {
		return nil, &UpstreamFailoverError{
			StatusCode:             resp.StatusCode,
			ResponseBody:           body,
			ResponseHeaders:        resp.Header.Clone(),
			RetryableOnSameAccount: false,
		}
	}

	MarkResponseCommitted(c)

	// 上游 400 是确定性的请求错误：同一份请求体换账号、重试多少次都会失败。归一成
	// 502 upstream_error 会让下游网关把它当成可重试的上游故障反复重放（#5479 实测
	// 30 个失败请求被放大成 60 次上游调用），同时抹掉客户端定位问题所需的 code/param。
	//
	// 走到这里说明 shouldFailoverOpenAIUpstreamResponse 已判定该 400 不可 failover，
	// 即 server_is_overloaded / at capacity 这类可重试的 400 不会到达此处。
	//
	// 兄弟路径早已这么做：handleCompatErrorResponse（ChatCompletions / Anthropic）
	// 回真实状态码 + invalid_request_error + 真实 message；/v1/images 还额外透传
	// code/param。原生 Responses 是唯一漏掉的一条。
	if isOpenAIDeterministicClientError(resp.StatusCode) {
		writeOpenAIUpstreamClientError(c, resp.StatusCode, body, upstreamMsg)
		if upstreamMsg == "" {
			return nil, fmt.Errorf("upstream error: %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("upstream error: %d message=%s", resp.StatusCode, upstreamMsg)
	}

	// Return appropriate error response
	var errType, errMsg string
	var statusCode int

	switch resp.StatusCode {
	case 401:
		statusCode = http.StatusBadGateway
		errType = "upstream_error"
		errMsg = "上游认证失败，请联系管理员"
	case 402:
		statusCode = http.StatusBadGateway
		errType = "upstream_error"
		errMsg = "上游计费失败：余额不足或存在计费问题"
	case 403:
		statusCode = http.StatusBadGateway
		errType = "upstream_error"
		errMsg = "上游访问被拒绝，请联系管理员"
	case 429:
		statusCode = http.StatusTooManyRequests
		errType = "rate_limit_error"
		errMsg = "上游限流，请稍后重试"
	default:
		statusCode = http.StatusBadGateway
		errType = "upstream_error"
		errMsg = "上游请求失败"
	}
	if overrideStatus, overrideType, overrideMsg, ok := openAIClientErrorForUpstream(c, resp.StatusCode, upstreamMsg, body); ok {
		statusCode = overrideStatus
		errType = overrideType
		errMsg = overrideMsg
	}
	if isOpenAIContextWindowError(upstreamMsg, body) && upstreamMsg != "" {
		errMsg = upstreamMsg
	}

	// Explicit upstream rate limits are the only status where the provider's
	// own cooldown hint is safe to forward (see UpstreamRateLimitRetryAfterSeconds).
	SetUpstreamRateLimitRetryAfter(c, resp.StatusCode, resp.Header, body, s.cfg)

	c.JSON(statusCode, gin.H{
		"error": gin.H{
			"type":    errType,
			"message": errMsg,
		},
	})

	if upstreamMsg == "" {
		return nil, fmt.Errorf("upstream error: %d", resp.StatusCode)
	}
	return nil, fmt.Errorf("upstream error: %d message=%s", resp.StatusCode, upstreamMsg)
}

// compatErrorWriter is the signature for format-specific error writers used by
// the compat paths (Chat Completions and Anthropic Messages).
type compatErrorWriter func(c *gin.Context, statusCode int, errType, message string)

// handleCompatErrorResponse is the shared non-failover error handler for the
// Chat Completions and Anthropic Messages compat paths. It mirrors the logic of
// handleErrorResponse (passthrough rules, ShouldHandleErrorCode, rate-limit
// tracking, secondary failover) but delegates the final error write to the
// format-specific writer function.
func (s *OpenAIGatewayService) handleCompatErrorResponse(
	resp *http.Response,
	c *gin.Context,
	account *Account,
	writeError compatErrorWriter,
	requestedModel ...string,
) (*OpenAIForwardResult, error) {
	body := s.readUpstreamErrorBody(resp)
	body = s.redactAgentIdentitySensitiveBody(context.Background(), account, body)
	markOpenAIExplicitRefusal(c, body, resp.StatusCode)

	// cyber_policy：兼容路径（Chat Completions / Anthropic）以各自格式回写错误，
	// 不原样透传 responses 格式的 cyber body（否则对下游格式不合法）。cyber 是上游网络
	// 安全策略拦截，不冷却账号，故标记后直接以兼容格式回写错误并返回，跳过下方
	// handleOpenAIAccountUpstreamError（避免自定义 temp-unschedulable 规则误冷却）。
	if hit, code, cyberMsg := detectOpenAICyberPolicy(body); hit {
		s.maybeBlacklistCodexBiologicalRiskUser(context.Background(), c, account, cyberMsg, body)
		MarkOpsCyberPolicy(c, CyberPolicyMark{
			Code:           code,
			Message:        cyberMsg,
			Body:           truncateString(string(body), 4096),
			UpstreamStatus: resp.StatusCode,
		})
		setOpsUpstreamError(c, resp.StatusCode, cyberMsg, truncateString(string(body), 2048))
		clientMsg := cyberMsg
		if clientMsg == "" {
			clientMsg = "Request blocked by upstream cyber-security policy"
		}
		writeError(c, resp.StatusCode, "invalid_request_error", clientMsg)
		if cyberMsg == "" {
			return nil, fmt.Errorf("openai cyber_policy: %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("openai cyber_policy: %s", cyberMsg)
	}
	if account != nil && account.Platform == PlatformGrok && isGrokContentPolicyRejection(resp.StatusCode, body) {
		clientMsg := grokContentPolicyClientMessage(body)
		setOpsUpstreamError(c, resp.StatusCode, clientMsg, truncateString(string(body), 2048))
		MarkResponseCommitted(c)
		writeError(c, http.StatusForbidden, "invalid_request_error", clientMsg)
		return nil, fmt.Errorf("grok content policy rejection: %s", clientMsg)
	}
	if hit, _, refusalMsg := detectOpenAIExplicitRefusal(body); hit {
		if refusalMsg == "" {
			refusalMsg = "Request was refused by the upstream safety system"
		}
		writeError(c, resp.StatusCode, "invalid_request_error", refusalMsg)
		return nil, fmt.Errorf("openai refusal: %s", refusalMsg)
	}

	upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(body))
	if upstreamMsg == "" {
		upstreamMsg = fmt.Sprintf("Upstream error: %d", resp.StatusCode)
	}
	upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)
	s.maybeBlacklistCodexBiologicalRiskUser(context.Background(), c, account, upstreamMsg, body)

	upstreamDetail := ""
	if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
		if maxBytes <= 0 {
			maxBytes = 2048
		}
		upstreamDetail = truncateString(string(body), maxBytes)
	}
	setOpsUpstreamError(c, resp.StatusCode, upstreamMsg, upstreamDetail)

	// Apply error passthrough rules
	if status, errType, errMsg, matched := applyErrorPassthroughRule(
		c, account.Platform, resp.StatusCode, body,
		http.StatusBadGateway, "api_error", "Upstream request failed",
	); matched {
		MarkResponseCommitted(c)
		writeError(c, status, errType, errMsg)
		if upstreamMsg == "" {
			upstreamMsg = errMsg
		}
		if upstreamMsg == "" {
			return nil, fmt.Errorf("upstream error: %d (passthrough rule matched)", resp.StatusCode)
		}
		return nil, fmt.Errorf("upstream error: %d (passthrough rule matched) message=%s", resp.StatusCode, upstreamMsg)
	}

	// Check custom error codes — if the account does not handle this status,
	// return a generic error without exposing upstream details.
	if !account.ShouldHandleErrorCode(resp.StatusCode) {
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			ProxyID:            opsUpstreamProxyID(account),
			ProxyName:          opsUpstreamProxyName(account),
			Platform:           account.Platform,
			AccountID:          account.ID,
			AccountName:        account.Name,
			UpstreamStatusCode: resp.StatusCode,
			UpstreamRequestID:  resp.Header.Get("x-request-id"),
			Kind:               "http_error",
			Message:            upstreamMsg,
			Detail:             upstreamDetail,
		})
		MarkResponseCommitted(c)
		writeError(c, http.StatusInternalServerError, "api_error", "Upstream gateway error")
		if upstreamMsg == "" {
			return nil, fmt.Errorf("upstream error: %d (not in custom error codes)", resp.StatusCode)
		}
		return nil, fmt.Errorf("upstream error: %d (not in custom error codes) message=%s", resp.StatusCode, upstreamMsg)
	}

	// Track rate limits and decide whether to trigger secondary failover.
	var modelForCooldown string
	if len(requestedModel) > 0 {
		modelForCooldown = requestedModel[0]
	}
	shouldDisable := s.handleOpenAIAccountUpstreamError(
		c.Request.Context(), account, resp.StatusCode, resp.Header, body, modelForCooldown,
	)
	kind := "http_error"
	if shouldDisable {
		kind = "failover"
	}
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID:            opsUpstreamProxyID(account),
		ProxyName:          opsUpstreamProxyName(account),
		Platform:           account.Platform,
		AccountID:          account.ID,
		AccountName:        account.Name,
		UpstreamStatusCode: resp.StatusCode,
		UpstreamRequestID:  resp.Header.Get("x-request-id"),
		Kind:               kind,
		Message:            upstreamMsg,
		Detail:             upstreamDetail,
	})
	if shouldDisable {
		return nil, &UpstreamFailoverError{
			StatusCode:             resp.StatusCode,
			ResponseBody:           body,
			ResponseHeaders:        resp.Header.Clone(),
			RetryableOnSameAccount: false,
		}
	}

	MarkResponseCommitted(c)

	// Map status code to error type and write response
	errType := "api_error"
	switch {
	case resp.StatusCode == 400:
		errType = "invalid_request_error"
	case resp.StatusCode == 404:
		errType = "not_found_error"
	case resp.StatusCode == 429:
		errType = "rate_limit_error"
	case resp.StatusCode >= 500:
		errType = "api_error"
	}

	SetUpstreamRateLimitRetryAfter(c, resp.StatusCode, resp.Header, body, s.cfg)
	writeError(c, resp.StatusCode, errType, upstreamMsg)
	return nil, fmt.Errorf("upstream error: %d %s", resp.StatusCode, upstreamMsg)
}
