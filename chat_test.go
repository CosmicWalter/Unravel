package main

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ilink "github.com/dobest1024/go-weixin-ilink"
)

func TestChatImport(t *testing.T) {
	s := inbox(t)
	id, err := s.importChat(0, "", "", "小林 10:20\r\nAPP-88 请求超时\r\n小陈 10:22\r\n收到")
	if err != nil {
		t.Fatal(err)
	}
	duplicate, err := s.importChat(0, "", "", "小林 10:20\nAPP-88 请求超时\n小陈 10:22\n收到")
	if err != nil || duplicate != id {
		t.Fatal(duplicate, err)
	}
	r, err := s.claim()
	if err != nil {
		t.Fatal(err)
	}
	if err = s.finish(r, "sample report", nil); err != nil {
		t.Fatal(err)
	}
	a, err := s.detail(id)
	if err != nil || a.Sources != "wechat" || len(a.Messages) != 2 || a.Key != "APP-88" || a.Messages[0].Source != "wechat" || a.Session == "" {
		t.Fatal(a, err)
	}
	if _, err = s.importChat(id, "", "", "第二张截图"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.claim(); err != nil {
		t.Fatal(err)
	}
	b, err := s.detail(id)
	if err != nil || b.Session != a.Session || len(b.Runs) != 2 || len(b.Messages) != 3 {
		t.Fatal(b, err)
	}
	if _, err = s.importChat(0, "", "", strings.Repeat("大", 7000)); err == nil {
		t.Fatal("silent truncation")
	}
}

func TestWeChatItems(t *testing.T) {
	m := ilink.Message{ItemList: []ilink.MessageItem{
		{Type: ilink.ItemTypeText, TextItem: &ilink.TextItem{Text: "first"}},
		{Type: ilink.ItemTypeImage, ImageItem: &ilink.ImageItem{}},
		{Type: ilink.ItemTypeText, TextItem: &ilink.TextItem{Text: "third"}},
	}}
	calls := 0
	read := func(context.Context, *ilink.ImageItem) (string, error) { calls++; return "second", nil }
	if _, err := wechatBody(context.Background(), &m, false, read); err == nil || calls != 0 {
		t.Fatal("automatic OCR not opted in")
	}
	text, err := wechatBody(context.Background(), &m, true, read)
	if err != nil || calls != 1 || !strings.HasPrefix(text, "first") || !strings.Contains(text, "second") || !strings.HasSuffix(text, "third") {
		t.Fatal(text, err)
	}
	if _, err = wechatBody(context.Background(), &ilink.Message{}, true, read); err == nil {
		t.Fatal("empty unsupported card accepted")
	}
	if _, err = (wechatCDN{}).RoundTrip(httptest.NewRequest("GET", "https://example.invalid/no-image", nil)); err == nil {
		t.Fatal("unexpected media host")
	}
}

func TestWeChatWireFormat(t *testing.T) {
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("{\"message_id\":9007199254740993,\"item_list\":[{\"type\":2,\"image_item\":{\"aeskey\":\"example\"}}]}"))
	}))
	defer local.Close()
	cl := &http.Client{Transport: wechatTransport{}}
	res, err := cl.Get(local.URL + "/ilink/bot/getupdates")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var m ilink.Message
	if json.NewDecoder(res.Body).Decode(&m) != nil || m.MessageID != 9007199254740993 || m.GetImageItem() == nil || m.GetImageItem().AESKey != "example" {
		t.Fatal("image field or ID mismatch")
	}
}

func TestChatPreview(t *testing.T) {
	s := inbox(t)
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "tesseract"), []byte("#!/bin/sh\necho \"Failed loading language 'chi_sim_vert'\" >&2\nprintf '上 传 错 误 503\\nsecond line'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", work)
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 100, 100))); err != nil {
		t.Fatal(err)
	}
	handler := s.handler(context.Background())
	cookie := &http.Cookie{Name: "unravel", Value: nonce()}
	s.auth.tokens[cookie.Value] = time.Now().Add(time.Minute)
	preview := func(payload []byte, login bool, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/chat/ocr", bytes.NewReader(payload))
		if login {
			r.AddCookie(cookie)
		}
		r.Header.Set("Content-Type", "application/octet-stream")
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if preview(b.Bytes(), false, "").Code != 401 || preview(b.Bytes(), true, "https://other.invalid").Code != 403 || preview([]byte("invalid"), true, "").Code != 400 {
		t.Fatal("invalid preview accepted")
	}
	out := preview(b.Bytes(), true, "")
	if out.Code != 200 || !strings.Contains(out.Body.String(), "上传错误 503") {
		t.Fatal(out.Code, out.Body.String())
	}
	if items, err := s.list(); err != nil || len(items) != 0 {
		t.Fatal("preview submitted an issue")
	}
}
