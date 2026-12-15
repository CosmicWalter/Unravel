package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	ilink "github.com/dobest1024/go-weixin-ilink"
	"golang.org/x/net/html"
)

type Connector interface{ Run(context.Context) }
type listener func(context.Context)

func (l listener) Run(ctx context.Context) { l(ctx) }

func (s *Server) connect(parent context.Context) {
	if s.demo {
		return
	}
	s.channelsMu.Lock()
	if s.connectors != nil {
		s.connectors()
	}
	ctx, cancel := context.WithCancel(parent)
	s.connectors = cancel
	s.status = map[string]Health{}
	s.channelsMu.Unlock()
	cfg := s.settings()
	var connectors []Connector
	if cfg.Jira {
		connectors = append(connectors, s.poller("jira", cfg, s.jira))
	}
	if cfg.Mail {
		if cfg.IMAPHost != "" && cfg.IMAPPassword == "" {
			s.health("mail", "pending", "请在邮箱设置中填写 IMAP 客户端授权码")
		} else {
			connectors = append(connectors, s.poller("mail", cfg, s.mail))
		}
	}
	if cfg.Ding {
		connectors = append(connectors, s.poller("ding-history", cfg, s.mentions), listener(s.streamDing))
	}
	if cfg.WeChat {
		connectors = append(connectors, listener(s.wechat))
	}
	for _, c := range connectors {
		go c.Run(ctx)
	}
}

type importer func(context.Context, Settings, int64) error

func (s *Server) poller(key string, c Settings, fetch importer) Connector {
	return listener(func(ctx context.Context) {
		scope := ""
		switch key {
		case "jira":
			scope = strings.Join([]string{c.JiraURL, c.JiraUser, c.JiraProjects}, "\x00")
		case "mail":
			scope = c.Mailbox
			if c.IMAPHost != "" {
				scope += "\x00" + c.IMAPHost
			}
		}
		cursor := "since:" + key + ":" + digest(scope)
		initial := "initial:" + cursor
		if s.get(initial) == "" {
			_ = s.put(initial, fmt.Sprint(now()))
		}
		for ctx.Err() == nil {
			start := now()
			since, _ := strconv.ParseInt(s.get(cursor), 10, 64)
			first, _ := strconv.ParseInt(s.get(initial), 10, 64)
			since = max(first, since-180000)
			s.health(key, "busy", "正在同步")
			timeout, cancel := context.WithTimeout(ctx, 5*time.Minute)
			err := fetch(timeout, c, since)
			cancel()
			if ctx.Err() != nil {
				return
			}
			if err == nil {
				err = s.put(cursor, fmt.Sprint(start))
			}
			if err != nil {
				s.health(key, "error", err.Error())
			} else {
				s.health(key, "ok", "增量同步正常")
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Minute):
			}
		}
	})
}

func (s *Server) backfill(ctx context.Context, channel string, days int) error {
	if !s.importMu.TryLock() {
		return fail("历史同步正在执行")
	}
	defer s.importMu.Unlock()
	c := s.settings()
	since := time.Now().AddDate(0, 0, -days).UnixMilli()
	if days < 1 || days > 90 {
		return fail("请选择 1 至 90 天")
	}
	switch {
	case channel == "jira" && c.Jira:
		return s.jira(ctx, c, since)
	case channel == "ding" && c.Ding:
		return s.mentions(ctx, c, since)
	case channel == "mail" && c.Mail:
		return s.mail(ctx, c, since)
	}
	return fail("请先启用对应渠道")
}

