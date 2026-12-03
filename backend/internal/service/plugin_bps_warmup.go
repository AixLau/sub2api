package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	pluginv1 "github.com/Wei-Shaw/sub2api/pkg/pluginapi/v1"
)

const bpsLocalPluginKey = "local.sub2api.openai-bps-local"

var bpsWarmupModel = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

type BPSWarmupAccount struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Schedulable bool   `json:"schedulable"`
}

func (m *PluginManager) bpsWarmupScope(ctx context.Context, id int64) (PluginAccountScope, PluginAccountDirectory, *pluginRoute, error) {
	installation, err := m.repo.GetByID(ctx, id)
	if err != nil {
		return PluginAccountScope{}, nil, nil, err
	}
	route := m.route.Load()
	if installation.PluginKey != bpsLocalPluginKey || installation.State != PluginStateEnabled || route == nil || route.pluginID != id || route.runtime == nil || route.runtime.installation.PluginKey != bpsLocalPluginKey {
		return PluginAccountScope{}, nil, nil, errors.New("请先启用 BPS 传输插件并绑定账号")
	}
	scope := newPluginAccountScope(pluginAccountScopeEntry{Platform: PlatformOpenAI, AccountType: AccountTypeOAuth}).WithAccountIDs(enabledPluginBindingAccountIDs(installation.Bindings))
	m.mu.Lock()
	directory := m.accountDirectory
	m.mu.Unlock()
	if directory == nil {
		return PluginAccountScope{}, nil, nil, errors.New("宿主账号目录不可用")
	}
	return scope, directory, route, nil
}

func (m *PluginManager) BPSWarmupAccounts(ctx context.Context, id int64) ([]BPSWarmupAccount, error) {
	scope, directory, route, err := m.bpsWarmupScope(ctx, id)
	if err != nil {
		return nil, err
	}
	infos, err := directory.ListPluginAccounts(ctx, scope, PlatformOpenAI, AccountTypeOAuth)
	if err != nil {
		return nil, err
	}
	accounts := make([]BPSWarmupAccount, 0, len(infos))
	for _, info := range infos {
		if scope.AllowsAccountID(info.ID) && route.matchesAccount(&Account{ID: info.ID, Platform: info.Platform, Type: info.AccountType}) && !info.IsShadow {
			accounts = append(accounts, BPSWarmupAccount{info.ID, info.Name, info.Schedulable})
		}
	}
	return accounts, nil
}

