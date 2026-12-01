package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/gin-gonic/gin"
)

// ErrNoAllowedCodexAccounts indicates that every otherwise schedulable account
// was filtered by the request's codex_cli_only policy.
var ErrNoAllowedCodexAccounts = errors.New("no accounts allow this Codex client")

type codexRestrictionRequestContextKey struct{}

// CodexRestrictionRequest carries the inbound client identity through account
// selection so codex_cli_only can participate in scheduling before a slot is
// acquired or an upstream request is started.
type CodexRestrictionRequest struct {
	Context *gin.Context
	Body    []byte
}

// WithCodexRestrictionRequest attaches the current inbound request to a
// scheduler context. The body is only inspected for configured fingerprint
// signals and is never logged by the scheduler.
func WithCodexRestrictionRequest(ctx context.Context, c *gin.Context, body []byte) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, codexRestrictionRequestContextKey{}, CodexRestrictionRequest{Context: c, Body: body})
}

func codexRestrictionRequestFromContext(ctx context.Context) (CodexRestrictionRequest, bool) {
	if ctx == nil {
		return CodexRestrictionRequest{}, false
	}
	req, ok := ctx.Value(codexRestrictionRequestContextKey{}).(CodexRestrictionRequest)
	return req, ok && req.Context != nil
}

func (s *OpenAIGatewayService) codexAccountAllowedForScheduling(ctx context.Context, account *Account) (bool, string) {
	if account.IsChatGPTSubscription() && s.cfg != nil && !s.cfg.ChatGPTSubscription.Enabled {
		return false, "chatgpt_subscription_disabled"
	}
	return codexAccountAllowedForSchedulingWithCache(ctx, account, s.accountRepo, s.settingService, s.codexClientCache, s.getCodexClientRestrictionDetector())
}

// codexAccountAllowedForScheduling keeps the historical signature for tests
// and narrow callers that do not have a cache. Production paths use the
// cache-aware variant so a Redis hit avoids a per-candidate DB refresh.
func codexAccountAllowedForScheduling(ctx context.Context, account *Account, accountRepo AccountRepository, settings *SettingService, detector CodexClientRestrictionDetector) (bool, string) {
	return codexAccountAllowedForSchedulingWithCache(ctx, account, accountRepo, settings, nil, detector)
}

func codexAccountAllowedForSchedulingWithCache(ctx context.Context, account *Account, accountRepo AccountRepository, settings *SettingService, cache CodexClientConfigCache, detector CodexClientRestrictionDetector) (bool, string) {
	req, ok := codexRestrictionRequestFromContext(ctx)
	if account == nil || !account.IsOpenAIOAuth() || (!ok && codexRestrictionContextUserID(ctx) <= 0) {
		return true, ""
	}
	if detector == nil {
		detector = NewOpenAICodexClientRestrictionDetector(nil)
	}

	state, known := resolveCodexClientAccountState(ctx, account, accountRepo, cache)
	if !known {
		// A cache miss plus an unavailable database means the account flag is
		// unknown. Non-Codex clients must not be routed to a possibly restricted
		// account; Codex clients may still use it only after the policy gate.
		if !ok {
			return false, "account_unavailable"
		}
		state = CodexClientAccountState{Enabled: true}
	}
	if !state.Enabled {
		return true, ""
	}

	policy := CodexRestrictionPolicy{EngineFingerprintSignals: openai.DefaultEngineFingerprintSignals}
	if settings != nil {
		policy = settings.GetCodexRestrictionPolicy(ctx)
	}
	checkedAccount := codexAccountWithClientState(account, state)
	if !ok {
		// Preserve the legacy path for callers without an inbound request: only
		// the user-level policy can be evaluated.
		if reason := policy.userDenialReason(codexRestrictionContextUserID(ctx)); reason != "" {
			return false, reason
		}
		return true, ""
	}

	// force_codex_cli is an explicit global bypass: every client is treated as
	// a Codex CLI client. The detector still applies the user blacklist first.
	if forced, isForced := detector.(interface{ ForceCodexCLIEnabled() bool }); isForced && forced.ForceCodexCLIEnabled() {
		result := detector.Detect(req.Context, checkedAccount, policy, req.Body)
		return result.Matched, result.Reason
	}

	// Client-type filtering happens in the candidate phase. A request that does
	// not match the Codex client identity must be routed to accounts that do not
	// enable codex_cli_only instead of being rejected at the forwarding stage.
	identity := matchCodexClientIdentity(req.Context.GetHeader("User-Agent"), req.Context.GetHeader("originator"), checkedAccount, policy)
	if !identity.Matched {
		return false, CodexClientRestrictionReasonNonCodexClient
	}
	if reason := policy.userDenialReason(codexRestrictionContextUserID(ctx)); reason != "" {
		return false, reason
	}
	result := detector.Detect(req.Context, checkedAccount, policy, req.Body)
	return result.Matched, result.Reason
}

