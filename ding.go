package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
)

// Only structured links supplied by DingTalk are eligible for context.
// Never derive a message or conversation ID from free text.
type dingLinks struct {
	conversation string
	quote        *Event
	related      []Event
	status       string
}

func validDingID(id string) bool {
	// --msg-ids is a CSV list. Even a legacy inbox record must select just one ID.
	return id != "" && id != "0" && id != "-1" && id != "null" && len(id) <= 1024 &&
		!strings.ContainsAny(id, ",\"") && strings.IndexFunc(id, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) < 0
}

func dingID(row object, keys ...string) string {
	for _, key := range keys {
		switch row[key].(type) {
		case string, json.Number:
			if id := field(row, key); validDingID(id) {
				return id
			}
		}
	}
	return ""
}

func dingMessage(raw object) Event {
	return Event{
		Source:   "ding",
		External: dingID(raw, "message_id", "messageId", "openMessageId", "openMsgId", "msgId", "id"),
		Thread:   dingID(raw, "threadId", "thread_id", "topicId", "topic_id", "openConvThreadId", "openConversationThreadId"),
		Sender:   field(raw, "sender", "senderName", "senderNick", "sender_open_dingtalk_id"),
		At:       stamp(field(raw, "create_time", "time", "event_time", "createTime", "timestamp")),
		Body:     field(raw, "content", "text", "messageContent", "msgContent"),
		Ding:     &dingLinks{conversation: dingID(raw, "conversation_id", "conversationId", "openConversationId")},
	}
}

func dingEvent(raw object) Event {
	if data, ok := raw["data"].(object); ok {
		raw = data
	}
	e := dingMessage(raw)
	for _, key := range []string{"quoted_message", "quotedMessage", "replyMessage", "replyToMessage"} {
		q, ok := raw[key].(object)
		if !ok {
			continue
		}
		ref := dingMessage(q)
		if ref.External != "" && ref.External == e.External {
			continue
		}
		if ref.Ding.conversation != "" && e.Ding.conversation != "" && ref.Ding.conversation != e.Ding.conversation {
			continue
		}
		e.Reply = ref.External
		e.Ding.quote = &ref
		break
	}
	return e
}

func lookupDing(ctx context.Context, id, group string) (Event, error) {
	if !validDingID(id) {
		return Event{}, fail("消息标识无效")
	}
	data, err := dws(ctx, "chat", "+messages-mget", "--msg-ids", id, "--no-reactions", "--no-threads")
	if err != nil {
		return Event{}, err
	}
	for _, row := range rows(data, "messages", "items") {
		m := dingEvent(row)
		if m.External != id || (group != "" && m.Ding.conversation != group) {
			continue
		}
		return m, nil
	}
	return Event{}, fail("未能核实消息来源或访问权限")
}

func dingReplies(ctx context.Context, group, thread string) ([]Event, bool, error) {
	data, err := dws(ctx, "chat", "+thread-replies", "--group", group, "--thread-id", thread, "--no-reactions", "--limit", "20", "--order", "desc")
	if err != nil {
		return nil, false, err
	}
	if dingID(data, "conversationId", "conversation_id") != group || dingID(data, "threadId", "thread_id") != thread {
		return nil, false, fail("话题来源校验失败")
	}
	var list []Event
	seen := make(map[string]bool)
	for _, row := range rows(data, "replies") {
		m := dingMessage(row)
		if m.External == "" || strings.TrimSpace(m.Body) == "" {
			continue
		}
		if m.Thread != "" && m.Thread != thread || m.Ding.conversation != "" && m.Ding.conversation != group {
			continue
		}
		if seen[m.External] {
			continue
		}
		seen[m.External] = true
		list = append(list, m)
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].At < list[j].At })
	more := data["hasMore"] == true || data["complete"] == false || len(list) > 20
	return list[max(0, len(list)-20):], more, nil
}

func dingSender(kind, name string) string {
	if name == "" {
		return kind
	}
	return kind + " · " + name
}

