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

func checkBPSWarmupResponse(resp *http.Response) error {
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("预热请求返回 HTTP %d", resp.StatusCode)
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit {
		return errors.New("预热响应不完整或过大")
	}
	var result struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(data, &result) != nil || result.Status != "completed" {
		return errors.New("模型未返回完整的 completed 响应")
	}
	return nil
}
