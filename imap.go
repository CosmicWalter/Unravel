package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log"
	"net"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	_ "github.com/emersion/go-message/charset"
	"github.com/emersion/go-message/mail"
)

var mailHostLabel = regexp.MustCompile("^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$")

func validMailHost(host string) bool {
	if len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if !mailHostLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func (s *Server) ingestMail(c Settings, e Event) error {
	// Canonical tracker notifications cannot generate a second run.
	if key := ticketPattern.FindString(e.Title); c.Jira && key != "" && (strings.Contains(strings.ToLower(e.Sender), "jira") || strings.HasPrefix(strings.ToLower(e.Title), "[jira]")) {
		e.Key = key
		e.Passive = true
	}
	_, err := s.ingest(e, 0)
	return err
}

func (s *Server) imapMail(ctx context.Context, c Settings, since int64) error {
	if c.IMAPPassword == "" {
		return fail("等待填写 IMAP 客户端授权码")
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	dialer := tls.Dialer{NetDialer: &net.Dialer{Timeout: 15 * time.Second}, Config: &tls.Config{ServerName: c.IMAPHost, MinVersion: tls.VersionTLS12}}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(c.IMAPHost, "993"))
	if err != nil {
		return fail("IMAP TLS 连接失败，请检查域名、证书和网络")
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	cl, err := client.New(conn)
	if err != nil {
		return fail("无法建立 IMAP 会话")
	}
	cl.ErrorLog = log.New(io.Discard, "", 0)
	cl.Timeout = 25 * time.Second
	if err = cl.Login(c.Mailbox, c.IMAPPassword); err != nil {
		return fail("IMAP 登录失败，请核对邮箱、客户端授权码和 IMAP 开通状态")
	}
	defer cl.Logout()
	return s.readInbox(cl, c, since)
}

// Use EXAMINE and BODY.PEEK only. Fetch metadata before any message body.
func (s *Server) readInbox(cl *client.Client, c Settings, since int64) error {
	box, err := cl.Select("INBOX", true)
	if err != nil {
		return fail("IMAP 无权只读打开收件箱")
	}
	if box.Messages == 0 {
		return nil
	}
	// IMAP SINCE has day precision in the server's timezone.
	criteria := imap.NewSearchCriteria()
	criteria.Since = time.UnixMilli(since).UTC().Add(-24 * time.Hour)
	ids, err := cl.UidSearch(criteria)
	if err != nil {
		return fail("IMAP 日期查询失败")
	}
	for len(ids) > 0 {
		n := min(64, len(ids))
		messages, err := fetchUIDs(cl, ids[:n], imap.FetchUid, imap.FetchInternalDate, imap.FetchEnvelope, imap.FetchRFC822Size)
		if err != nil {
			return err
		}
		ids = ids[n:]
		for _, m := range messages {
			if m.InternalDate.IsZero() || m.Envelope == nil || m.Uid == 0 {
				return fail("IMAP 邮件元数据不完整")
			}
			if m.InternalDate.UnixMilli() < since {
				continue
			}
			var senders []string
			for _, a := range m.Envelope.From {
				if a != nil {
					senders = append(senders, a.PersonalName+" "+a.Address())
				}
			}
			sender := strings.TrimSpace(strings.Join(senders, ", "))
			title := m.Envelope.Subject
			if !matches(title+" "+sender, c.MailRules) {
				continue
			}
			prefix := fmt.Sprintf("imap:%s:%s:", c.IMAPHost, c.Mailbox)
			external := prefix + fmt.Sprintf("%d:%d", box.UidValidity, m.Uid)
			var seen int
			if s.db.QueryRow("SELECT 1 FROM messages WHERE source='mail' AND external=?", external).Scan(&seen) == nil {
				continue
			}
			e := Event{Source: "mail", External: external, At: m.InternalDate.UnixMilli(), Sender: sender, Title: title}
			if id := strings.Trim(m.Envelope.MessageId, " <>"); id != "" {
				e.Thread = prefix + id
			}
			if id := strings.Trim(m.Envelope.InReplyTo, " <>"); id != "" {
				e.Thread = prefix + id
			}
			const maxBytes = 4 << 20
			body := "邮件超过 4 MiB，未下载正文或附件。"
			if m.Size <= maxBytes {
				section := &imap.BodySectionName{Peek: true}
				bodies, err := fetchUIDs(cl, []uint32{m.Uid}, imap.FetchUid, section.FetchItem())
				if err != nil {
					return err
				}
				if len(bodies) == 0 {
					continue
				} // Expunged after metadata lookup.
				raw := bodies[0].GetBody(section)
				if raw == nil || bodies[0].Uid != m.Uid {
					return fail("IMAP 正文读取失败")
				}
				content, root := mailContent(io.LimitReader(raw, maxBytes))
				if root != "" {
					e.Thread = prefix + root
				}
				body = content
			}
			e.Body = title + "\n" + body
			if err := s.ingestMail(c, e); err != nil {
				return err
			}
		}
	}
	return nil
}

func fetchUIDs(cl *client.Client, ids []uint32, items ...imap.FetchItem) ([]*imap.Message, error) {
	seq := new(imap.SeqSet)
	seq.AddNum(ids...)
	ch := make(chan *imap.Message)
	done := make(chan error, 1)
	go func() { done <- cl.UidFetch(seq, items, ch) }()
	var out []*imap.Message
	for m := range ch {
		if m != nil && seq.Contains(m.Uid) {
			out = append(out, m)
		}
	}
	if <-done != nil {
		return nil, fail("IMAP 读取邮件失败")
	}
	return out, nil
}

func mailContent(r io.Reader) (string, string) {
	msg, err := mail.CreateReader(r)
	if err != nil {
		return "正文编码无法解析，请手动补充。", ""
	}
	defer msg.Close()
	var root string
	if refs, err := msg.Header.MsgIDList("References"); err == nil && len(refs) > 0 {
		root = refs[0]
	}
	var text, html, files strings.Builder
	for partCount := 0; partCount < 100; partCount++ {
		part, err := msg.NextPart()
		if err != nil {
			break
		}
		switch h := part.Header.(type) {
		case *mail.InlineHeader:
			media, _, _ := h.ContentType()
			if (media == "text/plain" || media == "") && text.Len() < 64000 {
				_, _ = io.Copy(&text, io.LimitReader(part.Body, int64(64000-text.Len())))
			}
			if media == "text/html" && html.Len() < 128000 {
				_, _ = io.Copy(&html, io.LimitReader(part.Body, int64(128000-html.Len())))
			}
		case *mail.AttachmentHeader:
			name, err := h.Filename()
			if err != nil || files.Len() >= 60000 {
				continue
			}
			switch strings.ToLower(filepath.Ext(name)) {
			case ".log", ".json", ".txt", ".md", ".csv":
				b, err := io.ReadAll(io.LimitReader(part.Body, (1<<20)+1))
				if err == nil && len(b) <= 1<<20 && utf8.Valid(b) {
					fmt.Fprintf(&files, "\n附件 %s\n%s", clip(filepath.Base(name), 180), clip(string(b), 60000-files.Len()))
				}
			}
		}
	}
	body := strings.TrimSpace(text.String())
	if body == "" {
		body = clip(plain(html.String()), 64000)
	}
	if body == "" && files.Len() == 0 {
		body = "无可解析文本，请手动补充材料。"
	}
	return strings.ToValidUTF8(body+files.String(), ""), root
}
