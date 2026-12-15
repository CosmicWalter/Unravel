package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

//go:embed web/dist
var assets embed.FS

type Auth struct {
	mu       sync.Mutex
	password string
	tokens   map[string]time.Time
	failed   int
	reset    time.Time
}

func equal(a, b string) bool { return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func (a *Auth) check(w http.ResponseWriter, r *http.Request) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	cookie, _ := r.Cookie("unravel")
	if r.URL.Path == "/api/login" && r.Method == "POST" {
		if time.Now().After(a.reset) {
			a.failed = 0
			a.reset = time.Now().Add(time.Minute)
		}
		if a.failed >= 10 {
			http.Error(w, "请稍候再登录", 429)
			return false
		}
		var input struct{ Password string }
		if json.NewDecoder(r.Body).Decode(&input) != nil || !equal(a.password, input.Password) {
			a.failed++
			http.Error(w, "访问密码错误", 401)
			return false
		}
		for k, t := range a.tokens {
			if t.Before(time.Now()) {
				delete(a.tokens, k)
			}
		}
		token := nonce() + nonce()
		a.tokens[token] = time.Now().Add(24 * time.Hour)
		http.SetCookie(w, &http.Cookie{Name: "unravel", Value: token, Path: "/", HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode, MaxAge: 86400})
		send(w, object{"ok": true}, nil)
		return false
	}
	if cookie == nil || time.Now().After(a.tokens[cookie.Value]) {
		http.Error(w, "请登录", 401)
		return false
	}
	if r.URL.Path == "/api/logout" && r.Method == "POST" {
		delete(a.tokens, cookie.Value)
		send(w, object{"ok": true}, nil)
		return false
	}
	return true
}

