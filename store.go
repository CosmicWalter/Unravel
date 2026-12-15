package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type Server struct {
	db                                              *sql.DB
	dir, sources, agentURL, agentPassword, relayKey string
	demo                                            bool
	engine                                          AgentEngine
	mu                                              sync.Mutex
	active                                          int64
	cancel                                          context.CancelFunc
	configMu                                        sync.RWMutex
	config                                          Settings
	channelsMu                                      sync.Mutex
	connectors                                      context.CancelFunc
	status                                          map[string]Health
	qr                                              map[string]string
	loggingIn                                       map[string]bool
	importMu                                        sync.Mutex
	syncMu                                          sync.Mutex
	dingMu                                          sync.Mutex
	auth                                            *Auth
}

type Health struct {
	State, Detail string
	Updated       int64
}
type Settings struct {
	Projects                                      []Project
	Devices                                       []Device
	JiraURL, JiraUser, JiraPassword, JiraProjects string
	Jira, Ding, Mail, WeChat                      bool
	WeChatOCR                                     bool
	Mailbox, MailRules, WeChatUser                string
	IMAPHost, IMAPPassword                        string
	Endpoint, Model, APIKey                       string
}
type Project struct{ Name, Match, Kind, Repository, Ref, User, Password, Rules, Knowledge string }
type Device struct {
	Name, URL, Header, Token, Host, HostKey, User, Password, LogPath string
}
type Event struct {
	Source, External, Thread, Reply, Title, Body, Sender, Project, Link, Key string
	At                                                                       int64
	Passive                                                                  bool
	Ding                                                                     *dingLinks
}
type Issue struct {
	ID                                                   int64
	Title, Project, Key, State, Session, Revision, Error string
	Updated                                              int64
	Sources                                              string
}
type Entry struct {
	ID, At                     int64
	Source, Sender, Body, Link string
	ContextStatus              string
}
type Run struct {
	ID, Issue, Through, Started, Ended         int64
	State, Progress, Revision, PromptID, Error string
}
type Detail struct {
	Issue
	Messages []Entry
	Runs     []Run
}
type record interface{ Scan(...any) error }

func now() int64 { return time.Now().UnixMilli() }

func nonce() string {
	b := make([]byte, 16)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b)
}

func digest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

func fail(s string) error { return errors.New(s) }

func (s *Server) settings() Settings { s.configMu.RLock(); defer s.configMu.RUnlock(); return s.config }

func (s *Server) health(name, state, detail string) {
	s.channelsMu.Lock()
	defer s.channelsMu.Unlock()
	s.status[name] = Health{state, detail, now()}
}

func (s *Server) open() error {
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	s.qr = map[string]string{}
	s.loggingIn = map[string]bool{}
	s.status = map[string]Health{}
	db, err := sql.Open("sqlite", filepath.Join(s.dir, "inbox.db"))
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	s.db = db
	_, err = db.Exec(`
 PRAGMA journal_mode=WAL;
 PRAGMA foreign_keys=ON;
 PRAGMA busy_timeout=6000;
 CREATE TABLE IF NOT EXISTS kv(k TEXT PRIMARY KEY,v TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS issues(
 id INTEGER PRIMARY KEY, title TEXT, project TEXT, ticket TEXT, state TEXT, session TEXT DEFAULT '',
 revision TEXT DEFAULT '', error TEXT DEFAULT '', updated INTEGER, merged INTEGER);
 CREATE TABLE IF NOT EXISTS routes(k TEXT PRIMARY KEY,issue INTEGER REFERENCES issues);
 CREATE TABLE IF NOT EXISTS messages(id INTEGER PRIMARY KEY,issue INTEGER REFERENCES issues,
 source TEXT,external TEXT,sender TEXT,body TEXT,link TEXT,at INTEGER,UNIQUE(source,external));
 CREATE INDEX IF NOT EXISTS byissue ON messages(issue,id);
 CREATE TABLE IF NOT EXISTS ding_links(
 message INTEGER PRIMARY KEY REFERENCES messages(id), conversation TEXT NOT NULL,
 thread TEXT NOT NULL, quote TEXT NOT NULL, status TEXT NOT NULL, checked INTEGER NOT NULL);
 CREATE INDEX IF NOT EXISTS ding_checked ON ding_links(checked);
 CREATE TABLE IF NOT EXISTS runs(id INTEGER PRIMARY KEY,issue INTEGER REFERENCES issues,
 through INTEGER DEFAULT 0,started INTEGER DEFAULT 0,ended INTEGER DEFAULT 0,state TEXT,progress TEXT DEFAULT '',
 revision TEXT DEFAULT '',prompt TEXT UNIQUE,error TEXT DEFAULT '');
 CREATE UNIQUE INDEX IF NOT EXISTS one_pending ON runs(issue) WHERE state='queued';
 UPDATE runs SET state='resuming' WHERE state='running';
 UPDATE issues SET state='queued' WHERE state='running';`)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(s.dir, "private.json"))
	if os.IsNotExist(err) {
		s.config.Projects = []Project{{Name: "Default", Kind: "none"}}
		return nil
	}
	if err != nil {
		return err
	}
	if err = json.Unmarshal(data, &s.config); err != nil {
		return err
	}
	return validate(s.config)
}