func resolveCodexClientAccountState(ctx context.Context, account *Account, accountRepo AccountRepository, cache CodexClientConfigCache) (CodexClientAccountState, bool) {
	if account == nil {
		return CodexClientAccountState{}, false
	}
	if cache != nil && account.ID > 0 {
		state, found, err := cache.GetCodexClientAccountState(ctx, account.ID)
		if err == nil && found {
			// When the scheduler snapshot carries the flag explicitly, use it as
			// a consistency witness. A mismatch means one of the writes was lost
			// (snapshot vs Redis); never guess, fall back to the database.
			if explicit, ok := account.Extra["codex_cli_only"].(bool); ok && explicit != state.Enabled {
				// fall through to the repository
			} else {
				return state, true
			}
		}
	}
	if accountRepo != nil && account.ID > 0 {
		fresh, err := accountRepo.GetByID(ctx, account.ID)
		if err != nil || fresh == nil {
			return CodexClientAccountState{}, false
		}
		state := CodexClientAccountStateFromAccount(fresh)
		if cache != nil {
			_ = cache.SetCodexClientAccountState(ctx, account.ID, state, DefaultCodexClientConfigCacheTTL)
		}
		return state, true
	}
	if cache == nil {
		return CodexClientAccountStateFromAccount(account), true
	}
	return CodexClientAccountState{}, false
}

// codexRestrictionDeniedError maps a scheduling denial to the caller-visible
// error class. Non-Codex clients are a candidate filter, so exhausting the pool
// is the ordinary no-available-account result, not the Codex-only 403.
func codexRestrictionDeniedError(reason, requestedModel string) error {
	if reason == CodexClientRestrictionReasonNonCodexClient {
		return noAvailableOpenAISelectionError(requestedModel, false, "")
	}
	return noAllowedCodexAccountsError(requestedModel)
}

func codexAccountWithClientState(account *Account, state CodexClientAccountState) *Account {
	if account == nil {
		return nil
	}
	cloned := *account
	extra := make(map[string]any, len(account.Extra)+2)
	for key, value := range account.Extra {
		extra[key] = value
	}
	if state.Enabled {
		extra["codex_cli_only"] = true
	} else {
		delete(extra, "codex_cli_only")
	}
	if state.AppServerAllowed {
		extra["codex_cli_only_allow_app_server"] = true
	} else {
		delete(extra, "codex_cli_only_allow_app_server")
	}
	cloned.Extra = extra
	return &cloned
}

// CodexOfficialClientsOnlyMessage 是 codex_cli_only 拒绝时面向客户端的通用兜底文案。
// 用户权限与版本越界使用各自文案，其余客户端身份拒绝使用通用文案：
// 未命中官方/黑名单/缺指纹/版本无法识别都沿用这句（避免向伪装客户端泄露门控细节）。
const CodexOfficialClientsOnlyMessage = "This account only allows Codex official clients"
const CodexUserBlockedMessage = "You are not allowed to use accounts restricted to Codex official clients"

