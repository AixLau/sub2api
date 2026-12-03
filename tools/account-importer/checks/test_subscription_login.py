import json
import re
import unittest
from datetime import timedelta
from types import SimpleNamespace
from urllib.parse import quote_plus, urlencode
from unittest.mock import AsyncMock, Mock, patch

import httpx

from fake_store import FakeStore, wait_for_operation
from job_manager import JobManager
from sub2api_client import AdminAPIError, Sub2APIClient
from subscription_login import (
    AUTH_ORIGIN, AUTH_PATH, CONSENT_GRANT, REDIRECT, RESOURCE, SESSION_DUMP,
    SubscriptionCallbackError, SubscriptionInteractionRequired, SubscriptionRateLimited,
    _login, login_subscription_callback, subscription_callback_url, validate_authorize_url,
)
from test_web_service import FakeClient
from web_service import create_app

LINE = "test@example.com----private-password----JBSWY3DPEHPK3PXP"
STATE = "test-state"
URL = AUTH_ORIGIN + AUTH_PATH + "?" + urlencode({
    "redirect_uri": REDIRECT, "resource": RESOURCE, "response_type": "code", "code_challenge_method": "S256",
    "state": STATE, "nonce": "test-nonce", "code_challenge": "test-challenge", "client_id": "dynamic_agent_client",
    "agent_name_hint": "星链AI", "scope": "openid email chatgpt.tokens.use.direct",
})
CALLBACK = REDIRECT + "?code=private-code&state=" + STATE + "&client_id=oaiapp_test"


class SimulatedFlow:
    def __init__(self, continuation=CALLBACK, first_status=302, landing="/log-in"):
        self.session = self
        self.result = SimpleNamespace(device_id="", email="test@example.com")
        self.continuation = continuation
        self.first_status = first_status
        self.landing = landing
        self.calls = []

    def get(self, url, **kwargs):
        self.calls.append(("GET", url))
        assert kwargs["allow_redirects"] is False
        if url == URL:
            return SimpleNamespace(status_code=self.first_status, headers={"Location": self.landing})
        return SimpleNamespace(status_code=200, headers={}, text="fixture page")

    def _get_cookie_value_by_name(self, name):
        return ""

    def _navigation_headers(self):
        return {}

    def _codex_drive_login_from_log_in(self):
        self.calls.append(("shared-credential-login",))
        return self.continuation