func stamp(str string) int64 {
	if i, err := strconv.ParseInt(str, 10, 64); err == nil {
		if i < 10000000000 {
			return i * 1000
		}
		return i
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999-0700", "2006-01-02 15:04:05"} {
		if t, err := time.ParseInLocation(layout, str, time.Local); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}

func jiraGet(ctx context.Context, c Settings, path string, q url.Values, dst any) error {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimSuffix(c.JiraURL, "/")+"/rest/api/2/"+path+"?"+q.Encode(), nil)
	if err != nil {
		return fail("Jira 地址有误")
	}
	req.SetBasicAuth(c.JiraUser, c.JiraPassword)
	req.Header.Set("Accept", "application/json")
	resp, err := safeHTTP.Do(req)
	if err != nil {
		var dns *net.DNSError
		var network net.Error
		if errors.As(err, &dns) {
			return fail("Jira 域名解析失败，请检查服务主机的内网 DNS")
		}
		if errors.As(err, &network) && network.Timeout() {
			return fail("Jira 连接超时，请核对服务主机的内网路由和端口")
		}
		if strings.Contains(err.Error(), "certificate") {
			return fail("Jira 证书验证失败，请在服务主机上安装受信 CA")
		}
		return fail("连接 Jira 失败")
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 200:
	case 401:
		return fail("Jira 拒绝认证，请核对 REST 账号与凭据")
	case 403:
		return fail("Jira 拒绝访问，请检查账号权限或登录限制")
	case 404, 301, 302, 303, 307, 308:
		return fail("Jira REST 地址无效或被重定向，请使用站点根地址")
	default:
		return fmt.Errorf("Jira HTTP %d，请检查项目与账号", resp.StatusCode)
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(dst); err != nil {
		return fail("Jira 响应异常，请检查登录状态")
	}
	return nil
}

type jiraIssue struct {
	Key    string
	Fields struct {
		Summary, Description, Created, Updated string
		Assignee                               struct{ Name, Key string }
	}
	Changelog struct {
		Histories []struct {
			ID, Created string
			Items       []struct{ Field, To, ToString string }
		}
	}
}

func (s *Server) jira(ctx context.Context, c Settings, since int64) error {
	minutes := max(1, (now()-since)/60000+2)
	query := fmt.Sprintf("project in (%s) AND updated >= -%dm ORDER BY updated ASC, key ASC", strings.ReplaceAll(c.JiraProjects, "，", ","), minutes)
	for start := 0; ; {
		var result struct {
			Issues []jiraIssue
			Total  int
		}
		err := jiraGet(ctx, c, "search", url.Values{"jql": {query}, "expand": {"changelog"}, "fields": {"summary,description,assignee,created,updated"}, "maxResults": {"40"}, "startAt": {fmt.Sprint(start)}}, &result)
		if err != nil {
			return err
		}
		for _, item := range result.Issues {
			if err = s.jiraItem(ctx, c, since, item); err != nil {
				return err
			}
		}
		start += len(result.Issues)
		if start >= result.Total {
			return nil
		}
		if len(result.Issues) == 0 {
			return fail("Jira 分页中断")
		}
	}
}

func (s *Server) jiraItem(ctx context.Context, c Settings, since int64, item jiraIssue) error {
	f := item.Fields
	if !ticketPattern.MatchString(item.Key) || stamp(f.Updated) < since {
		return nil
	}
	base := Event{Source: "jira", Key: item.Key, Title: f.Summary, Sender: item.Key, Link: strings.TrimRight(c.JiraURL, "/") + "/browse/" + item.Key}
	isMe := func(name string) bool { return strings.EqualFold(name, c.JiraUser) }
	mentioned := func(body string) bool {
		return strings.Contains(strings.ToLower(body), "[~"+strings.ToLower(c.JiraUser)+"]")
	}
	assigned := isMe(f.Assignee.Name) || isMe(f.Assignee.Key)
	if assigned || mentioned(f.Description) {
		e := base
		e.External = item.Key + ":create"
		e.At = stamp(f.Created)
		for _, h := range item.Changelog.Histories {
			for _, change := range h.Items {
				if (assigned && change.Field == "assignee" && (isMe(change.To) || isMe(change.ToString))) || (change.Field == "description" && mentioned(change.ToString)) {
					if t := stamp(h.Created); t >= e.At {
						e.At = t
						e.External = item.Key + ":change:" + h.ID
					}
				}
			}
		}
		if e.At >= since {
			e.Body = f.Summary + "\n" + f.Description
			if _, err := s.ingest(e, 0); err != nil {
				return err
			}
		}
	}
	for start := 0; ; {
		var comments struct {
			Total    int
			Comments []struct {
				ID, Body, Created, Updated string
				Author                     struct{ Name, DisplayName string }
			}
		}
		err := jiraGet(ctx, c, "issue/"+url.PathEscape(item.Key)+"/comment", url.Values{"startAt": {fmt.Sprint(start)}, "maxResults": {"100"}}, &comments)
		if err != nil {
			return err
		}
		for _, m := range comments.Comments {
			at := max(stamp(m.Created), stamp(m.Updated))
			if at < since || isMe(m.Author.Name) {
				continue
			}
			if !mentioned(m.Body) {
				var id int
				if s.db.QueryRow("SELECT issue FROM routes WHERE k=?", "ticket:"+item.Key).Scan(&id) != nil {
					continue
				}
			}
			e := base
			e.At = at
			e.External = item.Key + ":comment:" + m.ID + ":" + digest(m.Body)
			e.Sender = m.Author.DisplayName
			e.Body = m.Body
			if mentioned(m.Body) {
				e.Body = f.Summary + "\n" + clip(f.Description, 6000) + "\n\n" + m.Body
			}
			if _, err = s.ingest(e, 0); err != nil {
				return err
			}
		}
		start += len(comments.Comments)
		if start >= comments.Total {
			return nil
		}
		if len(comments.Comments) == 0 {
			return fail("Jira 评论分页中断")
		}
	}
}

func dwsError(args []string, raw string) error {
	// Only expose fixed messages. CLI diagnostics may contain account data.
	label := "钉钉 " + strings.Join(args[:min(3, len(args))], " ")
	detail := strings.ToLower(raw)
	kind := "请求失败，请检查服务端 dws 版本和授权"
	for _, rule := range []struct {
		keywords, message string
	}{
		{"unknown flag,unknown command,invalid flag", "命令或参数不受支持，请核对服务端 dws 版本"},
		{"invalidquery,invalid query,kql,invalidparameter,invalid parameter", "搜索条件或参数无效"},
		{"三方邮箱,第三方邮箱", "此邮箱不受钉钉托管。请使用原邮箱的只读 IMAP 连接"},
		{"mailboxnotfound,mailbox not found,not hosted,邮箱不存在,非托管,未开通,未绑定", "未找到已开通的托管邮箱，请检查当前组织与邮箱地址"},
		{"invalidtoken,unauthenticated,not logged,login required,token expired,未登录,已过期", "登录已失效，请重新扫码"},
		{"permission,scope,forbidden,denied,权限,未授权", "缺少当前操作的授权，请检查账号和组织权限"},
		{"timeout,no such host,dial tcp,connection refused", "服务主机网络连接失败"},
		{"too many requests,rate limit,限流", "触发接口限流，稍后重试"},
	} {
		if matches(detail, rule.keywords) {
			kind = rule.message
			break
		}
	}
	return fail(label + " · " + kind)
}

func dws(ctx context.Context, args ...string) (object, error) {
	out, err := exec.CommandContext(ctx, "dws", append(args, "-f", "json")...).Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return nil, dwsError(args, string(exit.Stderr)+" "+string(out))
		}
		return nil, fail("无法启动 dws，请检查是否安装及服务账号权限")
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	var value any
	if dec.Decode(&value) != nil {
		return nil, fail("dws 返回格式异常")
	}
	for depth := 0; depth < 3; depth++ {
		if list, ok := value.([]any); ok {
			return object{"items": list}, nil
		}
		data, ok := value.(object)
		if !ok {
			break
		}
		if data["success"] == false || data["ok"] == false {
			return nil, dwsError(args, string(out))
		}
		if data["nextCursor"] != nil {
			return data, nil
		}
		if sub := data["result"]; sub != nil {
			value = sub
			continue
		}
		if sub := data["data"]; sub != nil {
			value = sub
			continue
		}
		return data, nil
	}
	return nil, fail("无法读取 dws 数据")
}