const (
	// CodexClientRestrictionReasonDisabled 表示账号未开启 codex_cli_only。
	CodexClientRestrictionReasonDisabled = "codex_cli_only_disabled"
	// CodexClientRestrictionReasonMatchedUA 表示请求命中官方客户端 UA 白名单。
	CodexClientRestrictionReasonMatchedUA = "official_client_user_agent_matched"
	// CodexClientRestrictionReasonMatchedOriginator 表示请求命中官方客户端 originator 白名单。
	CodexClientRestrictionReasonMatchedOriginator = "official_client_originator_matched"
	// CodexClientRestrictionReasonNotMatchedUA 表示请求未命中任何允许的客户端身份。
	CodexClientRestrictionReasonNotMatchedUA = "official_client_user_agent_not_matched"
	// CodexClientRestrictionReasonNonCodexClient 表示请求不是 Codex 客户端。
	// 该原因不参与"仅 Codex 账号"拒绝文案：调用方应在候选阶段过滤掉受限账号，
	// 没有剩余账号时按普通无可用账号处理。
	CodexClientRestrictionReasonNonCodexClient = "non_codex_client"
	// CodexClientRestrictionReasonForceCodexCLI 表示通过 ForceCodexCLI 配置兜底放行。
	CodexClientRestrictionReasonForceCodexCLI = "force_codex_cli_enabled"
	// CodexClientRestrictionReasonBlacklisted 表示请求命中全局黑名单（门内 deny 最先，OR 语义）。
	CodexClientRestrictionReasonBlacklisted = "blacklist_matched"
	// CodexClientRestrictionReasonUserBlacklisted 表示当前系统用户被禁止使用 codex_cli_only 账号。
	CodexClientRestrictionReasonUserBlacklisted   = "user_blacklisted"
	CodexClientRestrictionReasonPolicyUnavailable = "user_blacklist_unavailable"
	// CodexClientRestrictionReasonMatchedWhitelistClient 表示请求命中全局白名单条目。
	CodexClientRestrictionReasonMatchedWhitelistClient = "whitelist_client_matched"
	// CodexClientRestrictionReasonVersionTooLow 表示 UA 解析出的 Codex 引擎版本低于最低要求。
	CodexClientRestrictionReasonVersionTooLow = "codex_version_too_low"
	// CodexClientRestrictionReasonMissingEngineFingerprint 表示 strict 指纹门下缺少 codex 引擎指纹头。
	CodexClientRestrictionReasonMissingEngineFingerprint = "missing_engine_fingerprint"
	// CodexClientRestrictionReasonVersionUndetectable 表示 codex_cli_only 下无法从 UA 解析出 Codex 引擎版本。
	CodexClientRestrictionReasonVersionUndetectable = "codex_version_undetectable"
	// CodexClientRestrictionReasonVersionTooHigh 表示 UA 解析出的 Codex 引擎版本高于最高允许版本。
	CodexClientRestrictionReasonVersionTooHigh = "codex_version_too_high"
	// CodexClientRestrictionReasonMatchedAppServerClient 表示 App Server 开关开启时对未列名客户端开闸放行（仍过引擎门）。
	CodexClientRestrictionReasonMatchedAppServerClient = "app_server_client_matched"
)

// CodexRestrictionPolicy 是 codex_cli_only 判定所需的全局策略快照，由调用方从全局设置解析注入（global-only）。
// 账号侧只有 codex_cli_only 开关本身；用户黑名单、黑/白名单、最低版本、指纹门均为全局设置。
type CodexRestrictionPolicy struct {
	DeniedUserIDs            map[int64]struct{} // 全局用户黑名单，优先于所有客户端身份规则
	UserBlacklistUnavailable bool
	Whitelist                []openai.AllowedClientEntry      // 全局白名单（默认校验 Originator 与 UA，可逐条启用仅匹配 UA）
	Blacklist                []openai.AllowedClientEntry      // 全局自由黑名单（OR，宽 deny）
	MinCodexVersion          string                           // 最低 Codex 引擎版本 semver；""=不校验
	MaxCodexVersion          string                           // 最高 Codex 引擎版本 semver；""=不校验
	AllowAppServerClients    bool                             // App Server 开关：对未列名客户端开闸（仍受引擎门约束）
	EngineFingerprintSignals []openai.EngineFingerprintSignal // 引擎指纹门信号列表（勾选 AND / 行内变体 OR）；缺省=默认种子(只勾 x-codex-)
}

