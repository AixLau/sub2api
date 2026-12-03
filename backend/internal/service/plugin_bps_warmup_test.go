package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	pluginv1 "github.com/Wei-Shaw/sub2api/pkg/pluginapi/v1"
	"github.com/stretchr/testify/require"
)

type warmupProbe struct {
	pluginv1.UnimplementedTransportPluginServer
	seen chan *pluginv1.ForwardRequestStart
	body chan []byte
}

func (p *warmupProbe) Forward(s pluginv1.TransportPlugin_ForwardServer) error {
	first, e := s.Recv()
	if e != nil {
		return e
	}
	p.seen <- first.GetStart()
	var raw []byte
	for {
		f, e := s.Recv()
		if e != nil {
			return e
		}
		if f.GetBodyEnd() {
			break
		}
		raw = append(raw, f.GetBodyChunk()...)
	}
	p.body <- raw
	if e = s.Send(&pluginv1.ForwardResponse{Frame: &pluginv1.ForwardResponse_Start{Start: &pluginv1.ForwardResponseStart{StatusCode: 200, ContentLength: -1}}}); e != nil {
		return e
	}
	if e = s.Send(&pluginv1.ForwardResponse{Frame: &pluginv1.ForwardResponse_BodyChunk{BodyChunk: []byte(`{"status":"completed"}`)}}); e != nil {
		return e
	}
	return s.Send(&pluginv1.ForwardResponse{Frame: &pluginv1.ForwardResponse_End{End: &pluginv1.ForwardResponseEnd{}}})
}

func TestBPSWarmupSelectedAccount(t *testing.T) {
	m, repo, rt := newAccountBindingsManager()
	repo.installation.PluginKey = bpsLocalPluginKey
	rt.installation.PluginKey = bpsLocalPluginKey
	m.cfg = testPluginConfig(t.TempDir(), false)
	m.cfg.Gateway.MaxBodySize = 1 << 20
	probe := &warmupProbe{seen: make(chan *pluginv1.ForwardRequestStart, 1), body: make(chan []byte, 1)}
	rt.api = dispenseTransportClient(t, probe).TransportPluginClient
	dir := &fakeAccountDirectory{infos: []PluginAccountInfo{{ID: 10, Platform: PlatformOpenAI, AccountType: AccountTypeOAuth, Name: "bound", Schedulable: true}}, identity: &PluginOutboundIdentity{AccountID: 10, Platform: PlatformOpenAI, AccountType: AccountTypeOAuth, Token: "warmup-fixture", ProxyURL: "http://proxy.invalid", Headers: http.Header{"Chatgpt-Account-Id": {"account-a"}}}}
	m.SetAccountDirectory(dir)
	ctx := context.Background()
	accounts, err := m.BPSWarmupAccounts(ctx, 7)
	require.NoError(t, err)
	require.Equal(t, []BPSWarmupAccount{{10, "bound", true}}, accounts)
	require.Error(t, m.BPSWarmup(ctx, 7, 99, "gpt-6.2-sol"))
	dir.infos[0].Schedulable = false
	require.Error(t, m.BPSWarmup(ctx, 7, 10, "gpt-6.2-sol"))
	require.Zero(t, dir.lastReq)
	dir.infos[0].Schedulable = true
	require.NoError(t, m.BPSWarmup(ctx, 7, 10, "gpt-6.2-sol"))
	start := <-probe.seen
	require.EqualValues(t, 10, start.AccountId)
	require.Equal(t, "http://proxy.invalid", start.ProxyUrl)
	require.Equal(t, []string{"Bearer warmup-fixture"}, start.Headers["Authorization"].Values)
	require.JSONEq(t, `{"model":"gpt-6.2-sol","input":"hi","stream":false,"reasoning":{"effort":"low"}}`, string(<-probe.body))
	require.Zero(t, rt.inFlight.Load())
	require.False(t, dir.lastScope.AllowsAccountID(12))
	repo.installation.State = PluginStateDisabled
	require.Error(t, m.BPSWarmup(ctx, 7, 10, "gpt-6.2-sol"))
}
func TestBPSWarmupOnlyCountsCompleted(t *testing.T) {
	for _, s := range []string{"failed", "incomplete", "in_progress", ""} {
		data, _ := json.Marshal(map[string]string{"status": s})
		require.Error(t, checkBPSWarmupResponse(&http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(data)))}))
	}
	require.ErrorContains(t, checkBPSWarmupResponse(&http.Response{StatusCode: 429}), "429")
}

func TestBPSWarmupSafeErrorDetails(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		body, want string
	}{
		{"handshake", 502, `{"error":{"code":"basispoints_transport_error","message":"WebSocket handshake failed; check proxy, credentials and upstream WebSocket support"}}`, "WebSocket 握手未完成"},
		{"upstream_http", 502, `{"error":{"code":"basispoints_upstream_error","message":"upstream returned HTTP 302"}}`, "实际返回 HTTP 302"},
		{"unrecognized_initial", 502, `{"error":{"code":"secret-value","message":"BPS generation failed before the first output"}}`, "首次输出前"},
		{"disconnect", 502, `{"error":{"code":"basispoints_ws_disconnected","message":"secret-value"}}`, "basispoints_ws_disconnected"},
		{"first_failure", 502, `{"error":{"code":"model_unavailable"}}`, "所选模型不可用"},
		{"late_failure", 200, `{"status":"failed","error":{"code":"rate_limit_exceeded","message":"secret-value"}}`, "账号限流"},
		{"unknown", 502, `{"error":{"code":"secret-value","message":"secret-value"}}`, "HTTP 502"},
		{"html", 503, `<html>secret-value</html>`, "HTTP 503"},
		{"oversize", 502, strings.Repeat(" ", 16<<10) + `{"error":{"code":"model_unavailable"}}`, "HTTP 502"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkBPSWarmupResponse(&http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))})
			require.ErrorContains(t, err, tc.want)
			require.NotContains(t, err.Error(), "secret-value")
			if tc.name == "oversize" {
				require.NotContains(t, err.Error(), "model_unavailable")
			}
		})
	}
}