func send(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		code := 400
		detail := scrub(err.Error())
		if err == sql.ErrNoRows {
			code = 404
			detail = "找不到记录"
		}
		var pathError *os.PathError
		if errors.As(err, &pathError) || strings.HasPrefix(detail, "SQL") {
			code = 500
			detail = "存储操作失败"
		}
		w.WriteHeader(code)
		v = object{"error": clip(detail, 350)}
	}
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) handler(ctx context.Context) http.Handler {
	mux := http.NewServeMux()
	web, _ := fs.Sub(assets, "web/dist")
	mux.Handle("/", http.FileServer(http.FS(web)))
	mux.HandleFunc("GET /api/issues", func(w http.ResponseWriter, r *http.Request) { v, e := s.list(); send(w, v, e) })
	mux.HandleFunc("POST /api/chat/ocr", func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			send(w, nil, fail("无法读取截图，单张上限为 8 MiB"))
			return
		}
		text, err := recognize(r.Context(), data)
		send(w, object{"text": text}, err)
	})
	mux.HandleFunc("GET /api/issues/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		v, e := s.detail(id)
		send(w, v, e)
	})
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		cfg := s.publicSettings()
		versions := map[string]string{}
		for _, p := range cfg.Projects {
			versions[p.Name] = s.revision(p)
		}
		s.channelsMu.Lock()
		defer s.channelsMu.Unlock()
		qr := map[string]string{}
		for k, link := range s.qr {
			qr[k] = digest(link)
		}
		send(w, object{"settings": cfg, "status": s.status, "qr": qr, "revisions": versions, "demo": s.demo}, nil)
	})
	mux.HandleFunc("GET /api/qr/{id}", func(w http.ResponseWriter, r *http.Request) {
		s.channelsMu.Lock()
		value := s.qr[r.PathValue("id")]
		s.channelsMu.Unlock()
		if value == "" {
			http.NotFound(w, r)
			return
		}
		png, err := qrcode.Encode(value, qrcode.Medium, 256)
		if err != nil {
			send(w, nil, err)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	})
	mux.HandleFunc("POST /api/settings", func(w http.ResponseWriter, r *http.Request) {
		if s.demo {
			send(w, nil, fail("演示模式仅使用模拟数据"))
			return
		}
		var c Settings
		if json.NewDecoder(r.Body).Decode(&c) != nil {
			send(w, nil, fail("设置格式错误"))
			return
		}
		err := s.save(c)
		if err == nil {
			for _, p := range c.Projects {
				if p.Kind == "none" {
					_ = os.MkdirAll(s.sourcePath(p), 0755)
				}
			}
			s.connect(ctx)
		}
		send(w, s.publicSettings(), err)
	})
	mux.HandleFunc("POST /api/action", func(w http.ResponseWriter, r *http.Request) {
		var a struct {
			ID, Target                                            int64
			Action, Title, Body, Project, Device, Filter, Channel string
			Days                                                  int
		}
		if json.NewDecoder(r.Body).Decode(&a) != nil {
			send(w, nil, fail("请求格式错误"))
			return
		}
		var err error
		switch a.Action {
		case "ding-context":
			err = s.refreshDing(r.Context(), a.ID, a.Target)
		case "chat":
			a.ID, err = s.importChat(a.ID, a.Project, a.Title, a.Body)
		case "message":
			if a.Project != "" && s.project(a.Project).Name == "" {
				err = fail("找不到项目")
				break
			}
			a.ID, err = s.ingest(Event{Title: a.Title, Project: a.Project, Body: a.Body, Source: "note", Sender: "我", External: nonce()}, a.ID)
		case "collect":
			err = s.collect(r.Context(), a.ID, a.Device, a.Filter)
		case "import":
			err = s.backfill(r.Context(), a.Channel, a.Days)
		case "login":
			if s.demo || (a.Channel != "ding" && a.Channel != "wechat") {
				err = fail("登录不可用")
				break
			}
			go s.login(ctx, a.Channel)
		case "sync":
			p := s.project(a.Project)
			s.health("source:"+p.Name, "busy", "正在同步源码")
			go func() {
				if e := s.syncProject(ctx, p); e != nil {
					s.health("source:"+p.Name, "error", e.Error())
				} else {
					s.health("source:"+p.Name, "ok", "同步完成")
				}
			}()
		case "test":
			err = s.checkModel(r.Context())
			if err == nil {
				s.health("model", "ok", "模型及 OpenCode 可达")
			} else {
				s.health("model", "error", err.Error())
			}
		default:
			err = s.action(a.ID, a.Target, a.Action)
			if err == nil && a.Action == "merge" {
				a.ID = a.Target
			}
		}
		send(w, object{"id": a.ID}, err)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			limit := int64(2 << 20)
			contentType := "application/json"
			if r.URL.Path == "/api/chat/ocr" {
				limit = maxScreenshot
				contentType = "application/octet-stream"
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			if r.Method != "GET" {
				scheme := "https"
				if r.TLS == nil {
					scheme = "http"
				}
				if origin := r.Header.Get("Origin"); (origin != "" && origin != scheme+"://"+r.Host) || strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0]) != contentType {
					http.Error(w, "请求来源无效", 403)
					return
				}
			}
			if !s.auth.check(w, r) {
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) checkModel(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	c := s.settings()
	if c.APIKey == "" {
		return fail("请先保存模型设置")
	}
	if err := (OpenCode{s}).call(ctx, "GET", "provider", nil, nil); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(c.Endpoint, "/")+"/models", nil)
	if err != nil {
		return fail("模型地址无效")
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	resp, err := safeHTTP.Do(req)
	if err != nil {
		return fail("模型服务连接失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("模型服务 HTTP %d", resp.StatusCode)
	}
	var result struct{ Data []struct{ ID string } }
	if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&result) == nil {
		for _, m := range result.Data {
			if m.ID == c.Model {
				return nil
			}
		}
	}
	return fail("服务未列出所选模型")
}

// The local model relay keeps upstream credentials out of the agent's filesystem.
func (s *Server) relay(w http.ResponseWriter, r *http.Request) {
	if !equal("Bearer "+s.relayKey, r.Header.Get("Authorization")) {
		http.Error(w, "Unauthorized", 401)
		return
	}
	c := s.settings()
	if c.APIKey == "" {
		http.Error(w, "Model is not configured", 503)
		return
	}
	var suffix string
	switch r.URL.Path {
	case "/v1/chat/completions":
		suffix = "/chat/completions"
	case "/v1/responses":
		suffix = "/responses"
	default:
		http.NotFound(w, r)
		return
	}
	var data map[string]json.RawMessage
	if r.Method != "POST" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&data) != nil || data == nil {
		http.Error(w, "Invalid request", 400)
		return
	}
	data["model"], _ = json.Marshal(c.Model)
	body, _ := json.Marshal(data)
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(c.Endpoint, "/")+suffix, bytes.NewReader(body))
	if err != nil {
		http.Error(w, "Bad gateway", 502)
		return
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", r.Header.Get("Accept"))
	resp, err := safeHTTP.Do(req)
	if err != nil {
		http.Error(w, "Bad gateway", 502)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		s.health("model", "error", fmt.Sprintf("模型 HTTP %d", resp.StatusCode))
		http.Error(w, "Upstream rejected request", resp.StatusCode)
		return
	}
	s.health("model", "ok", "模型已响应")
	w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
	buf := make([]byte, 8192)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, e := w.Write(buf[:n]); e != nil {
				return
			}
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

func main() {
	var s Server
	bind := flag.String("listen", "127.0.0.1:8765", "HTTPS listen address")
	relayBind := flag.String("relay", "127.0.0.1:8767", "loopback model relay")
	cert := flag.String("cert", "", "TLS certificate")
	key := flag.String("key", "", "TLS private key")
	flag.StringVar(&s.dir, "data", ".state", "private state directory")
	flag.StringVar(&s.sources, "sources", "", "path for repository exports")
	flag.StringVar(&s.agentURL, "opencode", "http://127.0.0.1:8766", "local OpenCode URL")
	flag.BoolVar(&s.demo, "demo", false, "isolated sample inbox")
	flag.Parse()
	if s.demo {
		s.dir = filepath.Join(s.dir, "demo")
	}
	if s.sources == "" {
		s.sources = filepath.Join(s.dir, "sources")
	}
	s.sources, _ = filepath.Abs(s.sources)
	password := os.Getenv("UNRAVEL_PASSWORD")
	s.agentPassword = os.Getenv("OPENCODE_SERVER_PASSWORD")
	s.relayKey = os.Getenv("UNRAVEL_RELAY_KEY")
	for _, key := range []string{"UNRAVEL_PASSWORD", "UNRAVEL_RELAY_KEY", "OPENCODE_SERVER_PASSWORD"} {
		os.Unsetenv(key)
	}
	if s.demo && password == "" {
		password = "demo"
	}
	if !s.demo && len(password) < 12 {
		log.Fatal("Set UNRAVEL_PASSWORD (at least 12 characters)")
	}
	s.auth = &Auth{password: password, tokens: map[string]time.Time{}}
	host, _, _ := net.SplitHostPort(*bind)
	if *cert == "" && !net.ParseIP(host).IsLoopback() {
		log.Fatal("TLS is required outside loopback")
	}
	if err := s.open(); err != nil {
		log.Fatal(err)
	}
	defer s.db.Close()
	if err := os.MkdirAll(s.sources, 0755); err != nil {
		log.Fatal(err)
	}
	for _, p := range s.settings().Projects {
		if p.Kind == "none" {
			if err := os.MkdirAll(s.sourcePath(p), 0755); err != nil {
				log.Fatal(err)
			}
		}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if s.demo {
		s.engine = ExampleEngine{}
		s.seed()
	} else {
		s.engine = OpenCode{&s}
		if s.relayKey != "" {
			relayHost, _, _ := net.SplitHostPort(*relayBind)
			if !net.ParseIP(relayHost).IsLoopback() {
				log.Fatal("Model relay requires a loopback address")
			}
			relay := http.Server{Addr: *relayBind, Handler: http.HandlerFunc(s.relay), ReadHeaderTimeout: 10 * time.Second}
			go func() {
				if e := relay.ListenAndServe(); e != nil && !errors.Is(e, http.ErrServerClosed) {
					log.Fatal(e)
				}
			}()
			defer relay.Close()
		}
	}
	s.connect(ctx)
	done := make(chan struct{})
	go func() { s.worker(ctx); close(done) }()
	server := http.Server{Addr: *bind, Handler: s.handler(ctx), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 75 * time.Second}
	go func() {
		<-ctx.Done()
		timeout, stop := context.WithTimeout(context.Background(), 7*time.Second)
		defer stop()
		_ = server.Shutdown(timeout)
	}()
	log.Printf("Unravel listening on %s", *bind)
	var err error
	if *cert != "" {
		err = server.ListenAndServeTLS(*cert, *key)
	} else {
		err = server.ListenAndServe()
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	cancel()
	<-done
}

func (s *Server) seed() {
	if s.get("seed") != "" {
		return
	}
	samples := []Event{
		{Source: "mail", Title: "导出任务停在 99%", Sender: "Lin", Body: "导出超过一千条记录时，任务长时间停在 99%。"},
		{Source: "wechat", Title: "移动端切换网络后无法重连", Sender: "微信转发", Body: "设备从 Wi-Fi 切换到蜂窝数据后，需要重启应用才能恢复。"},
		{Source: "jira", Title: "上传进度刷新后丢失", Key: "APP-116", Sender: "Sam", Body: "刷新详情页后，正在执行中的上传任务消失了。"},
		{Source: "ding", Title: "搜索接口出现间歇性超时", Sender: "Alex", Body: "今天上午搜索请求出现多次超时。请求 ID req-182，日志里有 upstream timeout。"},
	}
	for _, e := range samples {
		e.External = e.Title
		_, _ = s.ingest(e, 0)
	}
	_ = s.put("seed", "1")
}
