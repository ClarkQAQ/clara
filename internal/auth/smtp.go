package auth

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"clara/internal/config"
	"clara/internal/runtimesettings"
)

type smtpSender struct {
	settings *runtimesettings.Store
	address  string
	from     string
	auth     smtp.Auth
	tls      *tls.Config
	startTLS bool
}

func newSMTPSender(cfg config.Env) (*smtpSender, error) {
	if cfg.SMTPAddr == "" && cfg.SMTPFrom == "" && cfg.SMTPUsername == "" && cfg.SMTPPassword == "" {
		return nil, nil
	}
	host, port, err := net.SplitHostPort(cfg.SMTPAddr)
	portNumber, portErr := strconv.Atoi(port)
	if err != nil || host == "" || strings.ContainsAny(host, " /\t\r\n") || portErr != nil || portNumber <= 0 || portNumber > 65535 {
		return nil, errors.New("SMTP_ADDR must contain a valid host and port")
	}
	from, err := mail.ParseAddress(cfg.SMTPFrom)
	if err != nil || from.Address != cfg.SMTPFrom || len(from.Address) > 254 {
		return nil, errors.New("SMTP_FROM must contain a single email address")
	}
	if (cfg.SMTPUsername == "") != (cfg.SMTPPassword == "") {
		return nil, errors.New("SMTP_USERNAME and SMTP_PASSWORD must be configured together")
	}
	mode := cfg.SMTPTLSMode
	if mode == "" {
		mode = "starttls"
	}
	if mode != "starttls" && mode != "tls" {
		return nil, errors.New("SMTP_TLS_MODE must be starttls or tls")
	}
	sender := &smtpSender{
		address:  cfg.SMTPAddr,
		from:     from.Address,
		tls:      &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12},
		startTLS: mode == "starttls",
	}
	if cfg.SMTPUsername != "" {
		sender.auth = smtp.PlainAuth("", cfg.SMTPUsername, cfg.SMTPPassword, host)
	}
	return sender, nil
}

func (s *smtpSender) send(ctx context.Context, recipient, subject, body string) error {
	ctx, cancel := context.WithTimeout(ctx, s.settings.Limits().SMTPTimeout)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", s.address)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	var transport net.Conn = conn
	if !s.startTLS {
		secure := tls.Client(conn, s.tls)
		if err := secure.HandshakeContext(ctx); err != nil {
			return err
		}
		transport = secure
	}
	client, err := smtp.NewClient(transport, s.tls.ServerName)
	if err != nil {
		return err
	}
	defer client.Close()
	if s.startTLS {
		if err := client.StartTLS(s.tls); err != nil {
			return err
		}
	}
	if s.auth != nil {
		if err := client.Auth(s.auth); err != nil {
			return err
		}
	}
	if err := client.Mail(s.from); err != nil {
		return err
	}
	if err := client.Rcpt(recipient); err != nil {
		return err
	}
	data, err := client.Data()
	if err != nil {
		return err
	}
	from := (&mail.Address{Address: s.from}).String()
	to := (&mail.Address{Address: recipient}).String()
	_, err = fmt.Fprintf(data, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n",
		from, to, mime.QEncoding.Encode("UTF-8", subject), time.Now().Format(time.RFC1123Z))
	if err != nil {
		return err
	}
	encoder := quotedprintable.NewWriter(data)
	if _, err := encoder.Write([]byte(body)); err != nil {
		return err
	}
	if err := encoder.Close(); err != nil {
		return err
	}
	if err := data.Close(); err != nil {
		return err
	}
	_ = client.Quit()
	return nil
}
