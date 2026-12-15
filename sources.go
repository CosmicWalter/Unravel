package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

var safeHTTP = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
var projectCode = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

func webURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Hostname() != "" && u.User == nil && u.Fragment == "" && (u.Scheme == "https" || u.Scheme == "http")
}

func jiraRoot(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return raw
	}
	for _, prefix := range []string{"/secure/", "/browse/", "/projects/", "/issues/", "/rest/api/"} {
		if base, _, ok := strings.Cut(u.Path, prefix); ok {
			u.Path = base
			break
		}
	}
	u.RawQuery, u.Fragment, u.RawPath = "", "", ""
	return strings.TrimRight(u.String(), "/")
}

func validate(c Settings) error {
	if len(c.Projects) == 0 {
		return fail("至少保留一个项目")
	}
	seen := map[string]bool{}
	for _, p := range c.Projects {
		if strings.TrimSpace(p.Name) == "" || seen[p.Name] {
			return fail("项目名称不能为空或重复")
		}
		seen[p.Name] = true
		switch p.Kind {
		case "none":
		case "git", "svn":
			if !webURL(p.Repository) {
				return fail("代码库请使用 HTTP(S) 地址并单独填写凭据")
			}
			if strings.HasPrefix(p.Ref, "-") || strings.ContainsAny(p.Ref, "\r\n") {
				return fail("分支或版本不合法")
			}
		default:
			return fail("请选择仓库类型")
		}
	}
	if c.Jira && (!webURL(c.JiraURL) || c.JiraUser == "" || c.JiraPassword == "" || c.JiraProjects == "") {
		return fail("请填写 Jira 地址、项目、用户名和凭据")
	}
	for _, k := range strings.FieldsFunc(c.JiraProjects, func(r rune) bool { return r == ',' || r == '，' }) {
		if !projectCode.MatchString(strings.TrimSpace(k)) {
			return fail("Jira 项目标识格式有误")
		}
	}
	if c.Mail && (c.Mailbox == "" || strings.TrimSpace(c.MailRules) == "") {
		return fail("请填写邮箱及主题或发件人匹配规则")
	}
	if c.IMAPHost != "" && !validMailHost(c.IMAPHost) {
		return fail("IMAP 服务器仅填写域名，使用 TLS 端口 993")
	}
	if c.IMAPPassword != "" && c.IMAPHost == "" {
		return fail("请填写 IMAP 服务器或清空授权码")
	}
	if c.Endpoint != "" || c.APIKey != "" || c.Model != "" {
		if !webURL(c.Endpoint) || c.APIKey == "" || c.Model == "" {
			return fail("请填写完整的模型连接信息")
		}
	}
	seen = map[string]bool{}
	for _, d := range c.Devices {
		if d.Name == "" || seen[d.Name] || (d.URL == "" && d.Host == "") {
			return fail("请为设备设置唯一名称及至少一种采集方式")
		}
		seen[d.Name] = true
		if d.URL != "" && !webURL(d.URL) {
			return fail("设备 URL 无效")
		}
		if d.Host != "" && (!filepath.IsAbs(d.LogPath) || d.HostKey == "" || d.User == "" || d.Password == "") {
			return fail("请填写 SSH 主机指纹、账号、密码及绝对日志文件路径")
		}
	}
	return nil
}

