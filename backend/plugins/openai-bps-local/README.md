# Sub2API BPS 传输插件

`local.sub2api.openai-bps-local` 0.2.7 将已绑定 OpenAI OAuth 账号的 Responses 请求发送到 ChatGPT Excel / Basispoints。协议行为参考 [cpr-plugin-bps v0.2.5](https://github.com/LanQin996/cpr-plugin-bps/tree/e66faa44f503164044e31385ad5e712f8e1083e2)，Go 实现沿用项目中已有的 bps-local 移植。Sub2API 负责账号调度、密钥权限、令牌刷新与用量统计。

## 安装与使用

1. 使用宿主已信任的 Ed25519 发布者签名构建 `.s2plugin`。若使用新发布者，在宿主的 `plugins.trusted_publishers` 下配置其 key ID 和 Base64 原始公钥。
2. 在管理后台的插件管理上传安装包，选择上游传输并保存。默认 WebSocket，也支持 HTTP SSE，默认使用所选账号的代理。
3. 在「绑定账号」中勾选需要接入的 OpenAI OAuth 账号，再启用插件。宿主同时只启用一个 OpenAI OAuth 出站传输插件。
4. 通过原有 Sub2API 地址和 Key 请求 `/v1/responses`。BPS 是否接受凭据、账号是否具有所选模型权限，由实际响应决定。

客户端示例请求体：

```json
{"model":"gpt-6.2-sol","input":"只回复 OK","reasoning":{"effort":"max"},"stream":true}
```

## 手动账号预热

安装本分支的 Sub2API 后端和管理前端，上传签名插件并启用。打开插件配置中的「账号预热」，加载已绑定账号，勾选需要预热的账号，填写有权使用的模型 ID 和每账号请求数，再点击「开始预热」。默认每账号一次，可选 1–100 次。旧宿主仍可使用原有传输功能。

每次会消耗账号额度，消息固定为 `hi`，推理强度为 `low`。只有所选账号返回 `completed` 才计数。配置页依次发送请求，间隔 3 秒，显示每个账号完成数。某个账号失败即停止该账号，之后处理其他选中账号。点击「停止后续请求」会等当前请求结束；关闭配置页也会停止后续请求。每次运行的进度仅在当前页面保留。

## 支持范围

- 两种上游传输共用宿主为当前请求提供的 Bearer Token 和 ChatGPT 账号 ID。`stream:false` 返回最终 Responses JSON，流式请求返回 SSE。
- `gpt-6.2-astra` 和 `gpt-6.2-sol` 接受 `low`、`medium`、`high`、`xhigh`、`max`，默认 `medium`。显式传入 `ultra` 或其他别名会收到 400。
- 支持 function/custom/namespace 工具、`parallel_tool_calls`、默认文本 `web_search`、结构化输出以及 HTTPS 和内联图片输入。工具调用交由客户端执行。网页搜索的过滤条件或其他无法表达的选项会在转发前报错。
- 消息中的 PNG、JPEG、GIF、WebP 内联图片通过当前账号和代理上传到 Responses 地址同目录下的 `attachments` 接口。同一请求中的相同图片只上传一次。工具结果截图保留内联格式。单图上限 20 MiB，每个请求的内联图片合计上限 32 MiB。
- 两种传输均在收到有效输出后开始返回 SSE。首个数据事件为 `error` 或 `response.failed` 时返回 HTTP 502；输出开始后的失败通过流中的终止事件返回。
- 每轮提供完整历史。回放按宿主 Key ID、账号、当前凭据和会话隔离；没有稳定会话标识时使用 `prompt_cache_key` 或首项历史区分。插件重启后可从完整调用与结果重建。仅传 `previous_response_id` 不受支持。
- 宿主在本分支新增可选的私有 RPC Key ID 元数据。旧宿主没有提供该元数据时，插件使用每次请求独立的缓存，需提供完整工具历史。
- 本版适配宿主 OAuth 模式。独立 Excel 登录、CPR 的管理页账号探测和 CPR 插件商店不在本插件内。Sub2API 插件页的「校验配置」仅检查配置。

## 构建与验证

在本目录运行：

```sh
go test -race ./...
TARGETS=linux-amd64,linux-arm64,darwin-arm64 SIGNING_KEY=/path/to/ed25519.pem KEY_ID=local-bps-transport ./build.sh
```

产物为 `dist/openai-bps-local-0.2.7.s2plugin`。`SIGNING_KEY` 支持 PKCS#8 Ed25519 私钥。包内附有 CPR 的 MIT 许可证及 [bps-local 的许可与归属说明](ui/licenses/bps-local.txt)。

在 `backend` 目录可以通过 `SUB2API_BPS_TEST_PACKAGE` 指定含本机架构的安装包，`SUB2API_BPS_TEST_PUBLIC_KEY` 指定发布者 `local-bps-transport` 的公钥，再执行 `go test ./internal/service -run '^TestBPSPackageRuntime$'`，验证安装、签名、真实插件进程握手、配置和本地拒绝路径。协议测试使用模拟上游。
