package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func subscriptionTestAccount() *Account {
	return &Account{ID: 41, Name: "subscription", Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Concurrency: 1, Status: StatusActive, Schedulable: true, Credentials: map[string]any{
			openAIAuthModeCredentialKey:   OpenAIAuthModeChatGPTSubscription,
			chatGPTSubscriptionSubjectKey: "test-subject", "client_id": "oaiapp_test", "scope": openai.ChatGPTSubscriptionScope,
			"access_token": "subscription-access", "refresh_token": "subscription-refresh", "expires_at": time.Now().Add(time.Hour).Format(time.RFC3339),
		}}
}

func TestChatGPTSubscriptionRequestIsolation(t *testing.T) {
	svc := &OpenAIGatewayService{cfg: &config.Config{}}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request.Header.Set("User-Agent", "pi/1.5.2")
	c.Request.Header.Set("originator", "codex_cli_rs")
	c.Request.Header.Set("chatgpt-account-id", "foreign-workspace")
	account := subscriptionTestAccount()
	account.Credentials["base_url"] = "https://example.invalid"
	account.Extra = map[string]any{"openai_passthrough": true, "openai_oauth_responses_websockets_v2_enabled": true}
	request, err := svc.buildUpstreamRequest(context.Background(), c, account, []byte(`{
		"model":"gpt-5.5","instructions":"Keep my prompt","input":[{"role":"system","content":"system prompt"},{"role":"user","content":"hello"}],
		"tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}}],"stream":false,"store":true,
		"max_output_tokens":512,"temperature":0.6,"metadata":{"note":"not forwarded"}
	}`), "subscription-access", false, "", true)
	require.NoError(t, err)
	require.Equal(t, "https://api.openai.com/v1/responses", request.URL.String())
	require.Equal(t, "sub2api/dev", request.UserAgent())
	require.Equal(t, "Bearer subscription-access", request.Header.Get("Authorization"))
	require.Empty(t, request.Header.Get("originator"))
	require.Empty(t, request.Header.Get("chatgpt-account-id"))
	require.True(t, HTTPUpstreamRedirectsDisabled(request.Context()))
	body, err := io.ReadAll(request.Body)
	require.NoError(t, err)
	require.True(t, gjson.GetBytes(body, "stream").Bool())
	require.False(t, gjson.GetBytes(body, "store").Bool())
	require.Equal(t, "Keep my prompt", gjson.GetBytes(body, "instructions").String())
	require.Equal(t, "developer", gjson.GetBytes(body, "input.0.role").String())
	require.Equal(t, "lookup", gjson.GetBytes(body, "tools.0.name").String())
	for _, field := range []string{"max_output_tokens", "temperature", "metadata"} {
		require.False(t, gjson.GetBytes(body, field).Exists())
	}
	require.False(t, account.UsesOpenAICodexProtocol())
	require.False(t, account.IsOpenAIPassthroughEnabled())
	require.Equal(t, OpenAIUpstreamTransportHTTPSSE, NewOpenAIWSProtocolResolver(svc.cfg).Resolve(account).Transport)
	require.False(t, account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityEmbeddings))
	require.False(t, account.SupportsOpenAIImageCapability(OpenAIImagesCapabilityNative))
	require.False(t, supportsOpenAIRequestModel(account, "gpt-5.5", true))
	wrong, err := http.NewRequest(http.MethodPost, chatgptCodexURL, nil)
	require.NoError(t, err)
	_, err = svc.doOpenAIUpstream(wrong, "", account)
	require.ErrorContains(t, err, "official Responses endpoint")

	codex := &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"chatgpt_account_id": "codex-workspace"}}
	req, err := svc.buildUpstreamRequest(context.Background(), c, codex, []byte(`{"model":"gpt-5.5","input":"hello"}`), "codex-access", true, "", false)
	require.NoError(t, err)
	require.Equal(t, chatgptCodexURL, req.URL.String())
	require.NotEqual(t, request.UserAgent(), req.UserAgent())
	require.Equal(t, "codex-workspace", req.Header.Get("chatgpt-account-id"))
}

func TestChatGPTSubscriptionRejectsUnsupportedFeatures(t *testing.T) {
	for _, body := range []string{
		`{"model":"gpt-5.5","previous_response_id":"resp_other","input":"hello"}`,
		`{"model":"gpt-5.5","tools":[{"type":"image_generation"}]}`,
		`{"model":"gpt-5.5","input":[{"type":"additional_tools","tools":[{"type":"file_search"}]}]}`,
		`{"model":"gpt-5.5","tools":[{"type":"function","name":"f","allowed_callers":["code_interpreter"]}]}`,
	} {
		_, err := normalizeChatGPTSubscriptionBody([]byte(body))
		require.Error(t, err, body)
	}
	converted, err := normalizeChatGPTSubscriptionBody([]byte(`{"model":"gpt-5.5","input":"hello"}`))
	require.NoError(t, err)
	require.Equal(t, "hello", gjson.GetBytes(converted, "input.0.content").String())
	limit := []byte(`{"type":"response.failed","response":{"error":{"code":"subscription_sharing_usage_limit_exceeded"}}}`)
	require.Equal(t, http.StatusTooManyRequests, openAIStreamFailureStatus(limit, ""))
	unsupported := []byte(`{"type":"response.failed","response":{"error":{"code":"subscription_sharing_unsupported_capability"}}}`)
	require.False(t, openAIStreamFailedEventShouldFailover(unsupported, ""))
}