// CodexClientRestrictionDetectionResult 是 codex_cli_only 统一检测入口结果。
type CodexClientRestrictionDetectionResult struct {
	Enabled bool
	Matched bool
	Reason  string
	// DetectedVersion 是从官方 UA 解析出的 Codex 引擎版本；仅在版本门拒绝
	// (VersionTooLow / VersionTooHigh) 时填充，供面向客户端的差异化文案使用。
	DetectedVersion string
	// MinCodexVersion 是触发 VersionTooLow 时的最低要求版本（来自策略快照）。
	MinCodexVersion string
	// MaxCodexVersion 是触发 VersionTooHigh 时的最高允许版本（来自策略快照）。
	MaxCodexVersion string
}

// CodexClientRestrictionDetector 定义 codex_cli_only 统一检测入口。
type CodexClientRestrictionDetector interface {
	Detect(c *gin.Context, account *Account, policy CodexRestrictionPolicy, body []byte) CodexClientRestrictionDetectionResult
}

// OpenAICodexClientRestrictionDetector 为 OpenAI OAuth codex_cli_only 的默认实现。
type OpenAICodexClientRestrictionDetector struct {
	cfg *config.Config
}

func NewOpenAICodexClientRestrictionDetector(cfg *config.Config) *OpenAICodexClientRestrictionDetector {
	return &OpenAICodexClientRestrictionDetector{cfg: cfg}
}

// ForceCodexCLIEnabled exposes the global bypass so the scheduler can classify
// every client as a Codex CLI client consistently with Detect.
func (d *OpenAICodexClientRestrictionDetector) ForceCodexCLIEnabled() bool {
	return d != nil && d.cfg != nil && d.cfg.Gateway.ForceCodexCLI
}

// codexClientIdentity 描述一次请求是否属于 Codex 客户端家族，以及命中的
// 识别来源。它只回答“客户端类型”，不包含账号开关、用户黑名单、版本或
// 指纹门等账号/policy 判定，供调度阶段和转发阶段共用。
type codexClientIdentity struct {
	Matched         bool
	Reason          string
	SkipFingerprint bool
}

func matchCodexClientIdentity(userAgent, originator string, account *Account, policy CodexRestrictionPolicy) codexClientIdentity {
	switch {
	case openai.IsCodexOfficialClientRequestStrict(userAgent):
		return codexClientIdentity{Matched: true, Reason: CodexClientRestrictionReasonMatchedUA}
	case openai.IsCodexOfficialClientOriginator(originator):
		return codexClientIdentity{Matched: true, Reason: CodexClientRestrictionReasonMatchedOriginator}
	default:
		if entry, ok := openai.MatchClientEntry(userAgent, originator, policy.Whitelist); ok {
			return codexClientIdentity{
				Matched:         true,
				Reason:          CodexClientRestrictionReasonMatchedWhitelistClient,
				SkipFingerprint: entry.SkipEngineFingerprint,
			}
		}
		if policy.AllowAppServerClients || (account != nil && account.IsCodexCLIOnlyAppServerAllowed()) {
			return codexClientIdentity{Matched: true, Reason: CodexClientRestrictionReasonMatchedAppServerClient}
		}
	}
	return codexClientIdentity{Reason: CodexClientRestrictionReasonNotMatchedUA}
}

