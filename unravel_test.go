package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func inbox(t *testing.T) *Server {
	t.Helper()
	root := t.TempDir()
	s := &Server{dir: root, sources: filepath.Join(root, "sources"), auth: &Auth{password: nonce(), tokens: map[string]time.Time{}}}
	if err := s.open(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.db.Close() })
	if err := s.syncProject(context.Background(), s.settings().Projects[0]); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDeliveryConcurrencyAndRecovery(t *testing.T) {
	s := inbox(t)
	first := Event{Source: "ding", Body: "APP-77: unexpected timeout", External: "a"}
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, e := s.ingest(first, 0); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	rows, err := s.list()
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	r, err := s.claim()
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.detail(r.Issue)
	if err != nil || len(d.Runs) != 1 || len(d.Messages) != 1 {
		t.Fatal(d, err)
	}
	if _, err = s.ingest(Event{Source: "jira", Body: "please investigate", Key: "APP-77", External: "notice"}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ingest(Event{Source: "mail", Body: "notification", Key: "APP-77", External: "mail", Passive: true}, 0); err != nil {
		t.Fatal(err)
	}
	if err = s.db.Close(); err != nil {
		t.Fatal(err)
	}
	if err = s.open(); err != nil {
		t.Fatal(err)
	}
	again, err := s.claim()
	if err != nil || again.PromptID != r.PromptID || again.Through != r.Through {
		t.Fatal(again, err)
	}
	if err = s.finish(again, "first", nil); err != nil {
		t.Fatal(err)
	}
	next, err := s.claim()
	if err != nil || next.Issue != r.Issue || next.PromptID == r.PromptID {
		t.Fatal(next, err)
	}
	if err = s.finish(next, "[NEED_INFO] second", nil); err != nil {
		t.Fatal(err)
	}
	result, err := s.detail(r.Issue)
	if err != nil || len(result.Runs) != 2 || len(result.Messages) != 5 || result.State != "waiting" || result.Session != d.Session {
		t.Fatal(result, err)
	}
}

func TestThreadReferenceStopAndMerge(t *testing.T) {
	s := inbox(t)
	add := func(e Event) int64 {
		e.Body = "sample"
		id, err := s.ingest(e, 0)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	one := add(Event{Source: "mail", External: "m1", Thread: "same"})
	two := add(Event{Source: "ding", External: "d1"})
	if one == two || add(Event{Source: "mail", External: "m2", Thread: "same"}) != one || add(Event{Source: "ding", External: "d2", Reply: "d1"}) != two {
		t.Fatal("incorrect routing")
	}
	r, err := s.claim()
	if err != nil {
		t.Fatal(err)
	}
	if err = s.action(r.Issue, 0, "stop"); err != nil {
		t.Fatal(err)
	}
	if err = s.finish(r, "late response", nil); err != nil {
		t.Fatal(err)
	}
	if err = s.action(two, one, "merge"); err != nil {
		t.Fatal(err)
	}
	if add(Event{Source: "ding", External: "d3", Reply: "d1"}) != one {
		t.Fatal("merged reference was lost")
	}
	item, err := s.detail(one)
	if err != nil || len(item.Messages) != 5 {
		t.Fatal(item, err)
	}
	if err = s.action(one, 0, "archive"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.claim(); err == nil {
		t.Fatal("archived job claimed")
	}
}

func TestAccessAndMasking(t *testing.T) {
	s := inbox(t)
	cfg := s.settings()
	cfg.Endpoint = "https://example.invalid/v1"
	cfg.APIKey = nonce()
	cfg.Model = "demo"
	cfg.Devices = []Device{{Name: "dev", URL: "https://example.invalid/status", Token: nonce()}}
	if err := s.save(cfg); err != nil {
		t.Fatal(err)
	}
	h := s.handler(context.Background())
	do := func(method, path, body, origin string, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		return res
	}
	if do("GET", "/api/state", "", "", nil).Code != 401 {
		t.Fatal("unauthenticated")
	}
	session := do("POST", "/api/login", fmt.Sprintf(`{"Password":"%s"}`, s.auth.password), "", nil).Result().Cookies()[0]
	if do("POST", "/api/settings", "{}", "https://other.invalid", session).Code != 403 {
		t.Fatal("cross-site write")
	}
	resp := do("GET", "/api/state", "", "", session)
	if resp.Code != 200 || strings.Contains(resp.Body.String(), cfg.APIKey) || strings.Contains(resp.Body.String(), cfg.Devices[0].Token) {
		t.Fatal("credential exposure")
	}
	public := s.publicSettings()
	if err := s.save(public); err != nil || s.settings().APIKey != cfg.APIKey {
		t.Fatal("masked key not preserved")
	}
	if mode, err := os.Stat(filepath.Join(s.dir, "private.json")); err != nil || mode.Mode().Perm() != 0600 {
		t.Fatal("settings permissions")
	}
}

func TestIssueTrackerAndMentions(t *testing.T) {
	s := inbox(t)
	date := time.Now().Format(time.RFC3339)
	tracker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("write to tracker")
		}
		if strings.HasSuffix(r.URL.Path, "/search") {
			fmt.Fprintf(w, `{"total":1,"issues":[{"key":"APP-42","fields":{"summary":"sync","updated":%q,"created":%q,"assignee":{"name":"someone"}}}]}`, date, date)
			return
		}
		fmt.Fprintf(w, `{"total":2,"comments":[{"id":"1","created":%q,"body":"[~owner] investigate"},{"id":"2","created":%q,"body":"more evidence"}]}`, date, date)
	}))
	defer tracker.Close()
	c := Settings{JiraURL: tracker.URL, JiraProjects: "APP", JiraUser: "owner"}
	for range 2 {
		if err := s.jira(context.Background(), c, 0); err != nil {
			t.Fatal(err)
		}
	}
	d, err := s.detail(1)
	if err != nil || len(d.Messages) != 2 || len(d.Runs) != 1 {
		t.Fatal(d, err)
	}
}

