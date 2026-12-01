# ChatGPT 订阅 API（Sign in with ChatGPT）

sub2api 的 OpenAI 账号有两条互不替代的订阅链路：

| 账号模式 | 授权客户端 | 模型请求上游 |
| --- | --- | --- |
| Codex OAuth | 现有 Codex CLI 客户端 | `https://chatgpt.com/backend-api/codex/responses` |
| ChatGPT 订阅 API | 以 sub2api 名义注册的客户端 | `https://api.openai.com/v1/responses` |

新的账号模式由 Go 后端实现，不依赖 Pi 或 Node.js。模型请求使用 `sub2api/<版本>` 作为 `User-Agent`，不冒用 Pi、不发送 Codex 的 `originator` 或 `chatgpt-account-id`。现有 Codex 账号无需迁移。

## 启用与授权

1. 确认部署符合 [OpenAI 的接入条件](https://developers.openai.com/siwc/token-sharing-open-source)。如果作为远程托管或付费服务提供，请先走 OpenAI 指定的接入申请渠道。功能默认关闭。
2. 在部署配置中设置 `chatgpt_subscription.enabled: true`，或在服务环境中设置 `CHATGPT_SUBSCRIPTION_ENABLED=true`，重启后端。多实例部署需让各实例使用相同的数据库和 Redis；不要在仍有旧版本实例处理流量时创建此类账号。
3. 在管理面板选择 **账号管理 → 添加账号 → OpenAI → ChatGPT 订阅 API**，填写名称、分组和可选代理。点 **生成授权链接**，打开链接并在 OpenAI 完成授权。
4. 浏览器回到 `http://127.0.0.1:1455/auth/callback` 时，复制地址栏中的完整回调地址，粘贴到当前面板并确认。浏览器提示「无法连接」也可以复制地址。不要分享回调地址；它含一次性授权码。授权会话十分钟后失效。

授权码在服务端兑换，令牌不会作为兑换结果返回面板。重新授权时，OpenAI 授权链接可能包含尚未过期的 `id_token_hint`，因此也不要分享该链接。Redis 保存一次性的待授权会话和部署的稳定主机 ID；应配置持久化、访问控制和适当的 Redis/数据库备份保护。多个实例用同一个 PostgreSQL 锁和数据库条件更新来保存轮换后的刷新令牌。不要把同一份刷新凭据复制到另一套独立部署。

## 使用与限制

- 客户端继续使用 sub2api 的网关地址和网关 API Key。网关按账户分组和模型配置调度，复用现有的流式转发、兼容转换与用量计费。上游只走 Responses HTTP/SSE，即使客户端请求非流式，网关也从上游流组装普通响应。
- Responses 请求必须包含对话历史。上游不存储请求；HTTP 模式不接受 `previous_response_id`。依赖原生对话状态、Codex compact、上游 WebSocket、独立生图、嵌入或托管工具的请求不由此类账号承接。网页搜索和模型可用性仍取决于订阅和工作区策略。详见 [OpenAI 的限制说明](https://developers.openai.com/siwc/token-sharing-open-source/preview-limitations)。
- 账号支持测试连接、强制刷新、重新授权和断开。断开会先清除本地凭据，再尝试在 OpenAI 撤销；如果没有确认撤销，请在 ChatGPT 设置里断开应用。若要删除账号，建议先断开。该账号不会参与 Codex 的额度汇总、额度重置或影子账号机制。OpenAI 订阅额度到 [ChatGPT 用量设置](https://chatgpt.com/settings/usage) 查看；sub2api 本地请求用量仍可在统计页查看。
- 面板的通用账号导出不包含此类账号；在独立部署中恢复时重新授权，不要导入 Pi、Magpie 或 Codex 的令牌。