func writePrivate(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".settings-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (s *Server) save(c Settings) error {
	s.configMu.Lock()
	defer s.configMu.Unlock()
	prev := s.config
	c.JiraURL = jiraRoot(c.JiraURL)
	c.Mailbox = strings.TrimSpace(c.Mailbox)
	c.IMAPHost = strings.ToLower(strings.TrimSpace(c.IMAPHost))
	if c.IMAPPassword == mask {
		if c.IMAPHost != prev.IMAPHost || c.Mailbox != prev.Mailbox {
			return fail("邮箱或服务器变更后须重新填写邮箱授权码")
		}
		c.IMAPPassword = prev.IMAPPassword
	}
	if c.APIKey == mask {
		if c.Endpoint != prev.Endpoint {
			return fail("模型地址已更改，请重新填写专用密钥")
		}
		c.APIKey = prev.APIKey
	}
	if c.JiraPassword == mask {
		if c.JiraURL != jiraRoot(prev.JiraURL) || c.JiraUser != prev.JiraUser {
			return fail("Jira 地址或账号已更改，请重新填写凭据")
		}
		c.JiraPassword = prev.JiraPassword
	}
	for i := range c.Projects {
		for _, p := range prev.Projects {
			if p.Name == c.Projects[i].Name && c.Projects[i].Password == mask {
				if c.Projects[i].Repository != p.Repository || c.Projects[i].User != p.User {
					return fail("仓库地址或账号已更改，请重新填写凭据")
				}
				c.Projects[i].Password = p.Password
			}
		}
	}
	for i := range c.Devices {
		for _, d := range prev.Devices {
			if d.Name == c.Devices[i].Name {
				if c.Devices[i].Password == mask {
					if c.Devices[i].Host != d.Host || c.Devices[i].HostKey != d.HostKey || c.Devices[i].User != d.User {
						return fail("SSH 主机或账号已更改，请重新填写凭据")
					}
					c.Devices[i].Password = d.Password
				}
				if c.Devices[i].Token == mask {
					if c.Devices[i].URL != d.URL || c.Devices[i].Header != d.Header {
						return fail("采集地址或认证字段已更改，请重新填写凭据")
					}
					c.Devices[i].Token = d.Token
				}
			}
		}
	}
	if err := validate(c); err != nil {
		return err
	}
	for _, p := range c.Projects {
		if p.Password == mask {
			return fail("更名后请重新填写仓库密码")
		}
	}
	for _, d := range c.Devices {
		if d.Password == mask || d.Token == mask {
			return fail("更名后请重新填写设备凭据")
		}
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err = writePrivate(filepath.Join(s.dir, "private.json"), data); err != nil {
		return err
	}
	s.config = c
	return nil
}

const mask = "••••••••"

func hidden(v string) string {
	if v == "" {
		return ""
	}
	return mask
}

func (s *Server) publicSettings() Settings {
	c := s.settings()
	c.APIKey = hidden(c.APIKey)
	c.IMAPPassword = hidden(c.IMAPPassword)
	c.JiraPassword = hidden(c.JiraPassword)
	c.Projects = append([]Project{}, c.Projects...)
	c.Devices = append([]Device{}, c.Devices...)
	for i := range c.Projects {
		p := &c.Projects[i]
		p.Password = hidden(p.Password)
	}
	for i := range c.Devices {
		d := &c.Devices[i]
		d.Password = hidden(d.Password)
		d.Token = hidden(d.Token)
	}
	return c
}

// A different checkout must never inherit a previous project's files or revision.
func (s *Server) sourcePath(p Project) string {
	return filepath.Join(s.sources, digest(strings.Join([]string{p.Name, p.Kind, p.Repository, p.Ref}, "\x00"))[:20])
}

func (s *Server) revision(p Project) string {
	b, _ := os.ReadFile(filepath.Join(s.sourcePath(p), ".unravel-revision"))
	return string(b)
}

func (s *Server) syncProject(ctx context.Context, p Project) error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if p.Name == "" {
		return fail("项目不存在")
	}
	dest := s.sourcePath(p)
	if p.Kind == "none" {
		return os.MkdirAll(dest, 0755)
	}
	stage, err := os.MkdirTemp(s.sources, ".new-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	ctx, cancel := context.WithTimeout(ctx, 12*time.Minute)
	defer cancel()
	src := filepath.Join(stage, "tree")
	// The agent sees only the sanitized export. Keep VCS credentials outside it.
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + stage, "LANG=C.UTF-8", "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1"}
	var rev string
	if p.Kind == "git" {
		helper := filepath.Join(stage, "ask")
		if err = os.WriteFile(helper, []byte("#!/bin/sh\ncase \"$1\" in *Username*) echo \"$IS_USER\" ;; *) echo \"$IS_PASS\" ;; esac\n"), 0700); err != nil {
			return err
		}
		args := []string{"clone", "--depth", "1", "--single-branch", "--no-tags"}
		if p.Ref != "" {
			args = append(args, "--branch", p.Ref)
		}
		cmd := exec.CommandContext(ctx, "git", append(args, "--", p.Repository, src)...)
		cmd.Env = append(env, "GIT_ASKPASS="+helper, "IS_USER="+p.User, "IS_PASS="+p.Password)
		if err = cmd.Run(); err != nil {
			return fail("Git 只读检出失败，请检查分支及访问权限")
		}
		cmd = exec.CommandContext(ctx, "git", "-C", src, "rev-parse", "HEAD")
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil {
			return fail("无法识别 Git 版本")
		}
		rev = strings.TrimSpace(string(out))
	} else {
		args := []string{"export", "--non-interactive", "--no-auth-cache", "--ignore-externals", "--config-dir", stage}
		if p.Ref != "" {
			args = append(args, "-r", p.Ref)
		}
		if p.User != "" {
			args = append(args, "--username", p.User, "--password-from-stdin")
		}
		cmd := exec.CommandContext(ctx, "svn", append(args, "--", p.Repository, src)...)
		cmd.Env = env
		cmd.Stdin = strings.NewReader(p.Password + "\n")
		out, err := cmd.Output()
		if err != nil {
			return fail("SVN 导出失败，请检查版本及访问权限")
		}
		found := regexp.MustCompile(`(?i)revision ([0-9]+)\.`).FindAllSubmatch(out, -1)
		if len(found) == 0 {
			return fail("无法识别 SVN 版本")
		}
		rev = "r" + string(found[len(found)-1][1])
	}
	err = filepath.WalkDir(src, func(path string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		name := strings.ToLower(d.Name())
		if strings.HasPrefix(name, ".") || name == "opencode.json" || name == "opencode.jsonc" || name == "agents.md" || name == "claude.md" || strings.HasSuffix(name, ".pem") || strings.HasSuffix(name, ".key") || d.Type()&os.ModeSymlink != 0 {
			if err := os.RemoveAll(path); err != nil {
				return err
			}
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return os.Chmod(path, 0755)
		}
		return os.Chmod(path, 0644)
	})
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(src, ".unravel-revision"), []byte(rev), 0644); err != nil {
		return err
	}
	old := dest + ".old"
	if err = os.RemoveAll(old); err != nil {
		return err
	}
	if err = os.Rename(dest, old); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err = os.Rename(src, dest); err != nil {
		_ = os.Rename(old, dest)
		return err
	}
	return os.RemoveAll(old)
}

