package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeDing(t *testing.T) *Server {
	t.Helper()
	s := inbox(t)
	s.config.Ding = true
	bin := t.TempDir()
	t.Setenv("DING_CALLS", filepath.Join(bin, "calls"))
	t.Setenv("PATH", bin)
	script := `#!/bin/sh
set -eu
echo "$*" >> "$DING_CALLS"
case "$1 $2" in
  'chat +at-me')
    echo '{"data":{"messages":[{"messageId":"trigger","conversationId":"group","createTime":1780000000000,"text":"@owner help"}]}}'
    ;;
  'chat +messages-mget')
    test "$3" = --msg-ids && test "$5" = --no-reactions && test "$6" = --no-threads || exit 2
    case "$4" in
      trigger) echo '{"messages":[{"conversationId":"group","messageId":"trigger","threadId":"topic","quotedMessage":{"messageId":"quote"}}]}' ;;
      quote) echo '{"messages":[{"messageId":"extra","text":"UNRELATED"},{"conversationId":"group","messageId":"quote","text":"quoted original token=hidden","sender":"Alex","quotedMessage":{"messageId":"other"}}]}' ;;
      plain) echo '{"messages":[{"conversationId":"group","messageId":"plain","text":"see above"}]}' ;;
      blocked) echo "permission denied" >&2;exit 1 ;;
      foreign) echo '{"messages":[{"conversationId":"elsewhere","messageId":"foreign","text":"UNRELATED"}]}' ;;
      *) exit 2 ;;
    esac ;;
  'chat +thread-replies')
    test "$3" = --group && test "$4" = group && test "$5" = --thread-id && test "$6" = topic || exit 3
    echo '{"conversationId":"group","threadId":"topic","replies":[{"messageId":"trigger","text":"already present"},{"messageId":"quote","text":"same quote"},{"messageId":"different","threadId":"another","text":"UNRELATED"},{"messageId":"outside","conversationId":"outside","text":"UNRELATED"},{"messageId":"r1","text":"first reply TST-90","createTime":"2026-05-20 12:30:00"},{"messageId":"r1","text":"duplicate"}'${NEW_REPLY:-}']}'
    ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "dws"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDingContextBoundariesAndContinuation(t *testing.T) {
	s := fakeDing(t)
	ctx := context.Background()
	e := dingEvent(object{"data": object{"message_id": "trigger", "conversation_id": "group", "content": "@owner please take a look"}})
	if err := s.receiveDing(ctx, e, false); err != nil {
		t.Fatal(err)
	}
	r, err := s.claim()
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.detail(r.Issue)
	if err != nil || len(d.Messages) != 3 || len(d.Runs) != 1 || d.Key != "" || d.Sources != "ding" {
		t.Fatal(d, err)
	}
	p := prompt(d, r, Project{})
	if !strings.Contains(p, "quoted original") || !strings.Contains(p, "first reply") || strings.Contains(p, "UNRELATED") || strings.Contains(p, "hidden") || strings.Contains(p, "duplicate") {
		t.Fatal(p)
	}
	if err = s.finish(r, "report", nil); err != nil {
		t.Fatal(err)
	}
	if err = s.refreshDing(ctx, d.ID, d.Messages[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.claim(); err != sql.ErrNoRows {
		t.Fatal("duplicate investigation", err)
	}
	t.Setenv("NEW_REPLY", `,{"messageId":"new","text":"fresh evidence"}`)
	if _, err = s.db.Exec("UPDATE ding_links SET checked=0"); err != nil {
		t.Fatal(err)
	}
	if err = s.syncDingThreads(ctx); err != nil {
		t.Fatal(err)
	}
	run, err := s.claim()
	if err != nil || run.Issue != d.ID {
		t.Fatal(run, err)
	}
	after, err := s.detail(d.ID)
	if err != nil || after.Session != d.Session || len(after.Messages) != 5 || len(after.Runs) != 2 || !strings.Contains(after.Messages[4].Body, "fresh evidence") {
		t.Fatal(after, err)
	}
	calls, _ := os.ReadFile(os.Getenv("DING_CALLS"))
	for _, line := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
		if !strings.HasPrefix(line, "chat +messages-mget --msg-ids trigger ") && !strings.HasPrefix(line, "chat +messages-mget --msg-ids quote ") && !strings.HasPrefix(line, "chat +thread-replies --group group --thread-id topic ") {
			t.Fatal("out of scope", line)
		}
	}
}

func TestDingUnlinkedAndNoAccess(t *testing.T) {
	s := fakeDing(t)
	ctx := context.Background()
	for _, id := range []string{"plain", "blocked"} {
		e := dingEvent(object{"messageId": id, "conversationId": "group", "text": "see above"})
		if err := s.receiveDing(ctx, e, false); err != nil {
			t.Fatal(err)
		}
	}
	for n, expect := range []string{"没有明确引用", "授权"} {
		d, err := s.detail(int64(n + 1))
		if err != nil || len(d.Messages) != 1 || !strings.Contains(d.Messages[0].ContextStatus, expect) {
			t.Fatal(d, err)
		}
	}
	calls, _ := os.ReadFile(os.Getenv("DING_CALLS"))
	if strings.Count(string(calls), "+messages-mget") != 2 || strings.Count(string(calls), "\n") != 2 {
		t.Fatal("unrelated query", string(calls))
	}
}

func TestDingHistoryAndStreamOverlap(t *testing.T) {
	s := fakeDing(t)
	ctx := context.Background()
	if err := s.mentions(ctx, s.settings(), 1779999999000); err != nil {
		t.Fatal(err)
	}
	e := dingEvent(object{"message_id": "trigger", "conversation_id": "group", "content": "@owner help"})
	if err := s.receiveDing(ctx, e, false); err != nil {
		t.Fatal(err)
	}
	r, err := s.claim()
	if err != nil {
		t.Fatal(err)
	}
	before, err := s.detail(r.Issue)
	if err != nil || len(before.Messages) != 3 || before.Messages[0].At != 1780000000000 {
		t.Fatal(before, err)
	}
	if err = s.finish(r, "report", nil); err != nil {
		t.Fatal(err)
	}
	// The reply was already included as evidence before its own mention arrived.
	reply := dingEvent(object{"message_id": "r1", "thread_id": "topic", "conversation_id": "group", "content": "first reply TST-90"})
	if err = s.receiveDing(ctx, reply, false); err != nil {
		t.Fatal(err)
	}
	after, err := s.detail(r.Issue)
	if err != nil || len(after.Messages) != 4 || after.Messages[2].Source != "ding" || after.Messages[2].ID != before.Messages[2].ID || len(after.Runs) != 1 {
		t.Fatal(after, err)
	}
	if _, err = s.claim(); err != sql.ErrNoRows {
		t.Fatal("re-delivery triggered another run", err)
	}
}

func TestDingStructuredIDsAndThreadIsolation(t *testing.T) {
	s := fakeDing(t)
	ctx := context.Background()
	for _, value := range []any{"a,b", "a\nb", "a b", "0", object{"text": "other"}} {
		if dingID(object{"id": value}, "id") != "" {
			t.Fatal("accepted non-scalar or ambiguous ID")
		}
	}
	if _, err := lookupDing(ctx, "trigger,foreign", "group"); err == nil {
		t.Fatal("batch lookup accepted")
	}
	if _, err := os.Stat(os.Getenv("DING_CALLS")); !os.IsNotExist(err) {
		t.Fatal("unexpected lookup")
	}
	for i, group := range []string{"group", "other"} {
		e := dingEvent(object{"messageId": group, "conversationId": group, "threadId": "topic",
			"text": object{"content": "mention"}, "createTime": json.Number("1780000000000")})
		if err := s.receiveDing(ctx, e, false); err != nil {
			t.Fatal(err)
		}
		d, err := s.detail(int64(i + 1))
		if err != nil || d.Messages[0].At != 1780000000000 || d.Messages[0].Body != "mention" || (i == 1 && len(d.Messages) != 1) {
			t.Fatal(d, err)
		}
	}
}

func TestDingBackfillAndInlineQuote(t *testing.T) {
	s := fakeDing(t)
	ctx := context.Background()
	id, err := s.ingest(Event{External: "trigger", Source: "ding", Body: "look"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.claim()
	if err != nil {
		t.Fatal(err)
	}
	if err = s.finish(run, "report", nil); err != nil {
		t.Fatal(err)
	}
	before, _ := s.detail(id)
	h := s.handler(ctx)
	call := func(path, body string, authenticated bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if authenticated {
			login := httptest.NewRequest("POST", "/api/login", strings.NewReader(fmt.Sprintf(`{"Password":%q}`, s.auth.password)))
			login.Header.Set("Content-Type", "application/json")
			resp := httptest.NewRecorder()
			h.ServeHTTP(resp, login)
			req.AddCookie(resp.Result().Cookies()[0])
		}
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		return out
	}
	body := fmt.Sprintf(`{"Action":"ding-context","ID":%d,"Target":%d}`, id, before.Messages[0].ID)
	if resp := call("/api/action", body, false); resp.Code != 401 {
		t.Fatal("unauthenticated lookup", resp.Code)
	}
	if resp := call("/api/action", body, true); resp.Code != 200 {
		t.Fatal(resp.Code, resp.Body.String())
	}
	after, err := s.detail(id)
	if err != nil || len(after.Messages) != 4 || len(after.Runs) != 2 || before.Session != after.Session {
		t.Fatal(after, err)
	}
	if err = s.refreshDing(ctx, id+1, before.Messages[0].ID); err == nil {
		t.Fatal("arbitrary anchor accepted")
	}
	if err = s.action(id, 0, "archive"); err != nil {
		t.Fatal(err)
	}
	if err = s.refreshDing(ctx, id, before.Messages[0].ID); err == nil {
		t.Fatal("archived issue was reopened")
	}
	inline := dingEvent(object{"message_id": "new", "conversation_id": "g", "content": "please help", "quoted_message": object{"message_id": "base", "content": "original"}})
	if err = s.receiveDing(ctx, inline, false); err != nil {
		t.Fatal(err)
	}
	item, err := s.detail(id + 1)
	if err != nil || len(item.Messages) != 2 || !strings.Contains(item.Messages[1].Body, "original") {
		t.Fatal(item, err)
	}
	if _, err = lookupDing(ctx, "foreign", "group"); err == nil {
		t.Fatal("cross-conversation result accepted")
	}
}
