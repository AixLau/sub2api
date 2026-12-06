# Codex Windows 桌面代理内测

内测包使用 222 的独立 Squid 测试账号。请将压缩包解压到 Windows 本地文件夹，再双击 `Install.cmd`。安装会使用当前 `.codex/.env` 中已配置的 222 测试凭据，或在本地提示输入凭据。安装后完全退出 Codex，再从原图标打开。

程序随当前 Windows 用户登录在后台运行。Windows「使用设置脚本」指向本机 PAC，应用访问白名单域名时经 222 转发。已有的手动代理或 PAC 需要先关掉。本机转发器只监听 `127.0.0.1:47321`，代理密码由 Windows DPAPI 加密保存。`aixlau.me` 直连。其他遵循 Windows 系统代理的应用访问同一批域名也共用该分流规则。

## Windows 验收

1. 关闭 Clash 系统代理和 TUN。安装后重启 Windows 并登录，运行 `Status.cmd`，三项状态均应显示 `true`。
2. 用官方图标打开 Codex。在同一账号和版本下记录导航、侧栏和设置页是否显示简体中文。检查 `%LOCALAPPDATA%\AixLau\CodexDesktopPilot\proxy.log` 是否出现 `CONNECT ab.chatgpt.com:443: 200`，再对照桌面 NetLog 检查官方初始化请求的上游 HTTP 状态。`CONNECT 200` 只确认隧道。
3. 新建 Codex 会话并发一条消息。确认 Sub2API 收到模型流式请求，222 的 Squid 代理没有出现 `aixlau.me:443` 隧道。
4. 如需撤回，在解压目录双击 `Uninstall.cmd`。它会恢复安装前的 Windows 代理设置，并移除试用程序及当前用户自启项。

## 构建

在本目录运行 `go test ./...` 验证代理协议与目标限制。分别构建 Windows 命令行安装程序和无窗口后台程序，并将两个可执行文件、三个 `.cmd` 和本文档一起打包。

```sh
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o AixLauCodexPilot.exe .
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags=-H=windowsgui -o AixLauCodexForwarder.exe .
```

`squid.conf` 记录 222 内测入口的 Squid 目标限制。只允许带认证的 `CONNECT` 隧道访问指定官方主机的 `443` 端口，拒绝内网目的地址和其他主机。公网 TLS 入口由 222 的 stunnel 提供。内测使用单独发放的 Squid 凭据，后续正式接入需另外实现 Sub2API 设备授权、撤销与服务端额度管理。
