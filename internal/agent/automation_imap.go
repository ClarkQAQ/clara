package agent

import (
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
	"unicode/utf8"

	"clara-cloud/internal/db/entstore"
	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	_ "github.com/emersion/go-message/charset"
	"github.com/emersion/go-message/mail"
	"golang.org/x/net/html"
)

const (
	automationIMAPScanInterval = 5 * time.Second
	automationIMAPPollInterval = time.Minute
	automationIMAPTimeout      = 20 * time.Second
	automationIMAPParallel     = 4
	automationIMAPUIDWindow    = 1024
	automationIMAPBatch        = 20
	automationIMAPRawLimit     = 128 << 10
	automationIMAPBodyLimit    = 8 << 10
	automationIMAPWireLimit    = 4 << 20
)

type imapMailboxRead struct {
	uidValidity int64
	lastUID     int64
	messages    []AutomationIMAPMessage
	more        bool
}

func (s *Service) RunAutomationIMAP(ctx context.Context) {
	ticker := time.NewTicker(automationIMAPScanInterval)
	defer ticker.Stop()
	pollCtx := entstore.WithoutDebugLogging(ctx)
	for ctx.Err() == nil {
		polls, err := s.DueAutomationIMAPPolls(pollCtx, now())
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
		status = storedStatus("imap_credentials_unavailable", "Could not read the IMAP credentials.")
	} else {
		operation, cancel := context.WithTimeout(ctx, automationIMAPTimeout)
		result, status = readAutomationIMAP(operation, poll, password, dialAutomationIMAP)
		if status != "" && errors.Is(operation.Err(), context.DeadlineExceeded) {
			status = storedStatus("imap_timeout", "The IMAP check timed out and will retry.")
		}
		cancel()
	}
	if ctx.Err() != nil {
		return
	}
	nextPollAt := time.Now().Add(automationIMAPPollInterval).UnixMilli()
	if result.more {
		nextPollAt = now()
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

func readAutomationIMAP(ctx context.Context, poll AutomationIMAPPoll, password string, dial imapDial) (imapMailboxRead, string) {
	conn, err := dial(ctx, poll.IMAPHost, poll.IMAPPort)
	if err != nil {
		return imapMailboxRead{}, storedStatus("imap_connect_failed", "Could not connect to the IMAP server. Check the host, port, and TLS certificate.")
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	limited := imapReadConnection{Conn: conn, reader: io.LimitReader(conn, automationIMAPWireLimit)}
	client := imapclient.New(limited, nil)
	defer client.Close()
	if err := client.Login(poll.IMAPUsername, password).Wait(); err != nil {
		return imapMailboxRead{}, storedStatus("imap_login_failed", "IMAP login failed. Check the username and app password.")
	}
	mailbox, err := client.Select(poll.IMAPMailbox, &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil || mailbox.UIDValidity == 0 || mailbox.UIDNext == 0 {
		return imapMailboxRead{}, storedStatus("imap_mailbox_failed", "Could not read the IMAP mailbox. Check the folder setting.")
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
		return imapMailboxRead{}, storedStatus("imap_read_failed", "Could not read new IMAP messages. The check will retry.")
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

	section := &imap.FetchItemBodySection{Peek: true, Partial: &imap.SectionPartial{Size: automationIMAPRawLimit}}
	data, err := client.Fetch(imap.UIDSetNum(uids...), &imap.FetchOptions{
		Envelope: true, RFC822Size: true, BodySection: []*imap.FetchItemBodySection{section},
	}).Collect()
	if err != nil {
		return imapMailboxRead{}, storedStatus("imap_read_failed", "Could not read new IMAP messages. The check will retry.")
	}
	slices.SortFunc(data, func(a, b *imapclient.FetchMessageBuffer) int {
		return cmp.Compare(a.UID, b.UID)
	})
	for _, item := range data {
		result.messages = append(result.messages, automationMail(item, section))
	}
	// UID FETCH skips messages expunged since the first fetch. A response
	// with an envelope but no body still produces an event.
	return result, ""
}

type imapReadConnection struct {
	net.Conn
	reader io.Reader
}

func (c imapReadConnection) Read(p []byte) (int, error) {
	return c.reader.Read(p)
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
		NetDialer: &net.Dialer{Timeout: 5 * time.Second},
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

func automationMail(item *imapclient.FetchMessageBuffer, section *imap.FetchItemBodySection) AutomationIMAPMessage {
	result := AutomationIMAPMessage{UID: int64(item.UID)}
	if item.Envelope != nil {
		result.Subject = imapTextLimit(item.Envelope.Subject, 512)
		senders := make([]string, 0, len(item.Envelope.From))
		for _, sender := range item.Envelope.From {
			if address := sender.Addr(); address != "" {
				senders = append(senders, address)
			}
		}
		result.From = imapTextLimit(strings.Join(senders, ", "), 512)
	}
	raw := item.FindBodySection(section)
	raw = raw[:min(len(raw), automationIMAPRawLimit)]
	partial := item.RFC822Size > int64(len(raw))
	result.Body, result.BodyStatus = imapMailBody(raw, partial)
	return result
}

func imapMailBody(raw []byte, partial bool) (string, string) {
	if len(raw) == 0 {
		return "", "unavailable"
	}
	reader, _ := mail.CreateReader(bytes.NewReader(raw))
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
		truncated := partialSinglePart || bodyErr != nil || len(value) > automationIMAPBodyLimit
		status := ""
		if truncated {
			status = "truncated"
		}
		value = imapTextLimit(value, automationIMAPBodyLimit)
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

func imapTextLimit(value string, maxBytes int) string {
	value = strings.ToValidUTF8(value, "\uFFFD")
	if len(value) <= maxBytes {
		return value
	}
	for !utf8.RuneStart(value[maxBytes]) {
		maxBytes--
	}
	return value[:maxBytes]
}
