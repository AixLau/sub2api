"""Drive a Sub2API-issued ChatGPT authorization.

Workspace selection uses the Codex OAuth helpers. Extra security prompts require user interaction.
The OpenAI authorization code is exchanged only by the Sub2API backend.
"""

from __future__ import annotations

import logging
import uuid
from contextlib import suppress
from pathlib import Path
from urllib.parse import parse_qs, urljoin, urlsplit

from local_relogin import DEFAULT_SOURCE_DIR, _is_rate_limited, _load_upstream, _new_login_flow, parse_account_line

AUTH_ORIGIN = "https://auth.openai.com"
AUTH_PATH = "/api/accounts/authorize"
REDIRECT = "http://127.0.0.1:1455/auth/callback"
RESOURCE = "https://api.openai.com/v1"
PLAN_SCOPE = "chatgpt.tokens.use.direct"
SESSION_DUMP = AUTH_ORIGIN + "/api/accounts/client_auth_session_dump"
CONSENT_GRANT = AUTH_ORIGIN + "/api/accounts/dynamic-agent-clients/consent/grant"
AUTOMATION_LOG = logging.getLogger("platforms.chatgpt")

# Only these public labels may reach a job. Raw URLs, page payloads and
# provider exception messages can contain credentials or an authorization code.
_PAGES = {"sign_in_with_chatgpt_consent", "login_password", "mfa_challenge", "email_otp_verification",
          "add_phone", "choose_an_account", "workspace_selection", "external_url"}
_ERRORS = {"invalid_state", "access_denied", "invalid_request", "invalid_grant", "invalid_credentials",
           "invalid_username_or_password", "incorrect_password", "invalid_otp", "rate_limit_exceeded", "account_deactivated"}
_CREDENTIAL_STEPS = {"authorize_continue_login_codex": "登录账号", "login_password_verify": "密码验证",
                     "submit_mfa_totp": "双重验证", "validate_email_otp": "邮箱验证"}
_NAV_STEPS = {AUTH_PATH: "发起授权", "/log-in": "登录页", "/log-in/password": "密码页", "/choose-an-account": "账号选择页"}
_WORKSPACE_PATHS = ("/workspace", "/select-workspace", "/choose-a-workspace")
_CONSENT_PATHS = ("/sign-in-with-chatgpt/consent", "/sign-in-with-chatgpt/sub2api/consent")
_STOP_REASONS = {
    "consent": "已到「同意应用使用 ChatGPT 套餐」这一步，需在浏览器确认",
    "grant": "未能自动完成套餐授权",
    "sentinel": "获取 OpenAI 登录验证失败，未能继续授权",
    "workspace": "需要在浏览器选择工作区", "verification": "需要在浏览器完成额外验证",
    "login": "登录未完成，未取得有效回调", "navigation": "授权导航未完成，未取得有效回调",
    "unknown_page": "遇到未识别的后续页面，未确认是否需要套餐授权",
    "denied": "授权回调返回 access_denied", "callback_error": "授权回调返回错误",
}


def _safe_label(value, allowed):
    if not isinstance(value, str) or not value:
        return None
    return value if value in allowed else "other"


class _LoginObservation:
    def __init__(self):
        self.summary = ""
        self.page = None
        self.status = None

    def observe(self, stage, response, *, read_json=False):
        status = getattr(response, "status_code", None)
        self.status = status if type(status) is int and 100 <= status <= 599 else None
        parts = [stage]
        if self.status is not None:
            parts.append(f"HTTP {self.status}")
        self.page = None
        if read_json:
            with suppress(ValueError, AttributeError, TypeError):
                data = response.json()
                if isinstance(data, dict):
                    page, error = data.get("page"), data.get("error")
                    self.page = _safe_label(page.get("type"), _PAGES) if isinstance(page, dict) else None
                    code = _safe_label(error.get("code") if isinstance(error, dict) else error, _ERRORS)
                    if self.page:
                        parts.append(f"page.type={self.page}")
                    if code:
                        parts.append(f"error.code={code}")
        self.summary = "，".join(parts)

    def stop(self, reason):
        if self.status == 429:
            return SubscriptionRateLimited(self)
        if reason in ("login", "unknown_page") and self.status in range(200, 300):
            reason = {"sign_in_with_chatgpt_consent": "consent", "workspace_selection": "workspace"}.get(self.page, reason)
        return SubscriptionInteractionRequired(reason, self)


