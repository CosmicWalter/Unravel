# Unravel

[English](README.md) · [下载安装包](https://github.com/CosmicWalter/Unravel/releases/latest) · [MIT 许可证](LICENSE)

个人自托管的 AI 排查工作台。把群聊点名、工单、邮件和微信转发放进同一个收件箱。每个问题保留独立的 OpenCode 会话、源码版本和执行记录。可以补充线索、停止、重试、合并问题，或复制回复草稿。系统不会向外部渠道发送回复。

Go 单文件内嵌 React 界面，SQLite 保存消息、任务和同步游标。每次只跑一个任务。远端模型通过独立的 [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) 或兼容接口调用。

## 快速体验

解压对应平台的安装包，在解压目录中运行

```sh
./unravel -demo
```

打开 [本地工作台](http://127.0.0.1:8765)，密码为 `demo`。演示模式使用独立目录和模拟引擎。可以新建问题、追加线索，再查看报告、证据和执行记录。macOS 用户可执行 `sh deploy/install.sh` 安装到 `~/.local/bin`。双账号常驻部署适用于 Linux。

## Linux 常驻部署

1. 对照发布页的 `SHA256SUMS` 校验下载包。解压后进入对应目录。
2. 准备 systemd、OpenSSL、CA 证书和支持 v2 服务端接口的 [OpenCode](https://github.com/anomalyco/opencode)，已测试 v2.5.1。将可执行文件放在 `/srv/unravel/bin/opencode` 或 root 的系统 PATH 下，避免使用个人主目录。按需安装 Git、Subversion 和[钉钉官方 dws](https://github.com/DingTalk-Real-AI/dingtalk-workspace-cli)，确保服务账号可以读取配套运行文件。
3. 在防火墙中将 8765 端口限制为受信客户端。把以下 `localhost` 替换为实际访问的内网域名或 IPv4 地址。

```sh
sudo env UNRAVEL_HOST=localhost sh deploy/install.sh
sudo systemctl status unravel unravel-agent
sudo openssl x509 -in /srv/unravel/state/https.crt -noout -fingerprint -sha256
```

安装脚本创建独立的服务账号、随机密码和自签证书。通过可信渠道核对证书指纹或替换为自己的证书。访问 `https://主机:8765`，初始密码见仅 root 可读的 `/srv/unravel/secrets/app.env` 中的 **UNRAVEL_PASSWORD**。可通过 `UNRAVEL_ROOT` 指定数据盘上的安装路径。升级时使用相同路径，已有密码和证书会保留。

## 接入顺序

1. **模型服务**。进入系统设置，填写以 `/v1` 结尾的接口、支持工具调用的模型 ID 和专用密钥。保存并检测会查询模型列表。新建一条手动问题才能验证实际推理。模型未配置时任务保留在队列。
2. **代码项目**。填写匹配关键词、规则及知识文档。按顺序选取首个匹配项目，无匹配时使用第一项。支持 HTTP(S) Git 分支或 SVN 版本，使用只读账号。点“保存并同步”检出源码，需要更新时再次同步。执行记录中可以核对版本。
3. **消息渠道**。钉钉扫码后分别启用个人点名和托管邮箱。邮箱每两分钟按主题或发件人关键词筛选，支持小型 UTF-8 文本附件。Jira 使用只读账号和项目代号，接收新指派、用户名点名及已跟踪问题的新评论。微信需单独扫码并启用 ClawBot，私聊发送一条测试消息，核对提示中的会话 ID 并保存，再转发单条文字。
4. **设备诊断**。配置固定 HTTP GET 地址，可在查询参数值中使用 `{target}`。也可填写 SSH 主机、经独立核对的 SHA256 指纹、只读 SFTP 账户和绝对日志路径。只在问题内手选设备后采集。HTTP 禁止重定向，日志只读末尾 256 KiB，最多保留 60 行匹配内容。

首次启用从当前时间开始增量接收。钉钉点名、邮件和 Jira 可手动导入近 7 天。相同事件按来源标识去重，明确工单号、邮件线程或引用可续接原会话。同项目内也可以手动合并问题。渠道权限和返回字段可能随账号或工具变化，请用测试消息逐项验收。

### 微信群聊记录

当前 iLink 消息接口没有可直接导入的合并聊天记录卡片。机器人只处理已绑定本人发来的私聊，不监听微信群，也不验证原群成员的身份。

- **聊天文字**。把多段内容作为一条私聊发送给 ClawBot。保留相关的时间、说话人和工单号。
- **多张截图**。在工作台选择“导入群聊”，粘贴聊天文字，或选择最多 6 张 PNG、JPEG 截图，每张最多 8 MiB、1600 万像素。核对识别结果后一次提交，可指定现有问题续聊。提交前不会创建排查任务。
- **直接发截图**。在“系统设置 → 消息渠道 → 微信”单独开启截图识别。此后发给机器人的图片会在服务器上识别，文字自动交给模型。分开发送可能分别建单。合并多张截图请使用工作台。

服务端截图识别依赖 Tesseract 及简体中文、英文语言包。Debian 或 Ubuntu 可执行 `sudo apt install tesseract-ocr tesseract-ocr-chi-sim tesseract-ocr-eng`。应用不保存截图原图。识别可能有误，请核对代码、姓名及时间，避免发送无关的敏感信息。

**Mac 离线工具**。macOS 14 及以上版本安装开发者命令行工具后，可运行 `sh mac/build.sh` 生成 `release/Unravel Chat.app`。用 Control + Shift + Command + 4 截图，点“粘贴追加”，或者选择多张图片按文件名排序合并。确认内容后点“复制全文”，自行粘贴到 ClawBot 私聊或工作台。工具使用系统自带的 Vision 识别，不联网、不监控剪贴板。

### 第三方邮箱

钉钉提示不支持三方邮箱时，请在原邮件服务商处启用 IMAP，申请专用的客户端授权码。在“消息渠道 → 邮件”中填写邮箱地址、IMAP 服务器域名、授权码和匹配规则，点击“保存并同步”。钉钉托管邮箱请留空 IMAP 服务器和授权码。两种方式不共用凭据。

IMAP 使用 TLS 端口 993，验证服务端证书。通过 EXAMINE 只读打开收件箱，先按主题和发件人筛选，再用 BODY.PEEK 读取命中邮件，保留未读状态。首次配置完成后从当前时间同步，可手动导入近 7 天。超过 4 MiB 的邮件只记录主题，单个文本附件上限 1 MiB。仅支持允许 IMAP 账号登录的邮箱。

## 数据边界

仅建议在受信内网单人使用。问题正文、选中的日志、知识文档和相关源码片段会发往配置的模型服务。自动脱敏无法识别全部敏感数据，接入前请确认有权向模型服务提供对应材料。使用专用只读账号，凭据放入独立字段，避免写入 URL、文档或消息。

Linux 服务使用两个低权限账户。OpenCode 通过只读挂载访问源码，仅开放 read、glob 和 grep。应用状态与设备凭据对 Agent 不可见。多个项目共用同一引擎，项目之间没有独立的系统沙箱。OpenCode 和本地模型转发服务分别监听回环端口 8766 和 8767。

本机凭据以受限文件保存，应用层未加密。建议使用加密磁盘。备份时先停止两个服务，一并备份状态、会话、密钥及源码目录。切换仓库地址或分支会使用独立的源码目录，旧副本可在维护时清理。

## 源码构建

使用 [go.mod](go.mod) 指定的 Go 版本、Node.js 22 以上版本、npm 和 Python 3。先构建前端再编译 Go。

```sh
npm ci --prefix web
npm run build --prefix web
go test ./...
go build -o unravel .
python3 scripts/release.py
```

发布脚本运行测试和静态检查，在 `release/` 生成 Linux ARM64、Linux AMD64、macOS ARM64 安装包及校验文件。安装包包含第三方许可声明。OpenCode、dws 和模型代理独立安装。扩展接口为 `Connector`、`AgentEngine`、`DiagnosticProvider`。
