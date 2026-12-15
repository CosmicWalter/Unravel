# Unravel

[简体中文](README.zh-CN.md) · [Downloads](https://github.com/CosmicWalter/Unravel/releases/latest) · [MIT](LICENSE)

A self-hosted investigation inbox for one developer. Bring a mention, ticket, email or forwarded message into a persistent OpenCode session. Review the evidence, ask follow-up questions and copy a suggested reply. Unravel never posts a reply to the original channel.

The Go binary embeds the Chinese-language React workbench and uses SQLite. One investigation runs at a time. The model lives behind a separately managed OpenAI-compatible endpoint such as [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI).

## Try the demo

Unpack the archive for your OS and CPU. From the extracted directory run

```sh
./unravel -demo
```

Visit [localhost](http://127.0.0.1:8765) and sign in with `demo`. The examples use a simulated engine and a separate data directory. Create an issue, add evidence and inspect the run history. No external accounts are required. On macOS, `sh deploy/install.sh` optionally installs the binary into `~/.local/bin`. The managed two-account deployment targets Linux.

## Deploy on Linux

1. Download the appropriate archive and compare `sha256sum unravel-linux-arm64.tar.gz` (or the amd64 equivalent) against `SHA256SUMS`. Extract it and change into its directory.
2. Install systemd, OpenSSL, a working CA bundle and [OpenCode](https://github.com/anomalyco/opencode) with the **v2** server API. The tested engine is v2.5.1. Use a standalone executable at `/srv/unravel/bin/opencode` or on root's PATH outside home directories. For repository access install Git or Subversion. For DingTalk install the official [dws CLI](https://github.com/DingTalk-Real-AI/dingtalk-workspace-cli) and its required runtime files where the service account can use them.
3. Set the hostname to the private DNS name or IPv4 address you will actually use. Restrict TCP 8765 to trusted clients before starting the service.

```sh
sudo env UNRAVEL_HOST=localhost sh deploy/install.sh
sudo systemctl status unravel unravel-agent
sudo openssl x509 -in /srv/unravel/state/https.crt -noout -fingerprint -sha256
```

The installer generates a self-signed certificate and three independent secrets. Verify its fingerprint out of band or install your own certificate and key. Sign in at `https://<host>:8765` with **UNRAVEL_PASSWORD** in the root-only `/srv/unravel/secrets/app.env`. To change the installation path set `UNRAVEL_ROOT` consistently. Upgrades retain private settings and the existing certificate.

## Connect a project

- **Model** — In 系统设置 → 模型服务, set the API base ending in `/v1`, a tool-capable model ID and a dedicated key. The check queries the provider and model list. Validate inference with a manual issue. Work stays queued until a model is configured.
- **Source** — In 代码项目, set comma-separated routing keywords, optional rules and notes. The first project is the fallback. Use a read-only HTTP(S) Git branch or SVN revision. Select 保存并同步 to refresh an export. Each completed run records its revision. Refresh again to analyze a newer checkout.
- **Channels** — Scan the DingTalk QR for personal mentions and hosted mail. Mail checks inbox subjects and senders against a keyword list every two minutes. Small UTF-8 text attachments are supported. Jira polls selected project keys with a read-only account and recognizes assignments, username mentions and new comments on tracked issues. For WeChat, scan the separate ClawBot QR, enable it, send a private test message, verify and save your sender ID, then forward a single text message.
- **Routing** — Incremental polling starts on first enable. Import the last seven days manually for Jira, mail or mentions. Stable IDs suppress repeats. One explicit ticket key, a mail thread or a quoted message can reopen the existing issue. Same-project issues can also be merged.
- **Devices** — Register a fixed GET endpoint with an optional `{target}` query value, or a pinned SSH host with a read-only SFTP account and an absolute log path. Supply a verified SHA256 host fingerprint. Select the device in the issue to collect evidence. HTTP redirects are disabled. Log collection reads the last 256 KiB and keeps up to 60 matching lines.

### Context for DingTalk mentions

To include earlier text, **quote the original message and mention the recipient in the reply**, or mention them inside the same topic. Unravel reads one explicit quote and up to 20 recent replies per check, scoped to that conversation and topic. It never searches nearby group messages or follows a chain of quotes. A standalone mention has no additional context.

New evidence on an unarchived issue continues its existing session with the configured model. The workbench shows the lookup result under the mention. Click **补查上下文** to check an older mention or retry after a permission error. Duplicate evidence does not trigger another run. Drafts stay in the workbench.

### Mail hosted outside DingTalk

If DingTalk reports that third-party mailboxes are unsupported, enter the original mail provider's IMAP hostname under 消息渠道 → 邮件. Enable IMAP with your provider and enter a dedicated app password in the private workbench. Leave the host blank to use DingTalk-hosted mail. The two connectors never share credentials.

The IMAP client verifies TLS on port 993, opens INBOX with EXAMINE, and fetches only matching messages with BODY.PEEK. This preserves unread flags. The first sync starts when the connection is configured. The import button can fetch seven days of history. Messages larger than 4 MiB contribute their subject only. Text attachments are limited to 1 MiB each. Use app credentials that support IMAP login. Browser single sign-on is not supported.

## Operational boundaries

Use a private network and a trusted model provider. Messages, selected logs, project notes and source excerpts can reach that provider. Pattern-based filtering cannot guarantee removal of secrets. Use separate read-only accounts and export only projects approved for this purpose. Do not put credentials into URLs, project notes or messages.

The Linux units run the app and OpenCode under different accounts. The engine sees a read-only source mount and exposes only read, glob and grep. It cannot access application state or device credentials. All projects share one host and engine. This is a single-user design without tenant isolation. The server and model relay listen on loopback ports 8766 and 8767. Keep them private.

Back up the private state, agent data, secrets and exports together while both services are stopped. Credentials are stored locally in restricted files without application-level encryption. Use disk encryption when appropriate. Sessions and exports are retained locally. Updating a repository URL or branch creates a separate export. Remove obsolete exports during maintenance.

Third-party account permissions and CLI response shapes vary. Confirm each connector with a test event before depending on it.

## WeChat group conversations

The current iLink adapter has no message type for a merged conversation card. It only accepts the bound owner's private messages. It does not monitor groups or authenticate original speaker identities.

- Paste the relevant lines into one private message to ClawBot, or use 导入群聊 in the inbox. The import form lets you review text, combine up to six screenshots at a time and append to an existing issue.
- For screenshot recognition, install Tesseract with Simplified Chinese and English data. On Debian or Ubuntu, use `sudo apt install tesseract-ocr tesseract-ocr-chi-sim tesseract-ocr-eng`. The server processes JPEG or PNG images up to 8 MiB and 16 megapixels each in memory. Review names, times, identifiers and sensitive data before submission.
- Automatic OCR of owner-sent images is an opt-in setting under WeChat. Enabling it sends recognized text directly into the investigation queue. Separate messages can create separate issues.
- On macOS 14+ with Command Line Tools installed, run `sh mac/build.sh` and open `release/Unravel Chat.app`. Use Control + Shift + Command + 4 to capture an area, click 粘贴追加 to append it, then 复制全文 to copy the reviewed text. Multiple selected images are sorted by file name. The helper uses Apple Vision locally and does not monitor the clipboard or send messages.

## Build and test

Use Go as specified in [go.mod](go.mod), Node.js 22+, npm and Python 3. Build the frontend before Go so the embedded files exist.

```sh
npm ci --prefix web
npm run build --prefix web
go test ./...
go build -o unravel .
python3 scripts/release.py
```

The release script runs tests and vet, then creates Linux ARM64, Linux AMD64 and macOS ARM64 archives, dependency notices and SHA-256 checksums under `release/`. The Go interfaces are `Connector`, `AgentEngine` and `DiagnosticProvider`. OpenCode, dws and the model proxy are installed separately.