func field(m object, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if v != "" {
				return v
			}
		case json.Number:
			return v.String()
		case float64:
			return fmt.Sprintf("%.0f", v)
		case object:
			if t := field(v, "text", "content", "address", "email", "name", "value"); t != "" {
				return t
			}
		}
	}
	return ""
}

func rows(data object, keys ...string) []object {
	for _, k := range keys {
		if list, ok := data[k].([]any); ok {
			out := []object{}
			for _, v := range list {
				if row, ok := v.(object); ok {
					out = append(out, row)
				}
			}
			return out
		}
	}
	return nil
}

func dingEvent(raw object) Event {
	if data, ok := raw["data"].(object); ok {
		raw = data
	}
	quoted, _ := raw["quoted_message"].(object)
	if quoted == nil {
		quoted, _ = raw["quotedMessage"].(object)
	}
	return Event{Source: "ding", External: field(raw, "message_id", "messageId", "msgId", "id"), Thread: field(raw, "threadId", "thread_id"), Reply: field(quoted, "message_id", "messageId"), Sender: field(raw, "sender", "senderName", "senderNick", "sender_open_dingtalk_id"), At: stamp(field(raw, "create_time", "time", "event_time", "createTime", "timestamp")), Body: field(raw, "content", "text", "messageContent", "msgContent")}
}