func TestChatGPTSubscriptionRefreshRespectsNotBefore(t *testing.T) {
	account := subscriptionTestAccount()
	account.Credentials["expires_at"] = time.Now().Add(time.Minute).Format(time.RFC3339)
	account.Credentials[chatGPTSubscriptionRefreshAtKey] = time.Now().Add(time.Minute).Format(time.RFC3339)
	refresher := &OpenAITokenRefresher{}
	manual := forceChatGPTSubscriptionRefresh{refresher, account.GetOpenAIRefreshToken()}
	require.False(t, refresher.NeedsRefresh(account, 3*time.Minute))
	require.False(t, manual.NeedsRefresh(account, 0))
	account.Credentials[chatGPTSubscriptionRefreshAtKey] = time.Now().Add(-time.Minute).Format(time.RFC3339)
	require.True(t, refresher.NeedsRefresh(account, 3*time.Minute))
	require.True(t, manual.NeedsRefresh(account, 0))
}

type subscriptionReadRepo struct {
	AccountRepository
	account *Account
}

func (r *subscriptionReadRepo) GetByID(context.Context, int64) (*Account, error) {
	return r.account, nil
}

func TestChatGPTSubscriptionResponsesForwardAndUsage(t *testing.T) {
	account := subscriptionTestAccount()
	repo := &subscriptionReadRepo{account: account}
	oauth := &OpenAIOAuthService{subscription: &chatGPTSubscriptionOAuth{client: openai.NewChatGPTSubscriptionClient("test")}}
	api := NewOAuthRefreshAPI(repo, nil)
	tokens := NewOpenAITokenProvider(repo, nil, oauth)
	tokens.SetRefreshAPI(api, NewOpenAITokenRefresher(oauth, repo))
	response := `{"type":"response.completed","response":{"id":"resp_test","object":"response","status":"completed","model":"gpt-5.5","output":[{"id":"msg1","type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}],"usage":{"input_tokens":8,"output_tokens":3,"total_tokens":11}}}`
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}},
		Body: io.NopCloser(strings.NewReader("event: response.completed\ndata: " + response + "\n\n")),
	}}
	cfg := &config.Config{ChatGPTSubscription: config.ChatGPTSubscriptionConfig{Enabled: true}}
	svc := &OpenAIGatewayService{cfg: cfg, httpUpstream: upstream, openAITokenProvider: tokens, accountRepo: repo}
	request := []byte(`{"model":"gpt-5.5","input":"hello","stream":false}`)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(request))
	result, err := svc.Forward(context.Background(), c, account, request)
	require.NoError(t, err)
	require.Equal(t, "https://api.openai.com/v1/responses", upstream.lastReq.URL.String())
	require.Equal(t, "sub2api/test", upstream.lastReq.UserAgent())
	require.True(t, gjson.GetBytes(upstream.lastBody, "stream").Bool())
	require.False(t, result.Stream)
	require.EqualValues(t, 8, result.Usage.InputTokens)
	require.EqualValues(t, 3, result.Usage.OutputTokens)
	require.Equal(t, "resp_test", gjson.GetBytes(recorder.Body.Bytes(), "id").String())
	// A stale scheduling snapshot must not allow a locally disconnected grant.
	disconnected := *account
	disconnected.Credentials = map[string]any{openAIAuthModeCredentialKey: OpenAIAuthModeChatGPTSubscription}
	repo.account = &disconnected
	_, _, err = svc.GetAccessToken(context.Background(), account)
	require.Error(t, err)
	require.False(t, disconnected.IsSchedulable())
}

func TestChatGPTSubscriptionCompatibilityEndpoints(t *testing.T) {
	for _, tc := range []struct {
		name, path, body string
		forward          func(*OpenAIGatewayService, context.Context, *gin.Context, *Account, []byte) (*OpenAIForwardResult, error)
	}{
		{"Chat Completions", "/v1/chat/completions", `{"model":"gpt-5.5","messages":[{"role":"user","content":"hello"}],"stream":false}`,
			func(s *OpenAIGatewayService, ctx context.Context, c *gin.Context, a *Account, b []byte) (*OpenAIForwardResult, error) {
				return s.ForwardAsChatCompletions(ctx, c, a, b, "", "")
			}},
		{"Messages", "/v1/messages", `{"model":"gpt-5.5","messages":[{"role":"user","content":"hello"}],"max_tokens":1024}`,
			func(s *OpenAIGatewayService, ctx context.Context, c *gin.Context, a *Account, b []byte) (*OpenAIForwardResult, error) {
				return s.ForwardAsAnthropic(ctx, c, a, b, "", "")
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := subscriptionTestAccount()
			repo := &subscriptionReadRepo{account: account}
			oauth := &OpenAIOAuthService{subscription: &chatGPTSubscriptionOAuth{client: openai.NewChatGPTSubscriptionClient("test")}}
			tokens := NewOpenAITokenProvider(repo, nil, oauth)
			tokens.SetRefreshAPI(NewOAuthRefreshAPI(repo, nil), NewOpenAITokenRefresher(oauth, repo))
			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusBadRequest, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{"error":{"type":"invalid_request_error","message":"test upstream"}}`)),
			}}
			svc := &OpenAIGatewayService{cfg: &config.Config{ChatGPTSubscription: config.ChatGPTSubscriptionConfig{Enabled: true}}, httpUpstream: upstream, openAITokenProvider: tokens, accountRepo: repo}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			body := []byte(tc.body)
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader(body))
			_, err := tc.forward(svc, context.Background(), c, account, body)
			require.Error(t, err)
			require.NotNil(t, upstream.lastReq)
			require.Equal(t, "https://api.openai.com/v1/responses", upstream.lastReq.URL.String())
			require.Equal(t, "sub2api/test", upstream.lastReq.UserAgent())
			require.Empty(t, upstream.lastReq.Header.Get("originator"))
			require.True(t, gjson.GetBytes(upstream.lastBody, "stream").Bool())
			require.False(t, gjson.GetBytes(upstream.lastBody, "max_output_tokens").Exists())
		})
	}
}