func TestOpenCodeSessionAndReadOnlyScope(t *testing.T) {
	s := inbox(t)
	s.config.APIKey = "sample"
	s.config.Endpoint = "http://example.invalid"
	s.config.Model = "model"
	_, err := s.ingest(Event{Source: "note", External: "new", Body: "check logs"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.claim()
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.detail(run.Issue)
	if err != nil {
		t.Fatal(err)
	}
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/session":
			var req struct {
				ID          string
				Permissions []struct{ Action, Effect string }
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.ID != d.Session || len(req.Permissions) != 4 || req.Permissions[0].Effect != "deny" {
				t.Error("session config")
			}
		case strings.HasSuffix(r.URL.Path, "/message"):
			fmt.Fprintf(w, `{"data":[{"type":"idle"},{"type":"assistant","finish":"stop","content":[{"type":"text","text":"fresh"}]},{"type":"user","id":%q},{"type":"assistant","finish":"stop","content":[{"type":"text","text":"stale"}]}]}`, run.PromptID)
			return
		}
		io.WriteString(w, "{}")
	}))
	defer engine.Close()
	s.agentURL = engine.URL
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	report, err := (OpenCode{s}).Investigate(ctx, d, run, func(string) {})
	if err != nil || report != "fresh" {
		t.Fatal(report, err)
	}
}

func TestCollectorAndDingParsing(t *testing.T) {
	sample := dingEvent(object{"message_id": "m", "content": "hello", "quoted_message": object{"message_id": "quoted"}})
	if sample.Reply != "quoted" || sample.Body != "hello" {
		t.Fatal(sample)
	}
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("id") != "sample&x" || r.URL.Query().Get("k") != "example-token" || r.Method != "GET" {
			t.Error("unsafe interpolation")
		}
		io.WriteString(w, "trace example-token")
	}))
	defer probe.Close()
	result, err := (HTTPProbe{}).Collect(context.Background(), Device{URL: probe.URL + "/status?id={target}", Header: "query:k", Token: "example-token"}, "sample&x")
	if err != nil || strings.Contains(result, "example-token") {
		t.Fatal(result, err)
	}
}