// Detect 门控顺序（每步可短路）：
//  1. 账号未开 codex_cli_only → 不限制（Disabled）。
//  2. 用户黑名单命中 → 立即拒（优先于所有客户端身份规则）。
//  3. gateway.force_codex_cli → 全局旁路放行（ForceCodexCLI）。
//  4. 黑名单命中 → 立即拒（门内 deny 最先，OR 语义）。
//  5. 身份候选：官方 UA / 官方 originator / 全局白名单 / App Server 开闸（全局开关 OR 账号开关）；都不命中 → 拒（NotMatchedUA）。
//  6. Codex 版本（仅官方候选）：版本必须可解析（否则 VersionUndetectable）；< Min → 拒（TooLow）；> Max → 拒（TooHigh）。
//  7. 引擎指纹 AND 硬门：按 EngineFingerprintSignals 列表勾选 AND 判定（无任何 Required 信号→放行，即「关闭指纹门」=取消所有勾选）；白名单条目可显式 skip。
func (d *OpenAICodexClientRestrictionDetector) Detect(c *gin.Context, account *Account, policy CodexRestrictionPolicy, body []byte) CodexClientRestrictionDetectionResult {
	if account == nil || !account.IsCodexCLIOnlyEnabled() {
		return CodexClientRestrictionDetectionResult{Enabled: false, Matched: false, Reason: CodexClientRestrictionReasonDisabled}
	}

	if reason := policy.userDenialReason(codexSessionIdentityUserID(c)); reason != "" {
		return CodexClientRestrictionDetectionResult{Enabled: true, Reason: reason}
	}

	if d != nil && d.cfg != nil && d.cfg.Gateway.ForceCodexCLI {
		return CodexClientRestrictionDetectionResult{Enabled: true, Matched: true, Reason: CodexClientRestrictionReasonForceCodexCLI}
	}

	userAgent := ""
	originator := ""
	var header http.Header
	if c != nil {
		userAgent = c.GetHeader("User-Agent")
		originator = c.GetHeader("originator")
		if c.Request != nil {
			header = c.Request.Header
		}
	}

	// 4. 黑名单优先（门内 deny 最先，OR：任一已声明字段命中即拒）。
	if openai.MatchDenyEntries(userAgent, originator, policy.Blacklist) {
		return CodexClientRestrictionDetectionResult{Enabled: true, Matched: false, Reason: CodexClientRestrictionReasonBlacklisted}
	}

	// 5. 身份候选（优先级：官方 > 全局白名单 > App Server 开闸：全局开关 OR 账号开关）。
	identity := matchCodexClientIdentity(userAgent, originator, account, policy)
	if !identity.Matched {
		return CodexClientRestrictionDetectionResult{Enabled: true, Matched: false, Reason: identity.Reason}
	}
	reason := identity.Reason
	skipFingerprint := identity.SkipFingerprint

	// 6. Codex 版本：仅对官方候选（官方 UA / 官方 originator）。版本必须可识别（需求②），再校验 [min,max]。
	//    白名单/账号预设/App Server 候选可能不带可解析引擎版本，整块跳过。
	if reason == CodexClientRestrictionReasonMatchedUA || reason == CodexClientRestrictionReasonMatchedOriginator {
		ver, ok := openai.ParseCodexEngineVersion(userAgent)
		if !ok {
			return CodexClientRestrictionDetectionResult{Enabled: true, Matched: false, Reason: CodexClientRestrictionReasonVersionUndetectable}
		}
		if policy.MinCodexVersion != "" && CompareVersions(ver, policy.MinCodexVersion) < 0 {
			return CodexClientRestrictionDetectionResult{
				Enabled:         true,
				Matched:         false,
				Reason:          CodexClientRestrictionReasonVersionTooLow,
				DetectedVersion: ver,
				MinCodexVersion: policy.MinCodexVersion,
			}
		}
		if policy.MaxCodexVersion != "" && CompareVersions(ver, policy.MaxCodexVersion) > 0 {
			return CodexClientRestrictionDetectionResult{
				Enabled:         true,
				Matched:         false,
				Reason:          CodexClientRestrictionReasonVersionTooHigh,
				DetectedVersion: ver,
				MaxCodexVersion: policy.MaxCodexVersion,
			}
		}
	}

	// 7. 引擎指纹 AND 硬门。对所有候选生效;唯一例外:命中的白名单条目显式 SkipEngineFingerprint。
	//    按全局信号列表判定:所有勾选(Required)信号都命中即放行,每条命中任一变体即满足(行内 OR);
	//    无任何勾选信号 → 视为无要求放行(即「关闭指纹门」=取消所有勾选)。ForceCodexCLI 与黑名单不经此门。
	if !skipFingerprint {
		if !openai.EvaluateEngineFingerprint(header, body, policy.EngineFingerprintSignals) {
			return CodexClientRestrictionDetectionResult{Enabled: true, Matched: false, Reason: CodexClientRestrictionReasonMissingEngineFingerprint}
		}
	}

	return CodexClientRestrictionDetectionResult{Enabled: true, Matched: true, Reason: reason}
}