class SubscriptionInteractionRequired(RuntimeError):
    """OpenAI must be opened by the operator to finish this authorization."""

    def __init__(self, reason="unknown_page", observation=None):
        message = _STOP_REASONS.get(reason, _STOP_REASONS["unknown_page"])
        if observation and observation.summary:
            message += f"（最后收到：{observation.summary}）"
        super().__init__(message)


class SubscriptionCallbackError(ValueError):
    """The returned callback failed validation and must not be exchanged."""


class SubscriptionRateLimited(RuntimeError):
    """OpenAI throttled a login step; stop the automatic attempt."""

    def __init__(self, observation=None):
        message = "OpenAI 登录接口限流（HTTP 429），已停止自动尝试"
        if isinstance(observation, _LoginObservation) and observation.summary:
            message += f"；最后收到：{observation.summary}"
        super().__init__(message)


def validate_authorize_url(url: str) -> str:
    if not isinstance(url, str) or len(url) > 8192 or any(ord(char) < 32 for char in url):
        raise ValueError("ChatGPT 订阅 OAuth 授权链接无效")
    target = urlsplit(url)
    query = parse_qs(target.query)
    required = {"redirect_uri": REDIRECT, "response_type": "code", "resource": RESOURCE, "code_challenge_method": "S256"}
    if (
        f"{target.scheme}://{target.netloc}" != AUTH_ORIGIN or target.path != AUTH_PATH or target.fragment
        or any(query.get(key) != [value] for key, value in required.items())
        or any(len(query.get(key, [])) != 1 for key in ("state", "nonce", "code_challenge", "client_id"))
        or PLAN_SCOPE not in " ".join(query.get("scope", [])).split()
    ):
        raise ValueError("ChatGPT 订阅 OAuth 授权链接无效")
    # Accept the previous display name while the importer and gateway roll out separately.
    if query["client_id"] != ["dynamic_agent_client"] or query.get("agent_name_hint") not in (["星链AI"], ["sub2api"]):
        raise ValueError("授权链接必须由 Sub2API 发起")
    return query["state"][0]


def subscription_callback_url(callback: str, state: str) -> str:
    if not isinstance(callback, str) or len(callback) > 8192 or any(ord(char) < 32 for char in callback):
        raise SubscriptionCallbackError("ChatGPT 订阅 OAuth 回调地址无效")
    try:
        target = urlsplit(callback.strip())
    except ValueError:
        raise SubscriptionCallbackError("ChatGPT 订阅 OAuth 回调地址无效") from None
    query = parse_qs(target.query)
    if (
        target._replace(query="", fragment="").geturl() != REDIRECT or target.fragment
        or query.get("state") != [state] or len(query.get("code", [])) != 1 or query.get("error")
        or len(query.get("client_id", [])) != 1 or not query["client_id"][0].startswith("oaiapp_")
    ):
        raise SubscriptionCallbackError("ChatGPT 订阅 OAuth 回调与本次授权不匹配")
    return callback.strip()


def _consent_payload(response, observed: _LoginObservation, stage: str) -> dict:
    observed.observe(stage, response, read_json=True)
    if response.status_code != 200:
        raise observed.stop("grant")
    try:
        data = response.json()
    except ValueError:
        raise observed.stop("grant") from None
    if not isinstance(data, dict):
        raise observed.stop("grant")
    return data


