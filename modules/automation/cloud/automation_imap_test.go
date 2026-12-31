package automation

import (
	"context"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"clara/internal/selected/settings/cloud"
	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
)

func TestAutomationIMAPMailboxReadsNewUIDsWithoutMarkingSeen(t *testing.T) {
	mailbox := imapmemserver.New()
	user := imapmemserver.NewUser("clara", "mail-app-password")
	if err := user.Create("INBOX", nil); err != nil {
		t.Fatal(err)
	}
	mailbox.AddUser(user)
	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := imapserver.New(&imapserver.Options{
		InsecureAuth: true,
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mailbox.NewSession(), nil, nil
		},
	})
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		_ = listener.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
		_ = server.Close()
	})
	dial := func(ctx context.Context, _ string, _ int64) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", listener.Addr().String())
	}
	appendMail := func(body string) {
		t.Helper()
		raw := "From: Sender <sender@example.org>\r\nSubject: New mail\r\n" +
			"Content-Type: text/plain; charset=utf-8\r\n\r\n" + body + "\r\n"
		if _, err := user.Append("INBOX", strings.NewReader(raw), &imap.AppendOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	poll := AutomationIMAPPoll{IMAPUsername: "clara", IMAPMailbox: "INBOX"}
	read := func() imapMailboxRead {
		t.Helper()
		limits := runtimesettings.DefaultLimits()
		limits.MailBytes = 32 << 10
		result, status := readAutomationIMAP(ctx, poll, "mail-app-password", dial, limits)
		if status != "" {
			t.Fatal(status)
		}
		poll.IMAPUIDValidity, poll.IMAPLastUID = result.uidValidity, result.lastUID
		return result
	}

	appendMail("Old mail.")
	initial := read()
	if initial.uidValidity == 0 || initial.lastUID != 1 || len(initial.messages) != 0 {
		t.Fatalf("initial cursor = %+v", initial)
	}
	for range automationIMAPBatch + 2 {
		appendMail("Email body.")
	}
	first := read()
	if !first.more || first.lastUID != automationIMAPBatch+1 || len(first.messages) != automationIMAPBatch {
		t.Fatalf("first page: cursor=%d, more=%v, count=%d", first.lastUID, first.more, len(first.messages))
	}
	for idx, mail := range first.messages {
		if mail.UID != int64(idx+2) || mail.From != "sender@example.org" || mail.Subject != "New mail" ||
			mail.Body != "Email body." || mail.BodyStatus != "" {
			t.Fatalf("email %d = %+v", idx, mail)
		}
	}
	second := read()
	if second.more || second.lastUID != automationIMAPBatch+3 || len(second.messages) != 2 {
		t.Fatalf("second page = %+v", second)
	}
	if again := read(); len(again.messages) != 0 || again.lastUID != second.lastUID {
		t.Fatalf("repeat polling emitted mail: %+v", again)
	}
	want := strings.Repeat("邮", 128<<10) + "end"
	appendMail(want)
	large := read()
	if len(large.messages) != 1 || large.messages[0].BodyStatus != "" || large.messages[0].Body != want {
		t.Fatalf("large email: count=%d", len(large.messages))
	}
	state, err := user.Status("INBOX", &imap.StatusOptions{NumUnseen: true})
	if err != nil || state.NumUnseen == nil || *state.NumUnseen != automationIMAPBatch+4 {
		t.Fatalf("mailbox unread state = %+v, %v", state, err)
	}
}

func TestAutomationIMAPMIMEBody(t *testing.T) {
	tests := []struct {
		name, raw, body, status string
		partial                 bool
	}{
		{
			name: "prefers decoded plain text",
			raw: "Content-Type: multipart/alternative; boundary=mail\r\n\r\n" +
				"--mail\r\nContent-Type: text/html\r\n\r\n<p>HTML</p>\r\n" +
				"--mail\r\nContent-Type: text/plain; charset=utf-8\r\n" +
				"Content-Transfer-Encoding: quoted-printable\r\n\r\n=E6=96=B0=E9=82=AE=E4=BB=B6\r\n--mail--\r\n",
			body: "\u65b0\u90ae\u4ef6",
		},
		{
			name: "reads html text",
			raw: "Content-Type: text/html\r\n\r\n<head><title>hidden</title></head>" +
				"<style>p{color:red}</style><p>Hello <a href=\"https://example.org\">mail &amp; more</a></p><script>alert('hidden')</script>\r\n",
			body: "Hello mail & more",
		},
		{
			name:   "skips attachments",
			raw:    "Content-Type: text/plain\r\nContent-Disposition: attachment; filename=private.txt\r\n\r\nfile\r\n",
			status: "unavailable",
		},
		{
			name: "keeps complete text before a partial attachment",
			raw: "Content-Type: multipart/mixed; boundary=mail\r\n\r\n" +
				"--mail\r\nContent-Type: text/plain\r\n\r\nComplete text\r\n" +
				"--mail\r\nContent-Type: application/pdf\r\n\r\nPDF preview",
			body:    "Complete text",
			partial: true,
		},
		{
			name: "marks partial multipart text",
			raw: "Content-Type: multipart/mixed; boundary=mail\r\n\r\n" +
				"--mail\r\nContent-Type: text/plain\r\n\r\nPartial text",
			body:    "Partial text",
			status:  "truncated",
			partial: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, status := imapMailBody(strings.NewReader(tt.raw), tt.partial)
			if body != tt.body || status != tt.status {
				t.Fatalf("body=%q status=%q", body, status)
			}
		})
	}
	raw := "Content-Type: text/plain; charset=utf-8\r\n\r\n" + strings.Repeat("\u90ae", (8<<10))
	body, status := imapMailBody(strings.NewReader(raw), false)
	if len(body) != 3*(8<<10) || !utf8.ValidString(body) || status != "" {
		t.Fatalf("truncated body length=%d valid=%v status=%q", len(body), utf8.ValidString(body), status)
	}
	mailWithoutBody := automationMail(&imapclient.FetchMessageBuffer{
		UID: 42, RFC822Size: 200,
		Envelope: &imap.Envelope{Subject: strings.Repeat("文", 200) + "end"},
	}, strings.NewReader(""))
	if mailWithoutBody.Subject != strings.Repeat("文", 200)+"end" || mailWithoutBody.BodyStatus != "unavailable" {
		t.Fatalf("mail without body = %+v", mailWithoutBody)
	}
}