func (s *Server) mentions(ctx context.Context, _ Settings, since int64) error {
	days := max(1, int((now()-since)/86400000)+2)
	data, err := dws(ctx, "chat", "+at-me", "--days", fmt.Sprint(days), "--page-all", "--page-limit", "200")
	if err != nil {
		return err
	}
	if data["truncatedByPageLimit"] == true {
		return fail("历史分页已达上限，请缩小范围")
	}
	for _, raw := range rows(data, "messages", "items", "list") {
		e := dingEvent(raw)
		if e.At >= since && e.Body != "" {
			if _, err = s.ingest(e, 0); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Server) streamDing(ctx context.Context) {
	for ctx.Err() == nil {
		cmd := exec.CommandContext(ctx, "dws", "event", "+listen-im", "--kind", "at-me", "-f", "ndjson")
		out, err := cmd.StdoutPipe()
		if err == nil && cmd.Start() == nil {
			s.health("ding", "ok", "监听 @我")
			scan := bufio.NewScanner(out)
			scan.Buffer(make([]byte, 8192), 4<<20)
			for scan.Scan() {
				var raw object
				dec := json.NewDecoder(bytes.NewReader(scan.Bytes()))
				dec.UseNumber()
				if dec.Decode(&raw) != nil {
					continue
				}
				if payload, ok := raw["data"].(string); ok {
					var decoded object
					payloadDecoder := json.NewDecoder(strings.NewReader(payload))
					payloadDecoder.UseNumber()
					if payloadDecoder.Decode(&decoded) == nil {
						raw = decoded
					}
				}
				e := dingEvent(raw)
				if e.External == "" || e.Body == "" {
					continue
				}
				if _, err = s.ingest(e, 0); err != nil {
					s.health("ding", "error", "写入失败，稍后补查")
				}
			}
			if scan.Err() != nil {
				_ = cmd.Process.Kill()
			}
			_ = cmd.Wait()
		}
		if ctx.Err() != nil {
			return
		}
		s.health("ding", "error", "监听中断，请检查授权，30 秒后重连")
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
}

func plain(raw string) string {
	if !strings.Contains(raw, "<") {
		return raw
	}
	var b strings.Builder
	tok := html.NewTokenizer(strings.NewReader(raw))
	ignore := false
	for {
		switch tok.Next() {
		case html.ErrorToken:
			return strings.TrimSpace(b.String())
		case html.StartTagToken, html.EndTagToken:
			tag, _ := tok.TagName()
			switch string(tag) {
			case "style", "script":
				ignore = !ignore
			case "br", "p", "div", "tr":
				b.WriteByte('\n')
			}
		case html.TextToken:
			if !ignore {
				b.Write(tok.Text())
			}
		}
	}
}

func mailFiles(ctx context.Context, c Settings, id string) (string, error) {
	list, err := dws(ctx, "mail", "attachment", "list", "--email", c.Mailbox, "--id", id)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "unravel-mail-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	var text strings.Builder
	for _, f := range rows(list, "attachments", "items", "list", "attachmentList") {
		name := field(f, "name", "fileName")
		size, _ := strconv.ParseInt(field(f, "size", "fileSize"), 10, 64)
		if name != filepath.Base(name) || size > 1<<20 || text.Len() > 64000 {
			continue
		}
		switch strings.ToLower(filepath.Ext(name)) {
		case ".log", ".txt", ".md", ".json", ".csv":
		default:
			continue
		}
		cmd := exec.CommandContext(ctx, "dws", "mail", "attachment", "download", "--email", c.Mailbox, "--message-id", id, "--attachment-id", field(f, "id", "attachmentId"), "--name", name, "--output", dir)
		if cmd.Run() != nil {
			return "", fail("钉钉附件下载失败")
		}
		file, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return "", fail("无法读取文本附件")
		}
		data, err := io.ReadAll(io.LimitReader(file, 64000))
		file.Close()
		if err == nil && utf8.Valid(data) {
			fmt.Fprintf(&text, "\n附件 %s\n%s", name, data)
		}
	}
	return text.String(), nil
}

func (s *Server) mail(ctx context.Context, c Settings, since int64) error {
	if c.IMAPHost != "" {
		return s.imapMail(ctx, c, since)
	}
	cursor := ""
	for {
		args := []string{"mail", "message", "search", "--email", c.Mailbox, "--query", "folderId:2 AND date>=" + time.UnixMilli(since).UTC().Format(time.RFC3339), "--limit", "20"}
		if cursor != "" {
			args = append(args, "--cursor", cursor)
		}
		data, err := dws(ctx, args...)
		if err != nil {
			return err
		}
		for _, m := range rows(data, "messages", "items", "list", "messageList", "emails", "mailList") {
			id := field(m, "messageId", "id")
			title := field(m, "subject", "title")
			sender := field(m, "from", "sender", "fromAddress")
			at := stamp(field(m, "date", "receivedDate", "receivedTime", "receivedDateTime", "createTime"))
			if id == "" || (at > 0 && at < since) || !matches(title+" "+sender, c.MailRules) {
				continue
			}
			external := c.Mailbox + ":" + id
			var seen int
			if s.db.QueryRow("SELECT 1 FROM messages WHERE source='mail' AND external=?", external).Scan(&seen) == nil {
				continue
			}
			detail, err := dws(ctx, "mail", "message", "get", "--email", c.Mailbox, "--id", id)
			if err != nil {
				return err
			}
			if msg, ok := detail["message"].(object); ok {
				detail = msg
			}
			body := plain(field(detail, "body", "bodyText", "textBody", "bodyHtml", "htmlBody", "content", "text", "html"))
			if detail["hasAttachments"] == true || m["hasAttachments"] == true || len(rows(detail, "attachments")) > 0 {
				files, err := mailFiles(ctx, c, id)
				if err != nil {
					return err
				}
				body += files
			}
			e := Event{Source: "mail", Sender: sender, Title: title, External: external, Body: title + "\n" + body, At: at}
			thread := field(detail, "conversationId", "threadId")
			if thread == "" {
				thread = field(m, "conversationId", "threadId")
			}
			if thread != "" {
				e.Thread = c.Mailbox + ":" + thread
			}
			if err = s.ingestMail(c, e); err != nil {
				return err
			}
		}
		next := field(data, "nextCursor")
		if next == "" || next == "$" {
			return nil
		}
		if next == cursor {
			return fail("邮件游标没有前进")
		}
		cursor = next
	}
}

func (s *Server) wechatBot() *ilink.Bot {
	return ilink.NewBot(
		ilink.WithTokenFile(filepath.Join(s.dir, "wechat.json")),
		ilink.WithSyncBufFile(filepath.Join(s.dir, "wechat.cursor")),
		ilink.WithContextTokenDir(filepath.Join(s.dir, "wx")),
		ilink.WithHTTPClient(&http.Client{Transport: wechatTransport{}, CheckRedirect: safeHTTP.CheckRedirect}),
		ilink.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
	)
}

func (s *Server) wechat(ctx context.Context) {
	for ctx.Err() == nil {
		bot := s.wechatBot()
		if bot.Resume() != nil {
			s.health("wechat", "error", "请扫码登录")
			return
		}
		bot.OnPrivate(func(c *ilink.Context) {
			m := c.Message
			sender := m.FromUserID
			if !m.IsFromUser() || m.IsGroup() {
				return
			}
			user := s.settings().WeChatUser
			if user == "" {
				s.health("wechat", "pending", "确认本人微信 ID 后再转发："+sender)
				return
			}
			if user != sender {
				return
			}
			body, err := wechatBody(ctx, m, s.settings().WeChatOCR, screenshotText)
			if err != nil {
				s.health("wechat", "pending", err.Error())
				return
			}
			id := fmt.Sprint(m.MessageID)
			if m.MessageID == 0 {
				id = digest(fmt.Sprint(m.CreateTimeMs) + sender + body)
			}
			for ctx.Err() == nil {
				issue, err := s.ingest(Event{Source: "wechat", External: id, Sender: "微信转发", At: m.CreateTimeMs, Body: body}, 0)
				if err == nil {
					s.health("wechat", "ok", fmt.Sprintf("已收录到问题 #%d", issue))
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
		})
		if s.settings().WeChatUser == "" {
			s.health("wechat", "pending", "已加载登录信息，请发送测试私聊并确认本人 ID")
		} else {
			s.health("wechat", "ok", "等待本人私聊转发")
		}
		_ = bot.Run(ctx)
		if ctx.Err() != nil {
			return
		}
		s.health("wechat", "error", "微信连接中断，尝试重连或重新扫码")
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
}

var deviceLink = regexp.MustCompile(`https://[a-zA-Z0-9./?_%&=:+#~-]+`)
var deviceCode = regexp.MustCompile(`\b[A-Z0-9]{4}-[A-Z0-9]{4}\b`)

func (s *Server) login(parent context.Context, key string) {
	s.channelsMu.Lock()
	if s.loggingIn[key] {
		s.channelsMu.Unlock()
		return
	}
	s.loggingIn[key] = true
	delete(s.qr, key)
	s.channelsMu.Unlock()
	defer func() { s.channelsMu.Lock(); delete(s.loggingIn, key); delete(s.qr, key); s.channelsMu.Unlock() }()
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	s.health(key, "busy", "正在申请登录")
	show := func(link string) { s.channelsMu.Lock(); s.qr[key] = link; s.channelsMu.Unlock() }
	var err error
	if key == "wechat" {
		bot := s.wechatBot()
		err = bot.Login(ctx, show)
	} else {
		cmd := exec.CommandContext(ctx, "dws", "auth", "login", "--device", "--no-browser")
		pipe, e := cmd.StdoutPipe()
		if e != nil {
			return
		}
		cmd.Stderr = cmd.Stdout
		if err = cmd.Start(); err == nil {
			scan := bufio.NewScanner(pipe)
			for scan.Scan() {
				line := scan.Text()
				if link := deviceLink.FindString(line); link != "" && strings.Contains(link, "dingtalk.") {
					show(link)
				}
				if code := deviceCode.FindString(line); code != "" {
					s.health(key, "busy", "设备授权码 "+code)
				}
			}
			err = cmd.Wait()
		}
	}
	if err != nil {
		s.health(key, "error", "授权未完成，请检查网络后重试")
		return
	}
	s.connect(parent)
	s.health(key, "ok", "已登录，请启用相应渠道")
}