def _consent_headers(flow, device_id: str, observed: _LoginObservation) -> dict:
    token = flow.get_sentinel_token(device_id)
    if not token:
        raise observed.stop("grant")
    navigation_id = getattr(flow, "_consent_navigation_id", None)
    if not navigation_id:
        navigation_id = flow._consent_navigation_id = str(uuid.uuid4())
    headers = {
        **flow._common_headers(AUTH_ORIGIN + "/"),
        "openai-sentinel-token": token,
        "x-access-flow-invocation-id": str(uuid.uuid4()),
        "x-openai-document-navigation-id": navigation_id,
    }
    return headers


def _grant_consent(flow, state: str, agent_name: str, scopes: set[str], observed: _LoginObservation) -> str:
    device_id = flow.result.device_id or flow._get_cookie_value_by_name("oai-did")
    if not device_id:
        raise observed.stop("consent")
    response = flow.session.get(
        SESSION_DUMP, headers=_consent_headers(flow, device_id, observed),
        timeout=25, allow_redirects=False,
    )
    data = _consent_payload(response, observed, "读取套餐授权会话")
    session = data.get("client_auth_session")
    if not isinstance(session, dict):
        raise observed.stop("grant")
    registration = session.get("pending_agent_registration")
    resource = session.get("oauth_resource_consent")
    session_id = session.get("session_id")
    issued_id = session.get("openai_client_id")
    email = session.get("email")
    requested = session.get("requested_oauth_scopes")
    if (
        not isinstance(registration, dict) or not isinstance(resource, dict)
        or not isinstance(session_id, str) or not session_id or data.get("session_id") != session_id
        or not isinstance(email, str) or email.casefold() != flow.result.email.casefold()
        or session.get("email_verified") is not True
        or not isinstance(issued_id, str) or not issued_id.startswith("oaiapp_")
        or registration.get("client_id") != issued_id or registration.get("agent_name_hint") != agent_name
        or resource.get("client_id") != issued_id or resource.get("resource") != RESOURCE
        or not isinstance(requested, list) or not all(isinstance(scope, str) for scope in requested)
        or set(requested) != scopes
    ):
        raise observed.stop("grant")
    grant_headers = _consent_headers(flow, device_id, observed)
    grant_headers["Content-Type"] = "application/json"
    response = flow.session.post(
        CONSENT_GRANT, headers=grant_headers,
        json={"auth_session_id": session_id, "agent_name": agent_name},
        timeout=25, allow_redirects=False,
    )
    grant = _consent_payload(response, observed, "提交套餐授权")
    continuation = grant.get("continue_url")
    if grant.get("method") != "GET" or not isinstance(continuation, str) or not continuation:
        raise observed.stop("grant")
    callback = subscription_callback_url(continuation, state)
    if parse_qs(urlsplit(callback).query)["client_id"] != [issued_id]:
        raise SubscriptionCallbackError("套餐授权回调与本次应用注册不匹配")
    return callback


def _navigate(flow, start: str, state: str, agent_name: str, scopes: set[str],
              observed: _LoginObservation, *, can_login: bool = False) -> str:
    """Follow only OpenAI redirects; never request the loopback callback."""
    current = start
    for _ in range(12):
        if not current or any(ord(char) < 32 for char in current):
            raise observed.stop("navigation")
        target = urlsplit(current)
        if target._replace(query="", fragment="").geturl() == REDIRECT:
            query = parse_qs(target.query)
            if query.get("state") == [state] and query.get("error"):
                raise observed.stop("denied" if query["error"] == ["access_denied"] else "callback_error")
            return subscription_callback_url(current, state)
        if f"{target.scheme}://{target.netloc}" != AUTH_ORIGIN:
            raise observed.stop("navigation")
        path = target.path.rstrip("/")
        is_workspace = path in _WORKSPACE_PATHS
        is_consent = path in _CONSENT_PATHS
        if is_workspace:
            stage = "工作区选择页"
        elif is_consent:
            stage = "套餐授权页"
        elif target.path in _NAV_STEPS:
            stage = _NAV_STEPS[target.path]
        else:
            if target.path.lstrip("/").partition("/")[0] in ("email-verification", "mfa-challenge", "add-phone"):
                raise observed.stop("verification")
            raise observed.stop("unknown_page")
        response = flow.session.get(current, headers=flow._navigation_headers(), timeout=25, allow_redirects=False)
        observed.observe(stage, response, read_json=response.status_code >= 400)
        if response.status_code in (401, 403, 429):
            raise observed.stop("login")
        if response.status_code in (301, 302, 303, 307, 308):
            location = response.headers.get("Location")
            if location:
                current = urljoin(current, location)
                continue
        if is_consent and response.status_code == 200:
            return _grant_consent(flow, state, agent_name, scopes, observed)
        if is_workspace and response.status_code == 200:
            workspace_id = flow._extract_workspace_id() or flow._extract_workspace_id_from_html(response.text or "")
            next_url = flow._workspace_select(workspace_id) if workspace_id else ""
            if not next_url:
                raise observed.stop("workspace")
            current = urljoin(AUTH_ORIGIN, next_url)
            continue
        if can_login and response.status_code == 200 and target.path in ("/log-in", "/log-in/password", "/choose-an-account"):
            # A fresh session has no trusted saved account to select. Continue
            # with the supplied email, not the first remembered account.
            return ""
        break
    raise observed.stop("navigation")


