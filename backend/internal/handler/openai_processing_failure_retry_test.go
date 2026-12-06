//go:build unit

package handler

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/moderationcoverage"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

const processingFailureEvent = "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_failed\",\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"An error occurred while processing your request. You can retry your request, or contact us through our help center at help.openai.com if the error persists. Please include the request ID rid-processing in your message.\"}}}\n\n"

const streamReadFailureEvent = "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_read_error\",\"model\":\"gpt-6.1-sol\",\"status\":\"failed\",\"output\":[],\"error\":{\"code\":\"stream_read_error\",\"message\":\"stream_read_error\",\"type\":\"upstream_error\"}}}\n\n"

func processingRetrySSE(events string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "X-Request-Id": []string{"rid-processing"}},
		Body:       io.NopCloser(strings.NewReader(events)),
	}
}

func processingRetrySuccess() *http.Response {
	return processingRetrySSE("event: response.completed\ndata: " + `{"type":"response.completed","response":{"id":"resp_success","model":"gpt-6-astra","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"recovered"}]}],"usage":{"input_tokens":1,"output_tokens":1}}}` + "\n\n")
}

const overloadFailureEvent = "event: response.failed\ndata: " + `{"type":"response.failed","response":{"id":"resp_overloaded","status":"failed","output":[],"error":{"code":"server_is_overloaded","message":"Our servers are currently overloaded. Please try again later."}}}` + "\n\n"