// Run one explicitly selected generation on the bound runtime. Never dispatch
// through the generic router: a binding change must not select another plugin.
func (m *PluginManager) BPSWarmup(ctx context.Context, id, accountID int64, model string) error {
	if accountID <= 0 || !bpsWarmupModel.MatchString(model) {
		return errors.New("请选择账号并填写有效的模型 ID")
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if _, busy := m.bpsWarmups.LoadOrStore(accountID, struct{}{}); busy {
		return errors.New("该账号已有预热请求进行中")
	}
	defer m.bpsWarmups.Delete(accountID)
	scope, directory, route, err := m.bpsWarmupScope(ctx, id)
	if err != nil {
		return err
	}
	account := &Account{ID: accountID, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	if !scope.AllowsAccountID(accountID) || !route.matchesAccount(account) {
		return errors.New("账号未绑定到该插件")
	}
	scope = scope.WithAccountIDs([]int64{accountID})
	infos, err := directory.ListPluginAccounts(ctx, scope, PlatformOpenAI, AccountTypeOAuth)
	if err != nil {
		return err
	}
	if len(infos) != 1 || infos[0].ID != accountID || !infos[0].Schedulable || infos[0].IsShadow {
		return errors.New("账号当前不可调度")
	}
	identity, err := directory.ResolvePluginOutboundIdentity(ctx, scope, accountID)
	if err != nil || identity == nil || identity.AccountID != accountID || identity.Token == "" || identity.Platform != PlatformOpenAI || identity.AccountType != AccountTypeOAuth {
		return errors.New("无法取得所选账号的 OAuth 凭据")
	}
	body, _ := json.Marshal(map[string]any{"model": model, "reasoning": map[string]string{"effort": "low"}, "input": "hi", "stream": false})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, chatgptCodexURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	for _, key := range []string{"Chatgpt-Account-Id", "X-Openai-Account-Id"} {
		if v := identity.Headers.Get(key); v != "" {
			req.Header.Set(key, v)
		}
	}
	req.Header.Set("Authorization", "Bearer "+identity.Token)
	req.Header.Set("Content-Type", "application/json")
	current := m.route.Load()
	if current == nil || current.pluginID != id || current.runtime != route.runtime || !current.matchesAccount(account) {
		return errors.New("账号绑定或插件已变更")
	}
	if m.cfg == nil {
		return errors.New("宿主网关配置不可用")
	}
	ctx, err = pluginv1.WithRequestBodyLimit(ctx, m.cfg.Gateway.MaxBodySize)
	if err != nil {
		return err
	}
	rt := current.runtime
	if !rt.beginRequest() {
		return errors.New("插件正在停止")
	}
	resp, err := rt.roundTrip(ctx, req, identity.ProxyURL, account)
	if err != nil {
		rt.finishRequest()
		return errors.New("预热请求中断，请检查插件状态")
	}
	defer resp.Body.Close()
	return checkBPSWarmupResponse(resp)
}

// Describe recognized plugin errors without reflecting arbitrary upstream content
// (which can contain credentials, proxy URLs or request data) in the admin UI.
func bpsWarmupReason(code string) string {
	switch code {
	case "basispoints_transport_error":
		return "BPS 上游连接或发送失败"
	case "basispoints_upstream_error":
		return "BPS 上游未接受请求"
	case "basispoints_ws_disconnected":
		return "BPS WebSocket 在生成完成前断开"
	case "basispoints_ws_protocol_error", "basispoints_invalid_first_event", "basispoints_protocol_error":
		return "BPS 上游响应格式异常"
	case "basispoints_ws_timeout":
		return "等待 BPS WebSocket 消息超时"
	case "basispoints_ws_draining":
		return "BPS 上游正在排空连接"
	case "basispoints_response_invalid":
		return "未收到有效的 BPS 终止事件"
	case "basispoints_generation_failed":
		return "BPS 在首次输出前报告生成失败"
	case "rate_limit_exceeded", "usage_limit_reached", "insufficient_quota":
		return "BPS 报告账号限流或额度不足"
	case "model_not_found", "unsupported_model", "model_unavailable":
		return "BPS 报告所选模型不可用"
	case "access_denied", "permission_denied", "invalid_token":
		return "BPS 报告授权失败"
	case "server_error", "capacity_shed", "overloaded", "upstream_overloaded":
		return "BPS 报告服务端错误或容量不足"
	default:
		return ""
	}
}

func checkBPSWarmupResponse(resp *http.Response) error {
	const limit = 1 << 20
	type errorDetail struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	var result struct {
		Status string      `json:"status"`
		Error  errorDetail `json:"error"`
	}
	maxBytes := int64(limit)
	if resp.StatusCode != http.StatusOK {
		maxBytes = 16 << 10
	}
	var decoded bool
	if resp.Body != nil {
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		decoded = err == nil && int64(len(data)) <= maxBytes && json.Unmarshal(data, &result) == nil
	}
	if decoded && (resp.StatusCode != http.StatusOK || result.Status == "failed") {
		if reason := bpsWarmupDetail(result.Error.Code, result.Error.Message); reason != "" {
			return fmt.Errorf("预热请求返回 HTTP %d：%s", resp.StatusCode, reason)
		}
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("预热请求返回 HTTP %d", resp.StatusCode)
	}
	if !decoded {
		return errors.New("预热响应不完整或格式无效")
	}
	if result.Status != "completed" {
		return errors.New("模型未返回完整的 completed 响应")
	}
	return nil
}

func bpsWarmupDetail(code, message string) string {
	reason := bpsWarmupReason(code)
	if reason == "" {
		if message == "BPS generation failed before the first output" {
			return "BPS 在首次输出前报告生成失败"
		}
		return ""
	}
	switch code {
	case "basispoints_upstream_error":
		raw, ok := strings.CutPrefix(message, "upstream returned HTTP ")
		if status, err := strconv.Atoi(raw); ok && len(raw) == 3 && err == nil && status >= 100 && status <= 599 {
			reason = fmt.Sprintf("BPS 上游实际返回 HTTP %d", status)
		}
	case "basispoints_transport_error":
		if message == "WebSocket handshake failed; check proxy, credentials and upstream WebSocket support" {
			reason = "BPS WebSocket 握手未完成"
		}
	}
	return fmt.Sprintf("%s（%s）", reason, code)
}