func (s *Server) get(k string) string {
	var v string
	_ = s.db.QueryRow("SELECT v FROM kv WHERE k=?", k).Scan(&v)
	return v
}

func (s *Server) put(k, v string) error {
	_, err := s.db.Exec("INSERT OR REPLACE INTO kv VALUES(?,?)", k, v)
	return err
}

func (s *Server) project(name string) Project {
	for _, p := range s.settings().Projects {
		if p.Name == name {
			return p
		}
	}
	return Project{}
}

func matches(text, rules string) bool {
	lower := strings.ToLower(text)
	for _, word := range strings.FieldsFunc(rules, func(r rune) bool { return strings.ContainsRune(",，\n", r) }) {
		if q := strings.ToLower(strings.TrimSpace(word)); q != "" && strings.Contains(lower, q) {
			return true
		}
	}
	return false
}

var ticketPattern = regexp.MustCompile(`\b[A-Z][A-Z0-9_]+-[1-9][0-9]*\b`)
var secretPattern = regexp.MustCompile(`(?i)((?:password|passwd|api[_-]?key|access[_-]?token|secret|authorization|cookie|token)\s*["']?\s*[:=]\s*["']?(?:bearer\s+|basic\s+)?)[^\s&"'<>]+|(?:[a-z]+://)[^/\s:@]+:[^/\s@]+@`)

func scrub(v string) string { return secretPattern.ReplaceAllString(v, "${1}[redacted]") }

func (s *Server) route(e *Event) []string {
	cfg := s.settings()
	content := e.Title + " " + e.Body
	if e.Key == "" {
		keys := ticketPattern.FindAllString(content, -1)
		if len(keys) > 0 {
			e.Key = keys[0]
			for _, k := range keys {
				if k != e.Key {
					e.Key = ""
					break
				}
			}
		}
	}
	if e.Project == "" {
		e.Project = cfg.Projects[0].Name
		for _, p := range cfg.Projects {
			if matches(content+" "+e.Sender+" "+e.Key, p.Match) {
				e.Project = p.Name
				break
			}
		}
	}
	var keys []string
	if e.Key != "" {
		keys = append(keys, "ticket:"+e.Key)
	}
	if e.Thread != "" {
		thread := e.Thread
		if e.Ding != nil {
			thread = digest(e.Ding.conversation + "\x00" + thread)
		}
		if e.Ding == nil || e.Ding.conversation != "" {
			keys = append(keys, e.Source+":thread:"+thread)
		}
	}
	if e.Reply != "" {
		keys = append(keys, e.Source+":id:"+e.Reply)
	}
	return append(keys, e.Source+":id:"+e.External)
}

func enqueue(tx *sql.Tx, id int64) error {
	if _, err := tx.Exec("INSERT OR IGNORE INTO runs(issue,state,prompt) VALUES(?,'queued',?)", id, "msg_"+nonce()); err != nil {
		return err
	}
	_, err := tx.Exec("UPDATE issues SET state=CASE WHEN state='running' THEN state ELSE 'queued' END,error='',updated=? WHERE id=?", now(), id)
	return err
}

