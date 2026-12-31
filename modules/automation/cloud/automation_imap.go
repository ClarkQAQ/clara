package automation

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/settings/cloud"
	store "clara/internal/store/cloud"
	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	_ "github.com/emersion/go-message/charset"
	"github.com/emersion/go-message/mail"
	"golang.org/x/net/html"
)

const (
	automationIMAPScanInterval = 5 * time.Second
	automationIMAPPollInterval = time.Minute
	automationIMAPParallel     = 4
	automationIMAPUIDWindow    = 1024
	automationIMAPBatch        = 20
)

type imapMailboxRead struct {
	uidValidity int64
	lastUID     int64
	messages    []AutomationIMAPMessage
	more        bool
}

func (s *Service) RunIMAP(ctx context.Context) {
	ticker := time.NewTicker(automationIMAPScanInterval)
	defer ticker.Stop()
	pollCtx := store.WithoutDebugLogging(ctx)
	for ctx.Err() == nil {
		polls, err := s.DueAutomationIMAPPolls(pollCtx, host.Now())
		if err != nil && ctx.Err() == nil {
			s.Log.WarnContext(ctx, "IMAP poll lookup failed", "error_type", fmt.Sprintf("%T", err))
		}
		var workers sync.WaitGroup
		for _, poll := range polls[:min(automationIMAPParallel, len(polls))] {
			workers.Go(func() { s.pollAutomationIMAP(ctx, poll) })
		}
		workers.Wait()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) pollAutomationIMAP(ctx context.Context, poll AutomationIMAPPoll) {
	started := time.Now()
	var result imapMailboxRead
	status := ""
	password, err := s.AutomationSecrets.OpenText(automationIMAPScope(poll.AutomationID), poll.IMAPPassword)
	if err != nil {
		status = host.StoredStatus("imap_credentials_unavailable", "Could not read the IMAP credentials.")
	} else {
		result, status = readAutomationIMAP(ctx, poll, password, dialAutomationIMAP, s.Blobs.Limits())
	}
	if ctx.Err() != nil {
		return
	}
	nextPollAt := time.Now().Add(automationIMAPPollInterval).UnixMilli()
	if result.more {
		nextPollAt = host.Now()
	}
	if err := s.CommitAutomationIMAPPoll(ctx, poll, result.uidValidity, result.lastUID, nextPollAt, result.messages, status); err != nil {
		if ctx.Err() == nil {
			s.Log.WarnContext(ctx, "IMAP poll persistence failed", "automation_id", poll.AutomationID, "error_type", fmt.Sprintf("%T", err))
		}
		return
	}
	if status != "" {
		s.Log.WarnContext(ctx, "IMAP poll failed", "automation_id", poll.AutomationID, "reason", status, "duration", time.Since(started))
		return
	}
	s.Log.DebugContext(ctx, "IMAP poll finished", "automation_id", poll.AutomationID, "message_count", len(result.messages), "more", result.more, "duration", time.Since(started))
}

type imapDial func(context.Context, string, int64) (net.Conn, error)

func readAutomationIMAP(ctx context.Context, poll AutomationIMAPPoll, password string, dial imapDial, limits runtimesettings.Limits) (imapMailboxRead, string) {
	dialCtx, stopDial := context.WithTimeout(ctx, limits.IMAPDialTimeout)
	conn, err := dial(dialCtx, poll.IMAPHost, poll.IMAPPort)
	stopDial()
	if err != nil {
		if errors.Is(dialCtx.Err(), context.DeadlineExceeded) {
			return imapMailboxRead{}, host.StoredStatus("imap_timeout", "The IMAP check timed out and will retry.")
		}
		return imapMailboxRead{}, host.StoredStatus("imap_connect_failed", "Could not connect to the IMAP server. Check the host, port, and TLS certificate.")
	}
	operation, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(operation, func() { _ = conn.Close() })
	defer stop()
	timer := time.AfterFunc(limits.IMAPIdleTimeout, func() { cancel(context.DeadlineExceeded) })
	defer timer.Stop()
	idle := &imapIdleConn{Conn: conn, timer: timer, timeout: limits.IMAPIdleTimeout}
	result, status := readIMAPMailbox(idle, poll, password, limits.MailBytes)
	if status != "" && errors.Is(context.Cause(operation), context.DeadlineExceeded) {
		status = host.StoredStatus("imap_timeout", "The IMAP check timed out and will retry.")
	}
	return result, status
}

// go-imap sets fixed deadlines for greetings, commands and literals. The
// configured idle timer owns the connection and restarts on wire progress.
type imapIdleConn struct {
	net.Conn
	timer   *time.Timer
	timeout time.Duration
}

func (*imapIdleConn) SetReadDeadline(time.Time) error { return nil }

func (*imapIdleConn) SetWriteDeadline(time.Time) error { return nil }

func (c *imapIdleConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.timer.Reset(c.timeout)
	}
	return n, err
}