type DiagnosticProvider interface {
	Collect(context.Context, Device, string) (string, error)
}
type HTTPProbe struct{}
type LogTail struct{}

func (HTTPProbe) Collect(ctx context.Context, d Device, stream string) (string, error) {
	u, err := url.Parse(d.URL)
	if err != nil {
		return "", fail("设备地址无效")
	}
	q := u.Query()
	for k, values := range q {
		for i, v := range values {
			q[k][i] = strings.ReplaceAll(v, "{target}", stream)
		}
	}
	if strings.HasPrefix(d.Header, "query:") {
		q.Set(strings.TrimPrefix(d.Header, "query:"), d.Token)
	}
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return "", fail("HTTP 配置有误")
	}
	if d.Header != "" && !strings.HasPrefix(d.Header, "query:") {
		req.Header.Set(d.Header, d.Token)
	}
	resp, err := safeHTTP.Do(req)
	if err != nil {
		return "", fail("HTTP 采集失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("设备 HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 32000))
	if err != nil {
		return "", fail("无法读取设备响应")
	}
	result := string(b)
	if d.Token != "" {
		result = strings.ReplaceAll(result, d.Token, "[redacted]")
	}
	return "HTTP GET\n" + scrub(result), nil
}

func (LogTail) Collect(ctx context.Context, d Device, filter string) (string, error) {
	addr := d.Host
	if !strings.Contains(addr, ":") {
		addr = net.JoinHostPort(addr, "22")
	}
	raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", fail("SSH 连接失败")
	}
	defer raw.Close()
	deadline, _ := ctx.Deadline()
	_ = raw.SetDeadline(deadline)
	conn, ch, reqs, err := ssh.NewClientConn(raw, addr, &ssh.ClientConfig{User: d.User, Auth: []ssh.AuthMethod{ssh.Password(d.Password)}, HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
		if ssh.FingerprintSHA256(k) != d.HostKey {
			return fail("主机指纹不匹配")
		}
		return nil
	}})
	if err != nil {
		return "", fail("SSH 指纹或账号验证失败")
	}
	client := ssh.NewClient(conn, ch, reqs)
	defer client.Close()
	ftp, err := sftp.NewClient(client)
	if err != nil {
		return "", fail("设备未启用 SFTP")
	}
	defer ftp.Close()
	info, err := ftp.Lstat(d.LogPath)
	if err != nil || !info.Mode().IsRegular() {
		return "", fail("日志文件无效")
	}
	f, err := ftp.Open(d.LogPath)
	if err != nil {
		return "", fail("无法读取指定日志")
	}
	defer f.Close()
	in := bufio.NewScanner(io.NewSectionReader(f, max(0, info.Size()-256*1024), 256*1024))
	in.Buffer(make([]byte, 4096), 256*1024)
	var lines []string
	for in.Scan() {
		if strings.Contains(in.Text(), filter) {
			lines = append(lines, clip(in.Text(), 1200))
		}
	}
	if in.Err() != nil {
		return "", fail("日志读取中断")
	}
	if len(lines) == 0 {
		return "SFTP · 未匹配到日志行", nil
	}
	return "SFTP · 日志末尾\n" + scrub(strings.Join(lines[max(0, len(lines)-60):], "\n")), nil
}

func (s *Server) collect(ctx context.Context, id int64, name, target string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for _, d := range s.settings().Devices {
		if d.Name != name {
			continue
		}
		if strings.Contains(d.URL, "{target}") && strings.TrimSpace(target) == "" {
			return fail("此采集请求需要查询目标")
		}
		var probes []DiagnosticProvider
		if d.URL != "" {
			probes = append(probes, HTTPProbe{})
		}
		if d.Host != "" {
			probes = append(probes, LogTail{})
		}
		var evidence []string
		for _, probe := range probes {
			value, err := probe.Collect(ctx, d, target)
			if err != nil {
				value = err.Error()
			}
			evidence = append(evidence, value)
		}
		_, err := s.ingest(Event{Source: "device", External: nonce(), Sender: name, Body: strings.Join(evidence, "\n\n")}, id)
		return err
	}
	return fail("设备未登记")
}