def _login(flow, authorization_url: str, observed: _LoginObservation | None = None) -> str:
    observed = observed or _LoginObservation()
    state = validate_authorize_url(authorization_url)
    query = parse_qs(urlsplit(authorization_url).query)
    agent_name = query["agent_name_hint"][0]
    scopes = set(" ".join(query["scope"]).split())
    callback = _navigate(flow, authorization_url, state, agent_name, scopes, observed, can_login=True)
    if callback:
        return callback
    # Despite its legacy name, this helper only does email/password/TOTP.
    # It does not build a Codex authorization URL or exchange a token.
    next_url = flow._codex_drive_login_from_log_in()
    if not next_url:
        raise observed.stop("login")
    return _navigate(flow, urljoin(AUTH_ORIGIN, next_url), state, agent_name, scopes, observed)


def login_subscription_callback(account_line: str, authorization_url: str, *, proxy: str | None = None,
                                source_dir: Path = DEFAULT_SOURCE_DIR) -> str:
    email, password, secret = parse_account_line(account_line)
    validate_authorize_url(authorization_url)
    auth_flow, config, *_ = _load_upstream(source_dir)
    observed = _LoginObservation()

    class SubscriptionFlow(auth_flow):
        def get_sentinel_token(self, device_id):
            try:
                return super().get_sentinel_token(device_id)
            except Exception as exc:
                if _is_rate_limited(str(exc)):
                    raise SubscriptionRateLimited() from None
                raise observed.stop("sentinel") from None

        def _trace_http(self, step, resp, extra_request=None):
            if step in _CREDENTIAL_STEPS:
                observed.observe(_CREDENTIAL_STEPS[step], resp, read_json=True)

        # The upstream helper calls these while interpreting continuation URLs.
        # Keep provider interaction out of the shared credential step.
        def _normalize_continue_url(self, url):
            return urljoin(AUTH_ORIGIN, url) if url else ""

        def _handle_add_phone_verification(self, *args, **kwargs):
            raise observed.stop("verification")

    flow = _new_login_flow(
        SubscriptionFlow, config, email, password, "".join(secret.split()).upper(), proxy,
        OAUTH_CODEX_RT_EXCHANGE="0",
    )
    flow.result.email, flow.result.password = email, password
    # Private provider errors can include page bodies or authorization URLs.
    previous_disabled = AUTOMATION_LOG.disabled
    AUTOMATION_LOG.disabled = True
    try:
        return _login(flow, authorization_url, observed)
    except (SubscriptionInteractionRequired, SubscriptionRateLimited, SubscriptionCallbackError):
        raise
    except Exception as exc:
        if _is_rate_limited(str(exc)):
            raise SubscriptionRateLimited(observed) from None
        raise observed.stop("login" if observed.summary else "navigation") from None
    finally:
        AUTOMATION_LOG.disabled = previous_disabled
        with suppress(Exception):
            flow.session.close()