func enrichDing(ctx context.Context, e *Event, checkAnchor bool) {
	d := e.Ding
	d.related = nil
	var status []string
	if e.Thread == "" || d.conversation == "" || (checkAnchor && e.Reply == "" && d.quote == nil) {
		m, err := lookupDing(ctx, e.External, d.conversation)
		if err != nil {
			status = append(status, "点名详情未取到，"+err.Error())
		} else {
			if d.conversation == "" {
				d.conversation = m.Ding.conversation
			}
			if e.Thread == "" {
				e.Thread = m.Thread
			}
			if (d.quote == nil || strings.TrimSpace(d.quote.Body) == "") && (e.Reply == "" || e.Reply == m.Reply) && m.Ding.quote != nil {
				e.Reply = m.Reply
				d.quote = m.Ding.quote
			}
		}
	}
	if d.quote != nil && d.quote.Ding.conversation != "" && d.quote.Ding.conversation != d.conversation {
		d.quote = nil
		e.Reply = ""
		status = append(status, "已跳过来源不匹配的引用")
	}
	if e.Reply != "" && (d.quote == nil || strings.TrimSpace(d.quote.Body) == "") {
		if d.conversation == "" {
			status = append(status, "缺少会话标识，未补读引用")
		} else if ref, err := lookupDing(ctx, e.Reply, d.conversation); err != nil {
			d.quote = nil
			status = append(status, "引用未取到，"+err.Error())
		} else {
			d.quote = &ref
		}
	}
	seen := map[string]bool{e.External: true}
	if d.quote != nil && strings.TrimSpace(d.quote.Body) != "" {
		ref := *d.quote
		if ref.External == "" {
			ref.External = "inline:" + e.External
		}
		if ref.At == 0 {
			ref.At = e.At
		}
		ref.Sender = dingSender("明确引用", ref.Sender)
		seen[ref.External] = true
		d.related = append(d.related, ref)
		status = append(status, "已读取明确引用")
	} else if d.quote != nil {
		status = append(status, "引用无可用文字")
	}
	if e.Thread != "" {
		if d.conversation == "" {
			status = append(status, "缺少会话标识，未读取话题")
		} else if replies, more, err := dingReplies(ctx, d.conversation, e.Thread); err != nil {
			status = append(status, "话题未取到，"+err.Error())
		} else {
			count := 0
			for _, m := range replies {
				if seen[m.External] {
					continue
				}
				seen[m.External] = true
				m.Sender = dingSender("同话题回复", m.Sender)
				d.related = append(d.related, m)
				count++
			}
			status = append(status, fmt.Sprintf("同话题回复 %d 条", count))
			if more {
				status = append(status, "仅显示最近一页")
			}
		}
	}
	if len(status) == 0 {
		status = append(status, "这条点名没有明确引用或话题，未读取相邻群聊")
	}
	d.status = strings.Join(status, " · ")
}

// Keep the digest independent of the issue so deduplication survives a merge.
// The suffix allows the same quote to be evidence for two separate issues.
func dingEvidencePrefix(group, external string) string {
	return digest(group+"\x00"+external) + ":"
}

