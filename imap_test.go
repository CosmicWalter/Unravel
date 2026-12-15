package main

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/client"
)

func TestIMAPReadOnly(t *testing.T) {
	s := inbox(t)
	a, b := net.Pipe()
	defer a.Close()
	deadline := time.Now().Add(6 * time.Second)
	_ = a.SetDeadline(deadline)
	_ = b.SetDeadline(deadline)
	done := make(chan string, 1)
	go func() {
		defer b.Close()
		defer close(done)
		scan := bufio.NewScanner(b)
		payload := strings.ReplaceAll("Subject: report\nReferences: <root@example.invalid> <other@example.invalid>\nContent-Type: multipart/mixed; boundary=abc\n\n--abc\nContent-Type: text/plain; charset=utf-8\n\nevidence\n--abc\nContent-Type: text/plain\nContent-Disposition: attachment; filename=\"notes.log\"\nContent-Transfer-Encoding: base64\n\ndHJhY2U=\n--abc--\n", "\n", "\r\n")
		fmt.Fprint(b, "* PREAUTH [CAPABILITY IMAP4rev1] ready\r\n")
		bodies := 0
		for scan.Scan() {
			tag, cmd, _ := strings.Cut(scan.Text(), " ")
			switch {
			case cmd == "CAPABILITY":
				fmt.Fprint(b, "* CAPABILITY IMAP4rev1\r\n")
			case strings.HasPrefix(cmd, "EXAMINE "):
				fmt.Fprintf(b, "* 3 EXISTS\r\n* OK [UIDVALIDITY 25] valid\r\n%s OK [READ-ONLY] examined\r\n", tag)
				continue
			case strings.HasPrefix(cmd, "UID SEARCH "):
				fmt.Fprint(b, "* SEARCH 1 2 3\r\n")
			case strings.HasPrefix(cmd, "UID FETCH ") && strings.Contains(cmd, "ENVELOPE"):
				for i := 1; i <= 3; i++ {
					title := "report"
					if i == 2 {
						title = "ignored"
					}
					date := "01-Jan-2026 12:00:00 +0000"
					if i == 3 {
						date = "01-Jan-2024 12:00:00 +0000"
					}
					fmt.Fprintf(b, "* %d FETCH (UID %d INTERNALDATE %q RFC822.SIZE %d ENVELOPE (NIL %q NIL NIL NIL NIL NIL NIL NIL NIL))\r\n", i, i, date, len(payload), title)
				}
			case strings.HasPrefix(cmd, "UID FETCH 1 ") && strings.Contains(cmd, "BODY.PEEK[]"):
				bodies++
				fmt.Fprintf(b, "* 1 FETCH (UID 1 BODY[] {%d}\r\n%s)\r\n", len(payload), payload)
			case cmd == "LOGOUT":
				fmt.Fprintf(b, "* BYE bye\r\n%s OK logout\r\n", tag)
				if bodies != 1 {
					done <- fmt.Sprintf("body requests: %d", bodies)
				}
				return
			default:
				done <- "unexpected command " + cmd
				return
			}
			fmt.Fprintf(b, "%s OK completed\r\n", tag)
		}
	}()
	cl, err := client.New(a)
	if err != nil {
		t.Fatal(err)
	}
	cfg := Settings{IMAPHost: "imap.example.invalid", Mailbox: "dev@example.invalid", MailRules: "report"}
	for range 2 {
		if err = s.readInbox(cl, cfg, time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()); err != nil {
			t.Fatal(err, <-done)
		}
	}
	_ = cl.Logout()
	if err := <-done; err != "" {
		t.Fatal(err)
	}
	d, err := s.detail(1)
	if err != nil || len(d.Messages) != 1 || !strings.Contains(d.Messages[0].Body, "evidence") || !strings.Contains(d.Messages[0].Body, "trace") {
		t.Fatal(d, err)
	}
	var count int
	if err := s.db.QueryRow("SELECT count(*) FROM routes WHERE k LIKE '%root@example.invalid'").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestIMAPSettings(t *testing.T) {
	s := inbox(t)
	cfg := s.settings()
	cfg.Mail = true
	cfg.Mailbox = "user@example.invalid"
	cfg.MailRules = "test"
	cfg.IMAPHost = "imap.example.invalid"
	if err := s.mail(context.Background(), cfg, 0); err == nil {
		t.Fatal("missing credentials")
	}
	cfg.IMAPPassword = nonce()
	if err := s.save(cfg); err != nil {
		t.Fatal(err)
	}
	public := s.publicSettings()
	if public.IMAPPassword != mask {
		t.Fatal("unmasked")
	}
	public.IMAPHost = "other.example.invalid"
	if s.save(public) == nil {
		t.Fatal("credential moved")
	}
	if validMailHost("https://imap.example.invalid") || validMailHost("x.invalid:143") {
		t.Fatal("bad host")
	}
}