func TestAutomationIMAPRejectsNonPublicAddresses(t *testing.T) {
	for _, raw := range []string{
		"0.23.4.5", "10.0.0.1", "100.100.100.200", "127.0.0.1", "169.254.169.254", "172.19.0.1",
		"192.0.0.1", "192.168.1.1", "198.18.0.1", "203.0.113.1", "245.0.0.1",
		"::1", "::ffff:127.0.0.1", "::ffff:198.18.0.1", "64:ff9b::a00:1", "2001::1", "2001:db8::1",
		"2002:7f00:1::1", "fc00::1", "fe80::1",
	} {
		if publicIMAPAddress(netip.MustParseAddr(raw)) {
			t.Errorf("accepted %s", raw)
		}
	}
	for _, raw := range []string{"1.1.1.1", "::ffff:1.1.1.1", "2606:4700:4700::1111"} {
		if !publicIMAPAddress(netip.MustParseAddr(raw)) {
			t.Errorf("rejected %s", raw)
		}
	}
}

func TestAutomationIMAPDialAndIdleTimeouts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := runtimesettings.DefaultLimits()
		limits.IMAPDialTimeout = 58 * time.Second
		limits.IMAPIdleTimeout = 43 * time.Second
		poll := AutomationIMAPPoll{IMAPUsername: "clara"}
		stall := func(ctx context.Context, _ string, _ int64) (net.Conn, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		start := time.Now()
		_, status := readAutomationIMAP(t.Context(), poll, "secret", stall, limits)
		if !strings.Contains(status, "imap_timeout") || time.Since(start) != limits.IMAPDialTimeout {
			t.Fatalf("dial returned %q after %v", status, time.Since(start))
		}

		// A slow connection and a late greeting each consume a separate budget.
		connect := func(context.Context, string, int64) (net.Conn, error) {
			time.Sleep(50 * time.Second)
			client, server := net.Pipe()
			t.Cleanup(func() { _ = server.Close() })
			go func() { _, _ = io.Copy(io.Discard, server) }()
			go func() {
				time.Sleep(35 * time.Second)
				_, _ = server.Write([]byte("* OK [CAPABILITY IMAP4rev1] ready\r\n"))
			}()
			return client, nil
		}
		start = time.Now()
		_, status = readAutomationIMAP(t.Context(), poll, "secret", connect, limits)
		if !strings.Contains(status, "imap_timeout") || time.Since(start) != 85*time.Second+limits.IMAPIdleTimeout {
			t.Fatalf("read returned %q after %v", status, time.Since(start))
		}
	})
}