func (c *imapIdleConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 {
		c.timer.Reset(c.timeout)
	}
	return n, err
}

func readIMAPMailbox(conn net.Conn, poll AutomationIMAPPoll, password string, chunkBytes int) (imapMailboxRead, string) {
	client := imapclient.New(conn, nil)
	defer client.Close()
	if err := client.Login(poll.IMAPUsername, password).Wait(); err != nil {
		return imapMailboxRead{}, host.StoredStatus("imap_login_failed", "IMAP login failed. Check the username and app password.")
	}
	mailbox, err := client.Select(poll.IMAPMailbox, &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil || mailbox.UIDValidity == 0 || mailbox.UIDNext == 0 {
		return imapMailboxRead{}, host.StoredStatus("imap_mailbox_failed", "Could not read the IMAP mailbox. Check the folder setting.")
	}
	highest := int64(mailbox.UIDNext) - 1
	result := imapMailboxRead{uidValidity: int64(mailbox.UIDValidity), lastUID: poll.IMAPLastUID}
	if result.uidValidity != poll.IMAPUIDValidity {
		result.lastUID = highest
		return result, ""
	}
	if highest <= result.lastUID {
		return result, ""
	}

	first := imap.UID(result.lastUID + 1)
	last := imap.UID(min(highest, result.lastUID+automationIMAPUIDWindow))
	var scan imap.UIDSet
	scan.AddRange(first, last)
	found, err := client.Fetch(scan, &imap.FetchOptions{UID: true}).Collect()
	if err != nil {
		return imapMailboxRead{}, host.StoredStatus("imap_read_failed", "Could not read new IMAP messages. The check will retry.")
	}
	uids := make([]imap.UID, 0, len(found))
	for _, item := range found {
		uids = append(uids, item.UID)
	}
	slices.Sort(uids)
	result.lastUID = int64(last)
	if len(uids) > automationIMAPBatch {
		uids = uids[:automationIMAPBatch]
		result.lastUID = int64(uids[len(uids)-1])
	}
	result.more = result.lastUID < highest
	if len(uids) == 0 {
		return result, ""
	}

	section := &imap.FetchItemBodySection{Peek: true, Partial: &imap.SectionPartial{Size: int64(chunkBytes)}}
	data, err := client.Fetch(imap.UIDSetNum(uids...), &imap.FetchOptions{
		Envelope: true, RFC822Size: true, BodySection: []*imap.FetchItemBodySection{section},
	}).Collect()
	if err != nil {
		return imapMailboxRead{}, host.StoredStatus("imap_read_failed", "Could not read new IMAP messages. The check will retry.")
	}
	slices.SortFunc(data, func(a, b *imapclient.FetchMessageBuffer) int {
		return cmp.Compare(a.UID, b.UID)
	})
	for _, item := range data {
		reader := &imapBodyReader{client: client, uid: item.UID, size: item.RFC822Size, chunk: int64(chunkBytes), data: item.FindBodySection(section)}
		msg := automationMail(item, reader)
		if reader.failed {
			return imapMailboxRead{}, host.StoredStatus("imap_read_failed", "Could not read the rest of an IMAP message. The check will retry.")
		}
		result.messages = append(result.messages, msg)
	}
	// UID FETCH skips messages expunged since the first fetch. A response
	// with an envelope but no body still produces an event.
	return result, ""
}

// Fetch the next range only when the MIME parser needs it. Large attachments
// after a complete plain-text body need not be transferred.
type imapBodyReader struct {
	client              *imapclient.Client
	uid                 imap.UID
	size, offset, chunk int64
	data                []byte
	failed              bool
}

func (r *imapBodyReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		if r.offset >= r.size || r.offset == 0 {
			return 0, io.EOF
		}
		section := &imap.FetchItemBodySection{Peek: true, Partial: &imap.SectionPartial{Offset: r.offset, Size: r.chunk}}
		parts, err := r.client.Fetch(imap.UIDSetNum(r.uid), &imap.FetchOptions{BodySection: []*imap.FetchItemBodySection{section}}).Collect()
		if err == nil && len(parts) == 1 && parts[0].UID == r.uid {
			r.data = parts[0].FindBodySection(section)
		}
		if len(r.data) == 0 {
			r.failed = true
			return 0, io.ErrUnexpectedEOF
		}
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	r.offset += int64(n)
	return n, nil
}

func dialAutomationIMAP(ctx context.Context, host string, port int64) (net.Conn, error) {
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	var public []netip.Addr
	for _, addr := range addrs {
		if publicIMAPAddress(addr) {
			public = append(public, addr.Unmap())
		}
	}
	if len(public) == 0 {
		return nil, errors.New("IMAP host has no public addresses")
	}
	dialer := tls.Dialer{
		Config: &tls.Config{
			MinVersion: tls.VersionTLS12,
			ServerName: host,
		},
	}
	for _, addr := range public {
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(addr.String(), strconv.FormatInt(port, 10)))
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, errors.New("could not establish TLS with the IMAP host")
}

var (
	imapIPv6Global = netip.MustParsePrefix("2000::/3")
	// Special-purpose blocks that IsGlobalUnicast accepts.
	imapSpecialAddresses = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("192.31.196.0/24"),
		netip.MustParsePrefix("192.52.193.0/24"),
		netip.MustParsePrefix("192.88.99.0/24"),
		netip.MustParsePrefix("192.175.48.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("2001::/23"),
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("2002::/16"),
		netip.MustParsePrefix("2620:4f:8000::/48"),
		netip.MustParsePrefix("3fff::/20"),
	}
)

func publicIMAPAddress(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.Zone() != "" || addr.Is6() && !imapIPv6Global.Contains(addr) {
		return false
	}
	for _, prefix := range imapSpecialAddresses {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

func automationMail(item *imapclient.FetchMessageBuffer, body io.Reader) AutomationIMAPMessage {
	result := AutomationIMAPMessage{UID: int64(item.UID)}
	if item.Envelope != nil {
		result.Subject = strings.ToValidUTF8(item.Envelope.Subject, "\uFFFD")
		senders := make([]string, 0, len(item.Envelope.From))
		for _, sender := range item.Envelope.From {
			if address := sender.Addr(); address != "" {
				senders = append(senders, address)
			}
		}
		result.From = strings.ToValidUTF8(strings.Join(senders, ", "), "\uFFFD")
	}
	result.Body, result.BodyStatus = imapMailBody(body, false)
	return result
}

func imapMailBody(raw io.Reader, partial bool) (string, string) {
	buffer := bufio.NewReader(raw)
	if _, err := buffer.Peek(1); err != nil {
		return "", "unavailable"
	}
	reader, _ := mail.CreateReader(buffer)
	if reader == nil {
		return "", "unavailable"
	}
	defer reader.Close()
	rootType, _, _ := reader.Header.ContentType()
	partialSinglePart := partial && !strings.HasPrefix(rootType, "multipart/")
	var htmlBody, htmlStatus string
	for {
		part, err := reader.NextPart()
		if part == nil {
			break
		}
		header, ok := part.Header.(*mail.InlineHeader)
		if !ok || err != nil {
			continue
		}
		mediaType, _, err := header.ContentType()
		if err != nil || (mediaType != "text/plain" && mediaType != "text/html") {
			continue
		}
		body, bodyErr := io.ReadAll(part.Body)
		if len(body) == 0 && bodyErr != nil {
			continue
		}
		value := string(body)
		if mediaType == "text/html" {
			value = imapHTMLText(body)
		}
		value = strings.TrimSpace(strings.ToValidUTF8(value, "\uFFFD"))
		truncated := partialSinglePart || bodyErr != nil
		status := ""
		if truncated {
			status = "truncated"
		}
		if mediaType == "text/plain" {
			return value, status
		}
		if htmlBody == "" {
			htmlBody, htmlStatus = value, status
		}
	}
	if htmlBody != "" {
		return htmlBody, htmlStatus
	}
	return "", "unavailable"
}

func imapHTMLText(body []byte) string {
	tokenizer := html.NewTokenizer(bytes.NewReader(body))
	var text strings.Builder
	hidden := ""
	for {
		switch token := tokenizer.Next(); token {
		case html.ErrorToken:
			return strings.Join(strings.Fields(text.String()), " ")
		case html.TextToken:
			if hidden == "" {
				text.Write(tokenizer.Text())
			}
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			tag, _ := tokenizer.TagName()
			name := string(tag)
			if hidden != "" {
				if token == html.EndTagToken && name == hidden {
					hidden = ""
				}
				continue
			}
			switch name {
			case "head", "script", "style", "template":
				if token == html.StartTagToken {
					hidden = name
				}
			case "br", "p", "div", "tr", "td", "li", "hr", "h1", "h2", "h3", "h4", "h5", "h6":
				text.WriteByte(' ')
			}
		}
	}
}
