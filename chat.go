package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
	"unicode"

	ilink "github.com/dobest1024/go-weixin-ilink"
)

const maxScreenshot = 8 << 20

var ocrSlot = make(chan struct{}, 1)

// Never persist an image. Only return editable text to the importing user.
func recognize(ctx context.Context, data []byte) (string, error) {
	if len(data) > maxScreenshot {
		return "", fail("截图超过 8 MiB，请裁剪后重试")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 16000000 || cfg.Width > 16384 || cfg.Height > 16384 {
		return "", fail("请选择 1600 万像素以内的 PNG 或 JPEG 截图")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	select {
	case ocrSlot <- struct{}{}:
		defer func() { <-ocrSlot }()
	case <-ctx.Done():
		return "", fail("识别繁忙，请稍后重试")
	}
	cmd := exec.CommandContext(ctx, "tesseract", "stdin", "stdout", "-l", "chi_sim+eng", "--psm", "6")
	cmd.Env = append(os.Environ(), "OMP_THREAD_LIMIT=1")
	cmd.Stdin = bytes.NewReader(data)
	var diagnostic bytes.Buffer
	cmd.Stderr = &diagnostic
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", fail("截图识别超时，请分段截取")
	}
	if err != nil || strings.Contains(diagnostic.String(), "Failed loading language 'chi_sim'") || strings.Contains(diagnostic.String(), "Failed loading language 'eng'") {
		return "", fail("截图识别不可用，请检查 Tesseract 及简体中文、英文语言包，或直接粘贴文字")
	}
	text := compactCJK(strings.TrimSpace(string(out)))
	if text == "" {
		return "", fail("没有识别出文字，请换用清晰截图或粘贴原文")
	}
	if len(text) > 18000 {
		return "", fail("截图文字过长，请分段导入")
	}
	return text, nil
}

// Tesseract often inserts a space between each pair of Chinese characters.
func compactCJK(text string) string {
	cjk := func(r rune) bool {
		return unicode.Is(unicode.Han, r) || strings.ContainsRune("，。；：、！？（）【】“”", r)
	}
	var output strings.Builder
	line := []rune(text)
	for i, r := range line {
		if r == ' ' && i > 0 && i+1 < len(line) && cjk(line[i-1]) && cjk(line[i+1]) {
			continue
		}
		output.WriteRune(r)
	}
	return output.String()
}

func (s *Server) importChat(id int64, project, title, body string) (int64, error) {
	body = strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))
	if body == "" {
		return 0, fail("请先粘贴群聊文字或识别截图")
	}
	if len(body) > 18000 {
		return 0, fail("群聊超过 18 KB，请分段追加到同一个问题")
	}
	if project != "" && s.project(project).Name == "" {
		return 0, fail("找不到项目")
	}
	if strings.TrimSpace(title) == "" {
		title = "群聊 · " + clip(strings.Join(strings.Fields(body), " "), 90)
	}
	// An HTTP retry should not schedule a second investigation.
	key := digest(fmt.Sprintf("%d\x00%s\x00%s\x00%s", id, project, title, body))
	return s.ingest(Event{Source: "wechat", External: "paste:" + key, Sender: "微信 · 手动导入", Project: project, Title: title, Body: body}, id)
}

// iLink uses both aeskey and aes_key for inbound images. Normalize the field
// on update responses before the typed SDK decodes them, preserving large IDs.
type wechatTransport struct{}

var imageKeyField = regexp.MustCompile(`([,{]\s*)"aeskey"\s*:`)

func (wechatTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := http.DefaultTransport.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	if r.URL.Path != "/ilink/bot/getupdates" || res.StatusCode != 200 {
		return res, nil
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxScreenshot+1))
	if err != nil || len(raw) > maxScreenshot {
		return nil, fail("微信消息列表读取失败")
	}
	if bytes.Contains(raw, []byte("\"aeskey\"")) {
		raw = imageKeyField.ReplaceAll(raw, []byte("$1\"aes_key\":"))
	}
	res.ContentLength = int64(len(raw))
	res.Body = io.NopCloser(bytes.NewReader(raw))
	return res, nil
}

// The media client has no login credentials and only reads the WeChat CDN.
type wechatCDN struct{}

func (wechatCDN) RoundTrip(r *http.Request) (*http.Response, error) {
	host := strings.ToLower(r.URL.Hostname())
	if r.Method != "GET" || r.URL.Scheme != "https" || r.URL.User != nil || (r.URL.Port() != "" && r.URL.Port() != "443") || !strings.HasSuffix(host, ".cdn.weixin.qq.com") {
		return nil, fail("不支持该图片下载地址")
	}
	res, err := http.DefaultTransport.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxScreenshot+33))
	if err != nil || len(raw) > maxScreenshot+32 {
		return nil, fail("截图过大或下载中断")
	}
	res.Body = io.NopCloser(bytes.NewReader(raw))
	return res, nil
}

func screenshotText(ctx context.Context, img *ilink.ImageItem) (string, error) {
	if img == nil || img.Media == nil {
		return "", fail("微信未提供可读图片，请改用工作台导入")
	}
	ctx, cancel := context.WithTimeout(ctx, 65*time.Second)
	defer cancel()
	bot := ilink.NewBot(ilink.WithContextTokenStore(ilink.NewMemContextTokenStore()), ilink.WithHTTPClient(&http.Client{Transport: wechatCDN{}, CheckRedirect: safeHTTP.CheckRedirect}))
	raw, err := bot.DownloadImage(ctx, img)
	if err != nil {
		return "", fail("微信图片下载失败，请使用工作台的群聊导入")
	}
	return recognize(ctx, raw)
}

type readScreenshot func(context.Context, *ilink.ImageItem) (string, error)

func wechatBody(ctx context.Context, m *ilink.Message, ocr bool, read readScreenshot) (string, error) {
	var lines []string
	images := 0
	for _, part := range m.ItemList {
		switch part.Type {
		case ilink.ItemTypeText, ilink.ItemTypeVoice:
			single := ilink.Message{ItemList: []ilink.MessageItem{part}}
			if body := strings.TrimSpace(single.BodyText()); body != "" {
				lines = append(lines, body)
			}
		case ilink.ItemTypeImage:
			if !ocr {
				return "", fail("收到图片，请启用微信截图识别后重发，或使用群聊导入")
			}
			images++
			if images > 6 {
				return "", fail("单次最多识别 6 张图，请分段导入")
			}
			text, err := read(ctx, part.ImageItem)
			if err != nil {
				return "", err
			}
			lines = append(lines, fmt.Sprintf("截图 %d · 文字识别，请核对原图\n%s", images, text))
		}
	}
	body := strings.Join(lines, "\n\n")
	if body == "" {
		return "", fail("未收到可用文字，请复制聊天原文或发送截图")
	}
	if len(body) > 19000 {
		return "", fail("内容过长，请分段导入同一问题")
	}
	return body, nil
}