class SubscriptionProtocolChecks(unittest.TestCase):
    def run_login(self, flow):
        return _login(flow, URL)

    def test_password_totp_and_loopback_capture(self):
        for landing in ("/log-in", "/choose-an-account"):
            with self.subTest(landing=landing):
                flow = SimulatedFlow(landing=landing)
                self.assertEqual(self.run_login(flow), CALLBACK)
                self.assertEqual(flow.calls, [("GET", URL), ("GET", AUTH_ORIGIN + landing), ("shared-credential-login",)])

    def test_adapter_passes_credentials_to_shared_flow_and_never_runs_codex_exchange(self):
        observed = {}

        class Flow(SimulatedFlow):
            def __init__(self, config, env_overrides, account_callback):
                super().__init__(landing="/choose-an-account")
                self.account_callback = account_callback
                observed.update(env_overrides)

            def _codex_drive_login_from_log_in(self):
                observed.update(self.account_callback(self.result.email))
                observed["other_account"] = self.account_callback("other@example.com")
                self.assert_ready()
                return CALLBACK

            def assert_ready(self):
                if self.result.email != "test@example.com" or self.result.totp_secret != "JBSWY3DPEHPK3PXP":
                    raise AssertionError("wrong account")

            def close(self):
                observed["closed"] = True

        with patch("subscription_login._load_upstream", return_value=(Flow, SimpleNamespace, None, None, None)):
            self.assertEqual(login_subscription_callback(LINE, URL), CALLBACK)
        self.assertEqual(observed["OAUTH_CODEX_RT_EXCHANGE"], "0")
        self.assertEqual(observed["password"], "private-password")
        self.assertEqual(observed["totp_secret"], "JBSWY3DPEHPK3PXP")
        self.assertEqual(observed["other_account"], {})
        self.assertTrue(observed["closed"])

    def test_workspace_selection_uses_codex_choice_before_page_fallback(self):
        for session_id, html_id, target in (("team-b", "team-a", CALLBACK), ("", "team-a", CALLBACK), ("", "", None)):
            with self.subTest(session_id=session_id, html_id=html_id):
                flow = SimulatedFlow(continuation="/select-workspace")
                flow._extract_workspace_id = Mock(return_value=session_id)
                flow._extract_workspace_id_from_html = Mock(return_value=html_id)
                flow._workspace_select = Mock(return_value=target)
                if target:
                    self.assertEqual(self.run_login(flow), CALLBACK)
                    flow._workspace_select.assert_called_once_with(session_id or html_id)
                else:
                    with self.assertRaisesRegex(SubscriptionInteractionRequired, "工作区"):
                        self.run_login(flow)
                    flow._workspace_select.assert_not_called()
                if session_id:
                    flow._extract_workspace_id_from_html.assert_not_called()
                else:
                    flow._extract_workspace_id_from_html.assert_called_once_with("fixture page")

    def test_consent_redirect_after_workspace_uses_normal_callback_validation(self):
        consent = AUTH_ORIGIN + "/sign-in-with-chatgpt/consent"
        for location, valid in ((CALLBACK, True), (CALLBACK.replace(STATE, 'other-state'), False)):
            with self.subTest(valid=valid):
                class Flow(SimulatedFlow):
                    def get(self, url, **kwargs):
                        response = super().get(url, **kwargs)
                        if url == consent:
                            return SimpleNamespace(status_code=302, headers={"Location": location})
                        return response

                flow = Flow(continuation="/workspace")
                flow._extract_workspace_id = Mock(return_value="team-b")
                flow._workspace_select = Mock(return_value=consent)
                if valid:
                    self.assertEqual(self.run_login(flow), CALLBACK)
                else:
                    with self.assertRaisesRegex(ValueError, "回调与本次授权不匹配"):
                        self.run_login(flow)
                flow._workspace_select.assert_called_once_with("team-b")
                self.assertEqual(flow.calls[-1], ("GET", consent))

    def test_consent_grant_uses_the_current_session_and_validates_callback(self):
        for mode in ("success", "wrong_email", "wrong_scope", "wrong_state", "wrong_client", "rate_limit"):
            with self.subTest(mode=mode):
                flow = SimulatedFlow("/sign-in-with-chatgpt/consent")
                flow.get_sentinel_token = Mock(side_effect=["session-token", "grant-token"])
                flow._common_headers = Mock(return_value={"Referer": AUTH_ORIGIN + "/"})
                flow._get_cookie_value_by_name = Mock(return_value="device-id")
                session = {
                    "session_id": "auth-session", "openai_client_id": "oaiapp_test",
                    "email": "other@example.com" if mode == "wrong_email" else "TEST@example.com",
                    "email_verified": True,
                    "requested_oauth_scopes": ["openid", "email", "chatgpt.tokens.use.direct"],
                    "pending_agent_registration": {"client_id": "oaiapp_test", "agent_name_hint": "星链AI"},
                    "oauth_resource_consent": {"client_id": "oaiapp_test", "resource": RESOURCE},
                }
                if mode == "wrong_scope":
                    session["requested_oauth_scopes"].append("profile")
                original_get = flow.get

                def get(url, **kwargs):
                    if url == SESSION_DUMP:
                        self.assertFalse(kwargs["allow_redirects"])
                        self.assertEqual(kwargs["headers"]["openai-sentinel-token"], "session-token")
                        return SimpleNamespace(status_code=200, json=lambda: {
                            "session_id": "auth-session", "client_auth_session": session,
                        })
                    return original_get(url, **kwargs)

                flow.get = get
                callback = CALLBACK
                if mode == "wrong_state":
                    callback = callback.replace(STATE, "wrong")
                if mode == "wrong_client":
                    callback = callback.replace("oaiapp_test", "oaiapp_wrong")
                flow.post = Mock(return_value=SimpleNamespace(
                    status_code=429 if mode == "rate_limit" else 200,
                    json=lambda: {"method": "GET", "continue_url": callback, "page": {"type": "external_url"}},
                ))
                if mode == "success":
                    self.assertEqual(self.run_login(flow), CALLBACK)
                else:
                    error = (SubscriptionRateLimited if mode == "rate_limit" else
                             SubscriptionCallbackError if mode in ("wrong_state", "wrong_client") else
                             SubscriptionInteractionRequired)
                    with self.assertRaises(error):
                        self.run_login(flow)
                if mode in ("wrong_email", "wrong_scope"):
                    flow.post.assert_not_called()
                else:
                    request = flow.post.call_args
                    self.assertEqual(request.args[0], CONSENT_GRANT)
                    self.assertEqual(request.kwargs["json"], {"auth_session_id": "auth-session", "agent_name": "星链AI"})
                    self.assertEqual(request.kwargs["headers"]["Referer"], AUTH_ORIGIN + "/")
                    self.assertEqual(request.kwargs["headers"]["openai-sentinel-token"], "grant-token")
                    self.assertEqual(request.kwargs["headers"]["Content-Type"], "application/json")
                    self.assertRegex(request.kwargs["headers"]["x-access-flow-invocation-id"], r"^[0-9a-f-]{36}$")
                    self.assertRegex(request.kwargs["headers"]["x-openai-document-navigation-id"], r"^[0-9a-f-]{36}$")
                    self.assertEqual(request.kwargs["timeout"], 25)
                    self.assertFalse(request.kwargs["allow_redirects"])
                self.assertNotIn(("GET", callback), flow.calls)

    def test_consent_page_is_read_but_unknown_and_external_links_are_not(self):
        for target, reason in (
            (AUTH_ORIGIN + "/sign-in-with-chatgpt/consent?state=never-show-this", "套餐授权页，HTTP 200"),
            (AUTH_ORIGIN + "/private-page?token=never-show-this", "未识别"),
            ("https://other.example/sign-in-with-chatgpt/consent", "导航未完成"),
        ):
            with self.subTest(target=target):
                flow = SimulatedFlow(target)
                with self.assertRaisesRegex(SubscriptionInteractionRequired, reason) as caught:
                    self.run_login(flow)
                self.assertEqual(("GET", target) in flow.calls, reason == "套餐授权页，HTTP 200")
                self.assertNotIn("never-show-this", str(caught.exception))

    def test_credential_step_retains_only_known_page_and_error_codes(self):
        cases = [
            (200, {"page": {"type": "sign_in_with_chatgpt_consent"}}, "", "同意应用使用", "page.type=sign_in_with_chatgpt_consent"),
            (409, {"error": {"code": "invalid_state", "message": CALLBACK}}, None, "登录未完成", "error.code=invalid_state"),
            (403, {"page": {"type": "private-label"}, "error": {"code": "private-code"}}, None, "page.type=other", "error.code=other"),
        ]
        for status, data, continuation, message, detail in cases:
            with self.subTest(status=status):
                class Flow(SimulatedFlow):
                    def __init__(self, *args, **kwargs):
                        super().__init__()

                    def _codex_drive_login_from_log_in(self):
                        self._trace_http("submit_mfa_totp", SimpleNamespace(status_code=status, json=lambda: data), extra_request={"body": LINE})
                        if continuation is None:
                            raise RuntimeError("private-password " + CALLBACK)
                        return continuation

                with patch("subscription_login._load_upstream", return_value=(Flow, SimpleNamespace, None, None, None)):
                    with self.assertRaises(SubscriptionInteractionRequired) as caught:
                        login_subscription_callback(LINE, URL)
                text = str(caught.exception)
                for value in (message, detail, "双重验证", f"HTTP {status}"):
                    self.assertIn(value, text)
                for value in ("private-", STATE, "oaiapp_", LINE.split("----")[-1]):
                    self.assertNotIn(value, text)

    def test_sentinel_failure_reports_verification_stage_without_provider_message(self):
        class Flow(SimulatedFlow):
            def __init__(self, *args, **kwargs):
                super().__init__()

            def _codex_drive_login_from_log_in(self):
                self.get_sentinel_token("fixture-device")

            def get_sentinel_token(self, device_id):
                raise RuntimeError("private-provider-message")

        with patch("subscription_login._load_upstream", return_value=(Flow, SimpleNamespace, None, None, None)):
            with self.assertRaisesRegex(SubscriptionInteractionRequired, "获取 OpenAI 登录验证失败") as caught:
                login_subscription_callback(LINE, URL)
        self.assertNotIn("private-provider-message", str(caught.exception))

    def test_rate_limit_stops_before_credentials(self):
        flow = SimulatedFlow(first_status=429)
        with self.assertRaisesRegex(SubscriptionRateLimited, "发起授权，HTTP 429"):
            self.run_login(flow)
        self.assertEqual(flow.calls, [("GET", URL)])

    def test_accepts_new_and_legacy_display_names(self):
        self.assertEqual(validate_authorize_url(URL), STATE)
        legacy = URL.replace("agent_name_hint=" + quote_plus("星链AI"), "agent_name_hint=sub2api")
        self.assertNotEqual(legacy, URL)
        self.assertEqual(validate_authorize_url(legacy), STATE)

    def test_rejects_different_origin_and_callback_state(self):
        with self.assertRaises(ValueError):
            validate_authorize_url(URL.replace("auth.openai.com", "auth.openai.com.other.example"))
        with self.assertRaises(ValueError):
            validate_authorize_url(URL.replace("agent_name_hint=" + quote_plus("星链AI"), "agent_name_hint=Pi"))
        with self.assertRaises(ValueError):
            validate_authorize_url(URL + "&agent_name_hint=sub2api")
        with self.assertRaises(ValueError):
            subscription_callback_url(CALLBACK, "different-state")
        with self.assertRaises(ValueError):
            subscription_callback_url(CALLBACK.removesuffix("&client_id=oaiapp_test"), STATE)