func TestOpenAIWrappedConcurrencyOverloadRetriesSameAccountAfterFiveSeconds(t *testing.T) {
	overloadResponse := func() *http.Response {
		return &http.Response{
			StatusCode: http.StatusUnauthorized,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":{"type":"authentication_error","message":"authentication failed (status=503): {\"error\":\"Too many concurrent requests\"}"}}`)),
		}
	}
	for _, tt := range []struct {
		name        string
		maxSwitches int
		retryFails  bool
		chat        bool
		accounts    []int64
		status      int
		message     string
	}{
		{"chat completions recovers on same account", 0, false, true, []int64{1, 1}, http.StatusOK, "recovered"},
		{"responses switches after retry", 1, true, false, []int64{1, 1, 2}, http.StatusOK, "recovered"},
		{"responses has no switches left", 0, true, false, []int64{1, 1}, http.StatusServiceUnavailable, "Too many concurrent requests"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			responses := []*http.Response{overloadResponse()}
			if tt.retryFails {
				responses = append(responses, overloadResponse())
			}
			upstream := newAstraProCapturedUpstream(append(responses, processingRetrySuccess())...)
			h := newOpenAIResponsesFailoverTestHandler(t, upstream)
			h.maxAccountSwitches = tt.maxSwitches
			body := `{"model":"gpt-6-astra","stream":false,"input":"hello"}`
			if tt.chat {
				body = `{"model":"gpt-6-astra","stream":false,"messages":[{"role":"user","content":"hello"}]}`
			}
			c, rec := newAstraProFailoverContext(t, body)
			handle := h.Responses
			if tt.chat {
				c.Request.URL.Path = "/v1/chat/completions"
				moderationcoverage.SetRouteMeta(c, moderationcoverage.AnnotatePipelineCoverage(moderationcoverage.Entry{
					Method: http.MethodPost, Path: c.Request.URL.Path, Handler: "OpenAIGatewayHandler.ChatCompletions",
					Protocol: service.ContentModerationProtocolOpenAIChat, Upstream: true,
					ModerationRequired: true, Status: moderationcoverage.StatusCovered,
				}))
				markForwardableModerationReceipt(c, service.ContentModerationProtocolOpenAIChat)
				handle = h.ChatCompletions
			}

			startedAt := time.Now()
			handle(c)

			_, accounts, bodies := upstream.snapshot()
			require.Equal(t, tt.accounts, accounts)
			require.Equal(t, bodies[0], bodies[1])
			require.GreaterOrEqual(t, time.Since(startedAt), 5*time.Second)
			require.Equal(t, tt.status, rec.Code)
			require.Contains(t, rec.Body.String(), tt.message)
			require.NotContains(t, rec.Body.String(), "authentication failed")
		})
	}
}

func TestOpenAIOverloadAfterEmptyEventsRetriesSameOAuthAccount(t *testing.T) {
	stream := "data: " + `{"type":"response.created","response":{"id":"resp_overloaded"}}` + "\n\n" +
		"data: " + `{"type":"response.output_item.done","item":{"type":"reasoning","summary":[]}}` + "\n\n" +
		"data: " + `{"type":"response.output_text.delta","delta":""}` + "\n\n" + overloadFailureEvent
	upstream := newAstraProCapturedUpstream(processingRetrySSE(stream), processingRetrySuccess())
	h := newOpenAIResponsesFailoverTestHandler(t, upstream)
	h.maxAccountSwitches = 0
	c, rec := newAstraProFailoverContext(t, `{"model":"gpt-6-astra","stream":true,"input":"hello"}`)
	markForwardableModerationReceipt(c, "openai_responses")
	h.Responses(c)
	_, accounts, bodies := upstream.snapshot()
	require.Equal(t, []int64{1, 1}, accounts)
	require.Equal(t, bodies[0], bodies[1])
	require.Contains(t, rec.Body.String(), "recovered")
	require.NotContains(t, rec.Body.String(), "resp_overloaded")
	require.NotContains(t, rec.Body.String(), "Our servers are currently overloaded")
}

func TestOpenAIOverloadAfterOutputDoesNotReplayOrLeak(t *testing.T) {
	for name, output := range map[string]string{
		"text": `{"type":"response.output_text.delta","delta":"partial"}`,
		"tool": `{"type":"response.output_item.done","item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"write_file","arguments":""}}`,
	} {
		t.Run(name, func(t *testing.T) {
			upstream := newAstraProCapturedUpstream(processingRetrySSE("data: "+output+"\n\n"+overloadFailureEvent), processingRetrySuccess())
			h := newOpenAIResponsesFailoverTestHandler(t, upstream)
			c, rec := newAstraProFailoverContext(t, `{"model":"gpt-6-astra","stream":true,"input":"hello"}`)
			markForwardableModerationReceipt(c, "openai_responses")
			h.Responses(c)
			_, accounts, _ := upstream.snapshot()
			require.Equal(t, []int64{1}, accounts)
			require.Contains(t, rec.Body.String(), "response.failed")
			// 已有语义输出后不再 failover：只把降载码改写成客户端可重试的 server_error，
			// 文案保留上游原文（客户端据此退避重试而不是终止会话）。
			require.Contains(t, rec.Body.String(), `"code":"server_error"`)
			require.Contains(t, rec.Body.String(), "Our servers are currently overloaded")
			require.NotContains(t, rec.Body.String(), `"code":"server_is_overloaded"`)
			require.NotContains(t, rec.Body.String(), "recovered")
		})
	}
}

func TestOpenAIProcessingFailureRetryRecoversOnSameOAuthAccount(t *testing.T) {
	for _, stream := range []bool{true, false} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			upstream := newAstraProCapturedUpstream(processingRetrySSE(processingFailureEvent), processingRetrySuccess())
			h := newOpenAIResponsesFailoverTestHandler(t, upstream)
			// Recovery must reuse the first OAuth account, without switching accounts.
			h.maxAccountSwitches = 0
			c, rec := newAstraProFailoverContext(t, fmt.Sprintf(`{"model":"gpt-6-astra","stream":%t,"input":"hello"}`, stream))
			markForwardableModerationReceipt(c, "openai_responses")
			h.Responses(c)
			_, accounts, bodies := upstream.snapshot()
			require.Equal(t, []int64{1, 1}, accounts)
			require.Equal(t, bodies[0], bodies[1], "retry must preserve the request body")
			require.Equal(t, http.StatusOK, rec.Code)
			require.Contains(t, rec.Body.String(), "recovered")
			require.NotContains(t, rec.Body.String(), "resp_failed")
		})
	}
}

