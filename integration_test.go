package main

import (
	"context"
	"net/http/cgi"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDingMailAndReferences(t *testing.T) {
	s := inbox(t)
	// Mirror both the historical chat response and live event envelope.
	history := dingEvent(object{"messageId": "two", "text": "follow up", "quotedMessage": object{"messageId": "one"}})
	live := dingEvent(object{"data": object{"message_id": "one", "content": "sample"}})
	first, err := s.ingest(live, 0)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.ingest(history, 0)
	if err != nil || second != first {
		t.Fatal(second, err)
	}

	bin := t.TempDir()
	script := `#!/bin/sh
set -eu
case "$1 $2 $3" in
  'mail message search')
    echo '{"result":{"messages":[{"id":"skip","subject":"newsletter"},{"id":"old","subject":"alert","date":1},{"id":"a","subject":"alert APP-22"},{"id":"b","subject":"alert followup","threadId":"same"}],"nextCursor":"$"}}' ;;
  'mail message get')
    case "$7" in
      a) echo '{"message":{"body":"<p>first line</p>","threadId":"same","hasAttachments":true}}' ;;
      b) echo '{"result":{"message":{"body":"more evidence"}}}' ;;
      *) exit 3 ;;
    esac ;;
  'mail attachment list')
    echo '{"attachments":[{"name":"trace.txt","id":"file","size":10},{"name":"skip.pdf","id":"other"}]}' ;;
  'mail attachment download')
    test "$9" = "file"
    echo "trace attached" > "${13}/${11}" ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "dws"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	cfg := Settings{Mail: true, Mailbox: "owner@example.invalid", MailRules: "alert", Jira: true}
	for range 2 {
		if err := s.mail(context.Background(), cfg, 2000); err != nil {
			t.Fatal(err)
		}
	}
	d, err := s.detail(2)
	if err != nil || d.Key != "APP-22" || len(d.Messages) != 2 || !strings.Contains(d.Messages[0].Body, "first line\n附件 trace.txt\ntrace attached") || !strings.Contains(d.Messages[1].Body, "more evidence") {
		t.Fatal(d, err)
	}
}

func TestReadOnlyExports(t *testing.T) {
	for _, kind := range []string{"git", "svn"} {
		t.Run(kind, func(t *testing.T) {
			for _, tool := range []string{kind} {
				if _, err := exec.LookPath(tool); err != nil {
					t.Skip(tool + " unavailable")
				}
			}
			s := inbox(t)
			parent := t.TempDir()
			repo := filepath.Join(parent, "repo")
			tree := filepath.Join(parent, "tree")
			if err := os.Mkdir(tree, 0700); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"example.go", ".env", "opencode.json", "AGENTS.md", "sample.pem"} {
				if err := os.WriteFile(filepath.Join(tree, name), []byte("sample"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink("example.go", filepath.Join(tree, "link")); err != nil {
				t.Fatal(err)
			}
			run := func(args ...string) string {
				t.Helper()
				cmd := exec.Command(args[0], args[1:]...)
				cmd.Dir = tree
				cmd.Env = []string{"HOME=" + parent, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "LC_ALL=C"}
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatal(args[0], err, string(out))
				}
				return strings.TrimSpace(string(out))
			}
			p := Project{Name: "Sample", Kind: kind}
			want := "r1"
			if kind == "git" {
				run("git", "init", "-q")
				run("git", "add", "--all")
				run("git", "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "sample")
				want = run("git", "rev-parse", "HEAD")
				run("git", "clone", "--bare", ".", repo)
				backend := filepath.Join(run("git", "--exec-path"), "git-http-backend")
				if _, err := os.Stat(backend); err != nil {
					t.Skip("git-http-backend unavailable")
				}
				server := httptest.NewServer(&cgi.Handler{Path: backend, Env: []string{"GIT_PROJECT_ROOT=" + parent, "GIT_HTTP_EXPORT_ALL=1"}})
				defer server.Close()
				p.Repository = server.URL + "/repo"
			} else {
				if _, err := exec.LookPath("svnadmin"); err != nil {
					t.Skip("svnadmin unavailable")
				}
				run("svnadmin", "create", repo)
				p.Repository = (&url.URL{Scheme: "file", Path: repo}).String()
				run("svn", "import", "-q", "-m", "sample", tree, p.Repository)
			}
			if err := s.syncProject(context.Background(), p); err != nil {
				t.Fatal(err)
			}
			if got := s.revision(p); got != want {
				t.Fatalf("revision %s, want %s", got, want)
			}
			list, err := os.ReadDir(s.sourcePath(p))
			if err != nil || len(list) != 2 || list[1].Name() != "example.go" {
				t.Fatal(list, err)
			}
			p.Ref = "changed"
			if s.revision(p) != "" {
				t.Fatal("stale revision after changing source")
			}
		})
	}
}

func TestMaskedCredentialsAreBoundToDestination(t *testing.T) {
	s := inbox(t)
	c := s.settings()
	c.Endpoint = "https://model.example.invalid/v1"
	c.APIKey = nonce()
	c.Model = "demo"
	if err := s.save(c); err != nil {
		t.Fatal(err)
	}
	edited := s.publicSettings()
	edited.Endpoint = "https://other.example.invalid/v1"
	if s.save(edited) == nil || s.settings().Endpoint != c.Endpoint {
		t.Fatal("secret reused for a different destination")
	}
}

func TestChannelDiagnostics(t *testing.T) {
	if got := jiraRoot("https://example.invalid/sub/secure/Dashboard.jspa?foo=1#ignored"); got != "https://example.invalid/sub" {
		t.Fatal(got)
	}
	err := dwsError([]string{"mail", "message", "search", "--email", "owner@example.invalid"}, "permission denied for owner@example.invalid")
	if strings.Contains(err.Error(), "@") || !strings.Contains(err.Error(), "授权") {
		t.Fatal(err)
	}
}