class SubscriptionClient(FakeClient):
    def __init__(self):
        super().__init__()
        self.submissions = []
        self.starts = []

    async def start_subscription_login(self, proxy_id):
        self.starts.append(proxy_id)
        return "private-session-id", URL

    async def finish_subscription_login(self, session_id, callback, email, group_ids):
        self.submissions.append((session_id, callback, email, group_ids))
        account = {"id": 1, "name": email, "status": "active", "schedulable": True,
                   "credentials": {"auth_mode": "chatgpt_subscription"},
                   "credentials_status": {"has_access_token": True, "has_refresh_token": True}}
        self.records[email.casefold()] = account
        return account


class SubscriptionLoginJobs(unittest.IsolatedAsyncioTestCase):
    def no_codex_login(self, *args, **kwargs):
        self.fail("Codex login must not be called")

    async def test_automatic_login_creates_subscription_without_saving_inputs(self):
        client, store = SubscriptionClient(), FakeStore()

        def login(line, url, *, proxy):
            self.assertEqual((line, url), (LINE, URL))
            self.assertIsNotNone(proxy)
            return CALLBACK

        manager = JobManager(client, store=store, login=self.no_codex_login, subscription_login=login)
        try:
            job = await manager.import_credentials(LINE, [23], profile_account_id=999, auth_mode="chatgpt_subscription", subscription_consent=True)
            await wait_for_operation(manager.get_job(job["id"]))
            self.assertEqual(client.submissions, [("private-session-id", CALLBACK, "test@example.com", [23])])
            self.assertEqual(manager.get_job(job["id"]).state, "monitoring")
            self.assertEqual(client.applied, [])
            for secret in ("private-password", "JBSWY3DPEHPK3PXP", "private-code", "private-session-id"):
                self.assertNotIn(secret, json.dumps(await store.load()))
                self.assertNotIn(secret, json.dumps(manager.list_jobs()))
        finally:
            await manager.close()

    async def test_subscription_requires_explicit_consent_and_keeps_failed_grant_private(self):
        client, store = SubscriptionClient(), FakeStore()

        def login(*args, **kwargs):
            return _login(SimulatedFlow("/sign-in-with-chatgpt/consent?secret=hidden-grant"), URL)

        app = create_app(client, store=store, login=self.no_codex_login, subscription_login=login)
        manager = app.state.manager
        try:
            async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://localhost") as http:
                page = await http.get("/")
                csrf = re.search(r'name="csrf-token" content="([^"]+)"', page.text).group(1)
                headers = {"X-CSRF-Token": csrf}
                body = {"account_line": LINE, "auth_mode": "chatgpt_subscription", "group_ids": [23]}
                for confirmation, status in (({}, 400), ({"subscription_consent": False}, 400),
                                             ({"subscription_consent": "true"}, 422)):
                    denied = await http.post("/api/import/account", headers=headers, json={**body, **confirmation})
                    self.assertEqual(denied.status_code, status)
                    self.assertFalse(client.starts)
                result = await http.post("/api/import/account", headers=headers, json={
                    **body, "subscription_consent": True,
                })
                self.assertEqual(result.status_code, 202, result.text)
                job_id = result.json()["id"]
                await wait_for_operation(manager.get_job(job_id))
                self.assertEqual(manager.get_job(job_id).state, "attention")
                jobs = (await http.get("/api/jobs")).text
                self.assertIn("星链AI面板", jobs)
                for output in (jobs, json.dumps(await store.load(), ensure_ascii=False)):
                    self.assertIn("同意应用使用", output)
                    for secret in (STATE, "hidden-grant", "private-password", "private-session-id", "https://auth.openai.com"):
                        self.assertNotIn(secret, output)
                self.assertFalse(client.submissions)
        finally:
            await manager.close()

    async def test_admin_client_exchanges_only_on_sub2api_with_expected_email(self):
        requests = []

        def respond(request):
            requests.append((request.url.path, json.loads(request.content)))
            data = ({"auth_url": URL, "session_id": "fixture-session"} if len(requests) == 1 else
                    {"id": 4, "credentials": {"auth_mode": "chatgpt_subscription"}})
            return httpx.Response(200, json={"code": 0, "data": data})

        client = Sub2APIClient("https://example.test", "fixture-key", httpx.MockTransport(respond))
        try:
            self.assertEqual(await client.start_subscription_login(11), ("fixture-session", URL))
            self.assertEqual((await client.finish_subscription_login("fixture-session", CALLBACK, "test@example.com", [9]))["id"], 4)
        finally:
            await client.close()
        self.assertEqual(requests, [
            ("/api/v1/admin/openai/chatgpt-subscription/generate-auth-url", {"proxy_id": 11}),
            ("/api/v1/admin/openai/chatgpt-subscription/accounts", {"session_id": "fixture-session", "callback_url": CALLBACK,
                "expected_email": "test@example.com", "name": "test@example.com", "group_ids": [9]}),
        ])

    async def test_expired_automatic_callback_is_not_exchanged(self):
        client = SubscriptionClient()

        def login(*args, **kwargs):
            return CALLBACK

        manager = JobManager(client, store=FakeStore(), subscription_login=login)
        try:
            with patch("job_manager.SUBSCRIPTION_AUTH_TTL", timedelta(seconds=-1)):
                job = await manager.import_credentials(LINE, auth_mode="chatgpt_subscription", subscription_consent=True)
                await wait_for_operation(manager.get_job(job["id"]))
            self.assertEqual(manager.get_job(job["id"]).state, "failed")
            self.assertFalse(client.submissions)
        finally:
            await manager.close()

    async def test_callback_validation_and_server_submission_failures_are_distinct(self):
        for callback, expected in ((CALLBACK.replace(STATE, "other"), "回调校验未通过"), (CALLBACK, "提交回调并创建账号未获后端确认（HTTP 403）")):
            with self.subTest(expected=expected):
                client = SubscriptionClient()
                client.finish_subscription_login = AsyncMock(side_effect=AdminAPIError("private-code", status_code=403))
                manager = JobManager(client, store=FakeStore(), subscription_login=lambda *args, **kwargs: callback)
                try:
                    job = await manager.import_credentials(LINE, auth_mode="chatgpt_subscription", subscription_consent=True)
                    await wait_for_operation(manager.get_job(job["id"]))
                    result = manager.get_job(job["id"])
                    self.assertEqual(result.state, "failed")
                    self.assertIn(expected, result.message)
                    self.assertNotIn("private-code", result.message)
                    self.assertEqual(client.finish_subscription_login.await_count, int(callback == CALLBACK))
                finally:
                    await manager.close()