func TestOpenAIStreamReadErrorRetryRecoversOnSameOAuthAccount(t *testing.T) {
	upstream := newAstraProCapturedUpstream(processingRetrySSE(streamReadFailureEvent), processingRetrySuccess())
	h := newOpenAIResponsesFailoverTestHandler(t, upstream)
	h.maxAccountSwitches = 0
	c, rec := newAstraProFailoverContext(t, `{"model":"gpt-6-astra","stream":true,"input":"hello"}`)
	markForwardableModerationReceipt(c, "openai_responses")

	h.Responses(c)
	_, accounts, _ := upstream.snapshot()
	require.Equal(t, []int64{1, 1}, accounts)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "recovered")
	require.NotContains(t, rec.Body.String(), "stream_read_error")
}

// 处理失败与容量降载同属请求级瞬时故障：重试预算由共享的 2 分钟请求级窗口决定，
// 不再受错误级 5 次上限约束，窗口内始终复用同一账号、不切号、不封号。
func TestOpenAIProcessingFailureRetryUsesRequestScopedWindow(t *testing.T) {
	for _, allowSwitch := range []bool{false, true} {
		t.Run(fmt.Sprintf("allowSwitch=%t", allowSwitch), func(t *testing.T) {
			var responses []*http.Response
			for i := 0; i < 6; i++ {
				responses = append(responses, processingRetrySSE(processingFailureEvent))
			}
			responses = append(responses, processingRetrySuccess())
			upstream := newAstraProCapturedUpstream(responses...)
			h := newOpenAIResponsesFailoverTestHandler(t, upstream)
			h.maxAccountSwitches = 0
			if allowSwitch {
				h.maxAccountSwitches = 1
			}
			c, rec := newAstraProFailoverContext(t, `{"model":"gpt-6-astra","stream":true,"input":"hello"}`)
			markForwardableModerationReceipt(c, "openai_responses")
			h.Responses(c)
			_, accounts, _ := upstream.snapshot()
			require.Equal(t, []int64{1, 1, 1, 1, 1, 1, 1}, accounts,
				"the request-scoped window keeps retrying the same account past the five-attempt cap")
			require.Equal(t, http.StatusOK, rec.Code)
			require.Contains(t, rec.Body.String(), "recovered")
		})
	}
}

func TestOpenAIProcessingFailureRetryDoesNotReplayDeliveredOutput(t *testing.T) {
	for name, output := range map[string]string{
		"text": `{"type":"response.output_text.delta","delta":"partial"}`,
		"tool": `{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"write_file","arguments":"{}"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			upstream := newAstraProCapturedUpstream(processingRetrySSE("data: "+output+"\n\n"+processingFailureEvent), processingRetrySuccess())
			h := newOpenAIResponsesFailoverTestHandler(t, upstream)
			c, rec := newAstraProFailoverContext(t, `{"model":"gpt-6-astra","stream":true,"input":"hello"}`)
			markForwardableModerationReceipt(c, "openai_responses")
			h.Responses(c)
			_, accounts, _ := upstream.snapshot()
			require.Equal(t, []int64{1}, accounts)
			require.Contains(t, rec.Body.String(), "response.failed")
			require.NotContains(t, rec.Body.String(), "recovered")
		})
	}
}

type canceledProcessingUpstream struct {
	*astraProCapturedUpstream
	cancel context.CancelFunc
}

func (u *canceledProcessingUpstream) Do(req *http.Request, proxy string, accountID int64, concurrency int) (*http.Response, error) {
	resp, err := u.astraProCapturedUpstream.Do(req, proxy, accountID, concurrency)
	u.cancel()
	return resp, err
}

func TestOpenAIProcessingFailureRetryStopsWhenClientCancels(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	u := &canceledProcessingUpstream{newAstraProCapturedUpstream(processingRetrySSE(processingFailureEvent), processingRetrySuccess()), cancel}
	h := newOpenAIResponsesFailoverTestHandler(t, u)
	c, rec := newAstraProFailoverContext(t, `{"model":"gpt-6-astra","stream":true,"input":"hello"}`)
	c.Request = c.Request.WithContext(ctx)
	markForwardableModerationReceipt(c, "openai_responses")
	h.Responses(c)
	_, accounts, _ := u.snapshot()
	require.Equal(t, []int64{1}, accounts)
	require.NotContains(t, rec.Body.String(), "recovered")
}