func (s *Server) ingest(e Event, id int64) (int64, error) {
	e.Body = strings.TrimSpace(scrub(e.Body))
	e.Title = clip(strings.TrimSpace(scrub(e.Title)), 190)
	if e.Body == "" || e.External == "" || e.Source == "" {
		return 0, fail("消息缺少正文或标识")
	}
	if e.Title == "" {
		e.Title = clip(e.Body, 100)
	}
	if e.At == 0 {
		e.At = now()
	}
	keys := s.route(&e)
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var seen int64
	err = tx.QueryRow("SELECT issue FROM messages WHERE source=? AND external=?", e.Source, e.External).Scan(&seen)
	if err == nil {
		if e.Ding == nil {
			return seen, nil
		}
		return persistDing(tx, seen, e, false, keys)
	}
	if err != sql.ErrNoRows {
		return 0, err
	}
	if id == 0 {
		for _, k := range keys {
			err = tx.QueryRow("SELECT issue FROM routes WHERE k=?", k).Scan(&id)
			if err == nil {
				break
			}
			if err != sql.ErrNoRows {
				return 0, err
			}
		}
	}
	if id == 0 {
		if e.Passive {
			return 0, nil
		}
		result, err := tx.Exec("INSERT INTO issues(title,project,ticket,state,updated) VALUES(?,?,?,'queued',?)", e.Title, e.Project, e.Key, now())
		if err != nil {
			return 0, err
		}
		id, _ = result.LastInsertId()
	} else {
		var project, ticket string
		if err = tx.QueryRow("SELECT project,ticket FROM issues WHERE id=? AND merged IS NULL", id).Scan(&project, &ticket); err != nil {
			return 0, err
		}
		if ticket == "" && e.Key != "" {
			if _, err = tx.Exec("UPDATE issues SET ticket=? WHERE id=?", e.Key, id); err != nil {
				return 0, err
			}
		}
	}
	for _, k := range keys {
		if _, err = tx.Exec("INSERT OR IGNORE INTO routes VALUES(?,?)", k, id); err != nil {
			return 0, err
		}
	}
	if e.Ding != nil {
		promoted, err := promoteDing(tx, id, e)
		if err != nil {
			return 0, err
		}
		if promoted {
			return persistDing(tx, id, e, false, keys)
		}
	}
	if _, err = tx.Exec("INSERT INTO messages(issue,source,external,sender,body,link,at) VALUES(?,?,?,?,?,?,?)", id, e.Source, e.External, e.Sender, clip(e.Body, 128000), e.Link, e.At); err != nil {
		return 0, err
	}
	if e.Ding != nil {
		return persistDing(tx, id, e, true, keys)
	}
	if !e.Passive {
		if err = enqueue(tx, id); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

const issueSQL = `SELECT id,title,project,ticket,state,session,revision,error,updated,
 COALESCE((SELECT group_concat(DISTINCT source) FROM messages WHERE issue=issues.id AND source NOT IN ('agent','device','note','ding-context')),'note') FROM issues`

func scanIssue(row record) (i Issue, err error) {
	err = row.Scan(&i.ID, &i.Title, &i.Project, &i.Key, &i.State, &i.Session, &i.Revision, &i.Error, &i.Updated, &i.Sources)
	return
}

func (s *Server) list() ([]Issue, error) {
	rows, err := s.db.Query(issueSQL + " WHERE merged IS NULL ORDER BY updated DESC,id DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Issue{}
	for rows.Next() {
		i, err := scanIssue(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func (s *Server) detail(id int64) (d Detail, err error) {
	d.Issue, err = scanIssue(s.db.QueryRow(issueSQL+" WHERE id=? AND merged IS NULL", id))
	if err != nil {
		return
	}
	rows, err := s.db.Query("SELECT id,at,source,sender,body,link,COALESCE(d.status,'') FROM messages m LEFT JOIN ding_links d ON d.message=m.id WHERE m.issue=? ORDER BY id", id)
	if err != nil {
		return
	}
	for rows.Next() {
		var m Entry
		if err = rows.Scan(&m.ID, &m.At, &m.Source, &m.Sender, &m.Body, &m.Link, &m.ContextStatus); err != nil {
			rows.Close()
			return
		}
		d.Messages = append(d.Messages, m)
	}
	if err = rows.Close(); err != nil {
		return
	}
	rows, err = s.db.Query("SELECT id,issue,through,started,ended,state,progress,revision,prompt,error FROM runs WHERE issue=? ORDER BY id DESC LIMIT 25", id)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var r Run
		if err = rows.Scan(&r.ID, &r.Issue, &r.Through, &r.Started, &r.Ended, &r.State, &r.Progress, &r.Revision, &r.PromptID, &r.Error); err != nil {
			return
		}
		d.Runs = append(d.Runs, r)
	}
	return d, rows.Err()
}

func (s *Server) action(id, target int64, action string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var state, project string
	if err = tx.QueryRow("SELECT state,project FROM issues WHERE id=? AND merged IS NULL", id).Scan(&state, &project); err != nil {
		return err
	}
	switch action {
	case "retry":
		if state == "running" {
			return fail("排查正在运行")
		}
		err = enqueue(tx, id)
	case "archive", "stop":
		if action == "archive" && state == "running" {
			return fail("请先停止排查")
		}
		if _, err = tx.Exec("UPDATE runs SET state='stopped',ended=? WHERE issue=? AND state IN ('queued','running','resuming')", now(), id); err != nil {
			return err
		}
		state = "waiting"
		if action == "archive" {
			state = "archived"
		}
		_, err = tx.Exec("UPDATE issues SET state=?,updated=?,error='' WHERE id=?", state, now(), id)
	case "merge":
		if id == target || state == "running" {
			return fail("无法合并运行中的问题或自身")
		}
		var ok int
		if tx.QueryRow("SELECT 1 FROM issues WHERE id=? AND project=? AND merged IS NULL AND state!='running'", target, project).Scan(&ok) != nil {
			return fail("请选择同项目的空闲问题")
		}
		for _, q := range []string{"UPDATE messages SET issue=? WHERE issue=?", "UPDATE routes SET issue=? WHERE issue=?", "UPDATE issues SET merged=?,state='archived' WHERE id=?"} {
			if _, err = tx.Exec(q, target, id); err != nil {
				return err
			}
		}
		if _, err = tx.Exec("UPDATE runs SET state='stopped',ended=? WHERE issue=? AND state IN ('queued','resuming')", now(), id); err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE runs SET issue=? WHERE issue=?", target, id); err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE issues SET ticket=(SELECT ticket FROM issues WHERE id=?) WHERE id=? AND ticket=''", id, target); err != nil {
			return err
		}
		err = enqueue(tx, target)
	default:
		return fail("不支持的操作")
	}
	if err != nil {
		return err
	}
	if err = tx.Commit(); err == nil && action == "stop" && s.active == id && s.cancel != nil {
		s.cancel()
	}
	return err
}
