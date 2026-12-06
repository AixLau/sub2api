# Codex 桌面代理

在星链 AI 的「API Keys → 使用密钥 → Codex」点击「复制安装指令」，把这一句话发给当前电脑上的 Codex。Codex 检测本机系统，下载和校验对应安装包，再通过标准输入提交同一个十分钟内单次有效的安装码。安装器绑定设备、注册登录自启并配置系统 PAC。完全退出 Codex 后，从原来的官方图标重新打开。

- Windows 支持 x64。已有内测版先用内测包里的 `Uninstall.cmd` 卸载。正式版使用 `Status.cmd` 和 `Uninstall.cmd` 查看状态或卸载。
- macOS 安装包面向 macOS 14 及以上的 Apple 芯片和 Intel 设备。使用 LaunchAgent 登录自启，设备凭据保存在登录钥匙串。安装器配置当前主要网络服务，macOS 可能弹出系统授权对话框。更换到另一项网络服务后，可通过 `status` 查看 PAC 是否在当前服务生效。
- Mac 卸载使用 `"$HOME/Library/Application Support/AixLau/CodexDesktopProxy/AixLauCodexDesktopSetup" uninstall`，恢复由安装器修改的 PAC。已有活动代理的设备先处理现有代理设置，再运行安装。

系统 PAC 将指定的 Codex 服务域名和 `github.com` 送到本地转发器，222 仅接受这些主机的 `443` 隧道。`api.github.com` 等 GitHub 子域名和模型网关 `aixlau.me` 走直连。其他遵循系统 PAC 的应用也使用同一套分流。设备可在站内撤销，闲置超过 90 天后需要重新授权。

## 构建与验收

```sh
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o AixLauCodexDesktopSetup.exe .
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags=-H=windowsgui -o AixLauCodexForwarder.exe .
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o aixlau-codex-desktop-relay .

# 在装有 macOS SDK 的 Mac 上运行。
export CGO_CFLAGS="-mmacosx-version-min=14.0"
export CGO_LDFLAGS="-mmacosx-version-min=14.0"
CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 go build -trimpath -o AixLauCodexDesktopSetup-arm64 .
CGO_ENABLED=1 GOOS=darwin GOARCH=amd64 go build -trimpath -o AixLauCodexDesktopSetup-amd64 .
xcrun lipo -create AixLauCodexDesktopSetup-arm64 AixLauCodexDesktopSetup-amd64 -output AixLauCodexDesktopSetup
```

Windows 安装包包含两个 `.exe`、两个 `.cmd` 和本文档。Mac 安装包包含经 Apple 公证并贴票的通用 `.app` 和本文档。后台日志可通过各平台的 `status` 命令定位。

## macOS 签名与公证发布

`.github/workflows/codex-desktop-proxy-release.yml` 只允许从 `main` 手动触发。工作流构建 Apple 芯片和 Intel 通用包，以 Developer ID 签名并启用 Hardened Runtime，再用 `notarytool` 公证。公证通过后把票据贴到 `.app`，重新打包、计算 SHA-256，并发布包含 Mac、Windows 和 222 中继包的版本。

在 GitHub Actions Secrets 配置以下条目。P12 和 `.p8` 都要先做 Base64 编码。私钥和密码仅保存在 Actions Secrets，不提交到代码库。

- `APPLE_DEVELOPER_ID_P12_BASE64` 和 `APPLE_DEVELOPER_ID_P12_PASSWORD`
- `APPLE_DEVELOPER_ID_APPLICATION`，完整的 Developer ID Application 身份名称
- `APPLE_NOTARY_KEY_BASE64`，App Store Connect Team API `.p8` 私钥。个人 API Key 不支持 notaryTool
- `APPLE_NOTARY_KEY_ID` 和 `APPLE_NOTARY_ISSUER_ID`

准备好签名凭据后，从 `main` 手动运行该工作流，输入新的 `codex-desktop-YYYYMMDD.N` 版本标签。流水线通过签名、公证、贴票和完整性检查后才会公开发行版。

在 9929 和 222 配置同一发行版的 Windows 与 Mac ZIP 下载地址及 SHA-256，并部署两个应用实例与 222 中继后，Codex 页面会生成一条按本机系统选择安装包的指令。

1. 分别在 Windows 和 Mac 上把由同一站内入口生成的指令发给 Codex。完成安装后重启设备，登录后用原图标打开 Codex，确认后台自启和 PAC 生效。
2. 对照客户端与中继日志，确认官方初始化请求的 HTTP 状态，查看顶部导航、侧栏和设置页是否显示简体中文。`CONNECT 200` 表示隧道建立。
3. 发一条流式消息，按时间和请求 ID 核对模型经原站点直连成功。
4. 撤销设备并确认新隧道返回 `407`，再验证卸载能恢复原代理配置。

## 222 上线

- `squid.conf` 记录原内测 Squid 的白名单。正式入口使用 `proxy.aixlau.me:3131`，以独立 stunnel 服务连接本机 `127.0.0.1:3132` 的中继。参考目录中的两个 systemd unit 和 `stunnel.conf.example`。证书按现有 `proxy.aixlau.me` 续期流程更新，新 TLS 服务也要加载续期后的证书。
- 两个 Sub2API 实例与 222 中继使用同一个随机 `DESKTOP_PROXY_EDGE_SECRET`。通过受限的环境文件分发。中继通过 222 上现有的本机 `127.0.0.1:8080` 查授权。公网反代应拒绝 `/api/v1/desktop-proxy/authorize`，本机调用不经公网反代。首次启用前为共享 Redis 配置持久化 AOF，并验证持久卷、故障恢复和回退。设备撤销与封禁依赖这份状态，恢复旧快照后先关闭中继，确认授权数据再重开。
- 实机通过后分别配置 Windows 的 `DESKTOP_PROXY_DOWNLOAD_URL`、`DESKTOP_PROXY_DOWNLOAD_SHA256` 与 Mac 的 `DESKTOP_PROXY_MAC_DOWNLOAD_URL`、`DESKTOP_PROXY_MAC_DOWNLOAD_SHA256`。用户的安装指令包含已配置的平台。下线时清空下载地址和摘要并停止正式 TLS 服务。测试入口和测试账号在确认没有使用者后撤回。
- 生产限制为每账号 3 台设备、12 条并发隧道（单设备 8 条）、每分钟 20 条、每日 128 条。每条隧道上限 8 MiB 和 10 分钟。授权每次查设备、用户和原 Key 状态。代理只允许白名单主机的 443 TLS 连接，并核对 TLS 客户端的服务器名。出口使用已解析并校验的公网地址。
- 管理员可通过 `/api/v1/admin/desktop-proxy/users/{user_id}/devices` 查看设备，`DELETE /api/v1/admin/desktop-proxy/users/{user_id}/devices/{device_id}` 撤销单台设备，`PUT /api/v1/admin/desktop-proxy/users/{user_id}/block` 撤销全部且阻止新增，`DELETE` 同一 `/block` 路径解除封禁。已建立的隧道最晚在寿命上限内结束。
