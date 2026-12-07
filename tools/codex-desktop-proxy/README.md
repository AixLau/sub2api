# Codex Windows 桌面代理

在星链 AI 的「API Keys → 使用密钥 → Codex → Windows」点击「复制安装指令」，把这一句话发给 Windows 上的 Codex。指令带有安装包地址、SHA-256 和十分钟内单次有效的安装码。Codex 下载并核对安装包，通过标准输入把安装码交给 `AixLauCodexDesktopSetup.exe install`，再运行 `status`。安装器用安装码换取设备授权，注册登录自启并配置 Windows 的「使用设置脚本」。完全退出 Codex 后，从原来的官方图标打开。

安装需要 Windows x64。已有内测版的用户先用内测包里的 `Uninstall.cmd` 卸载。已有手动代理或其他 PAC 的用户先确认如何处理代理冲突。安装器只修改当前用户的 PAC 配置，卸载时恢复安装前的设置。代理仅匹配指定的 Codex 服务域名和 `github.com`。`api.github.com` 和模型网关 `aixlau.me` 直连。遵循 Windows 系统代理的其他应用访问这些域名时也使用同一套分流。

`Status.cmd` 查看后台状态，`Uninstall.cmd` 卸载本机程序。另可从站内「使用密钥」撤销设备授权。设备闲置超过 90 天后需要重新授权。请勿把 API Key 发到聊天或写进安装命令。

## 构建与验收

```sh
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o AixLauCodexDesktopSetup.exe .
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags=-H=windowsgui -o AixLauCodexForwarder.exe .
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o aixlau-codex-desktop-relay .
```

通过 `RUNNER_TEMP` 指定一个临时目录，再运行 `bash tools/codex-desktop-proxy/release.sh`。脚本生成 Windows x64 安装包、Linux x64 中继包及 SHA-256 校验清单。后台程序日志为 `%LOCALAPPDATA%\AixLau\CodexDesktopProxy\proxy.log`。

1. 从选中的测试 Key 复制一句安装指令到 Windows Codex，完成安装后重启 Windows。登录后用原图标打开 Codex，确认后台自启和 PAC 已生效。
2. 对照客户端与中继日志，确认官方初始化请求的 HTTP 状态，查看顶部导航、侧栏和设置页是否显示简体中文。`CONNECT 200` 表示隧道建立。
3. 发一条流式消息，按时间和请求 ID 核对模型经原站点直连成功。
4. 撤销设备并确认新隧道返回 `407`，再验证卸载能恢复原代理配置。

## 222 上线

- `squid.conf` 记录原内测 Squid 的白名单。正式入口使用 `proxy.aixlau.me:3131`，以独立 stunnel 服务连接本机 `127.0.0.1:3132` 的中继。参考目录中的两个 systemd unit 和 `stunnel.conf.example`。证书按现有 `proxy.aixlau.me` 续期流程更新，新 TLS 服务也要加载续期后的证书。
- 两个 Sub2API 实例与 222 中继使用同一个随机 `DESKTOP_PROXY_EDGE_SECRET`。通过受限的环境文件分发。中继通过 222 上现有的本机 `127.0.0.1:8080` 查授权。公网反代应拒绝 `/api/v1/desktop-proxy/authorize`，本机调用不经公网反代。首次启用前为共享 Redis 配置持久化 AOF，并验证持久卷、故障恢复和回退。设备撤销与封禁依赖这份状态，恢复旧快照后先关闭中继，确认授权数据再重开。
- 实机通过后配置 `DESKTOP_PROXY_DOWNLOAD_URL` 和 `DESKTOP_PROXY_DOWNLOAD_SHA256`，才在用户的「使用密钥」页面展示下载入口。下线时清空下载地址和摘要并停止正式 TLS 服务。测试入口和测试账号在确认没有使用者后撤回。
- 生产限制为每账号 3 台设备、12 条并发隧道（单设备 8 条）、每分钟 20 条、每日 128 条。每条隧道上限 8 MiB 和 10 分钟。授权每次查设备、用户和原 Key 状态。代理只允许白名单主机的 443 TLS 连接，并核对 TLS 客户端的服务器名。出口使用已解析并校验的公网地址。
- 管理员可通过 `/api/v1/admin/desktop-proxy/users/{user_id}/devices` 查看设备，`DELETE /api/v1/admin/desktop-proxy/users/{user_id}/devices/{device_id}` 撤销单台设备，`PUT /api/v1/admin/desktop-proxy/users/{user_id}/block` 撤销全部且阻止新增，`DELETE` 同一 `/block` 路径解除封禁。已建立的隧道最晚在寿命上限内结束。