// A thread poll may see a reply before the mention stream delivers it. Promote
// that entry in place, preserving the evidence number used in prior reports.
func promoteDing(tx *sql.Tx, id int64, e Event) (bool, error) {
	res, err := tx.Exec(`UPDATE messages SET source='ding',external=?,sender=?,body=?,at=?
 WHERE id=(SELECT id FROM messages WHERE issue=? AND source='ding-context' AND external GLOB ? LIMIT 1)`,
		e.External, e.Sender, clip(e.Body, 128000), e.At, id, dingEvidencePrefix(e.Ding.conversation, e.External)+"*")
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Commit the anchor, related evidence and at most one job in one transaction.
// Context cannot independently route to another ticket or start a new issue.
func persistDing(tx *sql.Tx, id int64, e Event, fresh bool, keys []string) (int64, error) {
	d := e.Ding
	var anchor int64
	var state string
	if err := tx.QueryRow("SELECT m.id,i.state FROM messages m JOIN issues i ON i.id=m.issue WHERE m.source='ding' AND m.external=? AND m.issue=?", e.External, id).Scan(&anchor, &state); err != nil {
		return 0, err
	}
	if !fresh && state == "archived" {
		return id, nil
	}
	if !fresh {
		for _, k := range keys {
			if _, err := tx.Exec("INSERT OR IGNORE INTO routes VALUES(?,?)", k, id); err != nil {
				return 0, err
			}
		}
	}
	if _, err := tx.Exec("INSERT OR REPLACE INTO ding_links(message,conversation,thread,quote,status,checked) VALUES(?,?,?,?,?,?)", anchor, d.conversation, e.Thread, e.Reply, d.status, now()); err != nil {
		return 0, err
	}
	changed := fresh
	for _, m := range d.related {
		if m.At == 0 {
			m.At = e.At
		}
		prefix := dingEvidencePrefix(d.conversation, m.External)
		key := fmt.Sprintf("%s%d", prefix, id)
		label := clip(scrub(m.Sender), 160)
		// Reserve prompt space for the mention and the explicit quotation.
		limit := 1400
		if strings.HasPrefix(label, "明确引用") {
			limit = 6000
		}
		body := fmt.Sprintf("关联点名 #%d · %s\n%s", anchor, label, clip(scrub(m.Body), limit))
		res, err := tx.Exec(`INSERT OR IGNORE INTO messages(issue,source,external,sender,body,link,at)
 SELECT ?,'ding-context',?,?,?,'',? WHERE NOT EXISTS(
   SELECT 1 FROM messages WHERE issue=? AND ((source='ding' AND external=?) OR (source='ding-context' AND external GLOB ?)))`,
			id, key, label, body, m.At, id, m.External, prefix+"*")
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			changed = true
		}
	}
	if changed {
		if err := enqueue(tx, id); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

func (s *Server) receiveDing(ctx context.Context, e Event, force bool) error {
	s.dingMu.Lock()
	defer s.dingMu.Unlock()
	if !validDingID(e.External) || e.Ding == nil {
		return fail("缺少钉钉消息标识")
	}
	links := *e.Ding
	e.Ding = &links
	var group, thread, quote, state string
	var checked int64
	err := s.db.QueryRow("SELECT COALESCE(d.conversation,''),COALESCE(d.thread,''),COALESCE(d.quote,''),COALESCE(d.checked,0),i.state FROM messages m JOIN issues i ON i.id=m.issue LEFT JOIN ding_links d ON d.message=m.id WHERE m.source='ding' AND m.external=?", e.External).Scan(&group, &thread, &quote, &checked, &state)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if state == "archived" {
		return nil
	}
	if group != "" && e.Ding.conversation != "" && e.Ding.conversation != group {
		return fail("点名所属群不匹配")
	}
	if !force && checked > 0 && now()-checked < 90000 && (e.Thread == "" || e.Thread == thread) && (e.Reply == "" || e.Reply == quote) {
		return nil
	}
	if group != "" {
		e.Ding.conversation = group
	}
	if thread != "" {
		e.Thread = thread
	}
	if quote != "" {
		e.Reply = quote
		if e.Ding.quote != nil && e.Ding.quote.External != quote {
			e.Ding.quote = nil
		}
	}
	lookup, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	enrichDing(lookup, &e, force || thread == "")
	if ctx.Err() != nil {
		return ctx.Err()
	}
	_, err = s.ingest(e, 0)
	return err
}

// Refresh just one existing mention. IDs are recovered from the inbox, never
// accepted as arbitrary DingTalk identifiers from a caller or model.
func (s *Server) refreshDing(ctx context.Context, issue, entry int64) error {
	return s.refreshDingMention(ctx, issue, entry, true)
}

func (s *Server) refreshDingMention(ctx context.Context, issue, entry int64, manual bool) error {
	if !s.settings().Ding || s.demo {
		return fail("请先启用钉钉")
	}
	var e Event
	e.Source = "ding"
	e.Ding = &dingLinks{}
	err := s.db.QueryRow("SELECT m.external,m.sender,m.body,m.at FROM messages m JOIN issues i ON i.id=m.issue WHERE m.id=? AND m.issue=? AND m.source='ding' AND i.state!='archived'", entry, issue).Scan(&e.External, &e.Sender, &e.Body, &e.At)
	if err != nil {
		return err
	}
	return s.receiveDing(ctx, e, manual)
}

func (s *Server) syncDingThreads(ctx context.Context) error {
	// Round-robin across open topics. Never enumerate a conversation timeline.
	rows, err := s.db.QueryContext(ctx, "SELECT m.issue,MAX(m.id) FROM ding_links d JOIN messages m ON m.id=d.message JOIN issues i ON i.id=m.issue WHERE d.thread!='' AND d.conversation!='' AND i.state!='archived' GROUP BY m.issue,d.conversation,d.thread HAVING MAX(d.checked)<? ORDER BY MAX(d.checked) LIMIT 8", now()-90000)
	if err != nil {
		return err
	}
	var pending [][2]int64
	for rows.Next() {
		var record [2]int64
		if err = rows.Scan(&record[0], &record[1]); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, record)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, p := range pending {
		if err = s.refreshDingMention(ctx, p[0], p[1], false); err != nil && err != sql.ErrNoRows {
			return err
		}
	}
	return nil
}