func codexRestrictionContextUserID(ctx context.Context) int64 {
	if ctx == nil {
		return 0
	}
	userID, _ := ctx.Value(ctxkey.UserID).(int64)
	return userID
}

func (p CodexRestrictionPolicy) userDenialReason(userID int64) string {
	if p.UserBlacklistUnavailable {
		return CodexClientRestrictionReasonPolicyUnavailable
	}
	if _, denied := p.DeniedUserIDs[userID]; userID > 0 && denied {
		return CodexClientRestrictionReasonUserBlacklisted
	}
	return ""
}

// enforceCodexClientRestriction is the HTTP forwarding boundary shared by the
// Responses, compatibility, image, search and token-count entry points.
func (s *OpenAIGatewayService) enforceCodexClientRestriction(ctx context.Context, c *gin.Context, account *Account, body []byte) error {
	result := s.detectCodexClientRestriction(c, account, body)
	logCodexCLIOnlyDetection(ctx, c, account, getAPIKeyIDFromContext(c), result, body)
	if !result.Enabled || result.Matched {
		return nil
	}
	MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
	if result.Reason == CodexClientRestrictionReasonNotMatchedUA {
		// The scheduler should already have excluded restricted accounts for a
		// non-Codex client. Reaching this branch means the account changed after
		// selection; report the ordinary no-account result instead of rejecting
		// the request as a client-type policy violation.
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{
			"type": "api_error", "message": "No available OpenAI accounts",
		}})
		return fmt.Errorf("codex client account mismatch: %s", result.Reason)
	}
	status := http.StatusForbidden
	errType := "forbidden_error"
	if result.Reason == CodexClientRestrictionReasonPolicyUnavailable {
		status = http.StatusServiceUnavailable
		errType = "api_error"
	}
	c.JSON(status, gin.H{"error": gin.H{
		"type": errType, "message": CodexClientRestrictionMessage(result),
	}})
	return fmt.Errorf("codex_cli_only restriction: %s", result.Reason)
}

// CodexClientRestrictionMessage 把检测结果映射为面向客户端的 403 文案。
// 用户权限与策略读取失败有独立文案；版本越界给出实际版本号与边界。
// 对已经识别为官方 Codex 的版本越界请求，
// 这类请求其实已被识别为官方 Codex（命中官方 UA/originator），再回「只允许官方客户端」会误导；
// 其余拒绝原因统一沿用通用兜底句，不暴露门控细节。
func CodexClientRestrictionMessage(r CodexClientRestrictionDetectionResult) string {
	switch r.Reason {
	case CodexClientRestrictionReasonUserBlacklisted:
		return CodexUserBlockedMessage
	case CodexClientRestrictionReasonPolicyUnavailable:
		return "Account access policy is temporarily unavailable"
	case CodexClientRestrictionReasonVersionTooLow:
		return fmt.Sprintf(
			"Your Codex version (%s) is below the minimum required version (%s). Please update Codex.",
			r.DetectedVersion, r.MinCodexVersion)
	case CodexClientRestrictionReasonVersionTooHigh:
		return fmt.Sprintf(
			"Your Codex version (%s) exceeds the maximum allowed version (%s). Please downgrade Codex to %s or lower.",
			r.DetectedVersion, r.MaxCodexVersion, r.MaxCodexVersion)
	default:
		return CodexOfficialClientsOnlyMessage
	}
}
