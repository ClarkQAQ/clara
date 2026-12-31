package auth

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http/httptest"
	"net/mail"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"clara/internal/config"
)

func TestSMTPSenderTLS(t *testing.T) {
	certificateServer := httptest.NewTLSServer(nil)
	certificateServer.Close()
	trusted := x509.NewCertPool()
	trusted.AddCert(certificateServer.Certificate())
	tlsConfig := &tls.Config{Certificates: certificateServer.TLS.Certificates, MinVersion: tls.VersionTLS12}
	for _, mode := range []string{"starttls", "tls"} {
		t.Run(mode, func(t *testing.T) {
			listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			result := make(chan error, 1)
			go func() {
				conn, err := listener.Accept()
				if err == nil {
					defer conn.Close()
					err = receiveSMTPMessage(conn, tlsConfig, mode == "starttls")
				}
				result <- err
			}()
			sender, err := newSMTPSender(config.Env{SMTPAddr: listener.Addr().String(), SMTPFrom: "sender@example.test",
				SMTPUsername: "tester", SMTPPassword: "secret", SMTPTLSMode: mode})
			if err != nil {
				t.Fatal(err)
			}
			sender.tls.RootCAs = trusted
			if err := sender.send(t.Context(), "recipient@example.test", "\u9a8c\u8bc1\u7801", "\u4f60\u7684\u9a8c\u8bc1\u7801\u4e3a 123456\u3002\r\n"); err != nil {
				t.Fatal(err)
			}
			if err := <-result; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func receiveSMTPMessage(conn net.Conn, tlsConfig *tls.Config, upgrade bool) error {
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	if !upgrade {
		conn = tls.Server(conn, tlsConfig)
	}
	peer := textproto.NewConn(conn)
	if err := peer.PrintfLine("220 localhost SMTP ready"); err != nil {
		return err
	}
	exchange := func(prefix, reply string) error {
		command, err := peer.ReadLine()
		if err != nil {
			return err
		}
		if !strings.HasPrefix(command, prefix) {
			return fmt.Errorf("expected SMTP command beginning with %q", prefix)
		}
		return peer.PrintfLine("%s", reply)
	}
	if upgrade {
		if err := exchange("EHLO ", "250-localhost\r\n250 STARTTLS"); err != nil {
			return err
		}
		if err := exchange("STARTTLS", "220 ready for TLS"); err != nil {
			return err
		}
		peer = textproto.NewConn(tls.Server(conn, tlsConfig))
	}
	for _, command := range []struct{ prefix, reply string }{
		{"EHLO ", "250-localhost\r\n250 AUTH PLAIN"},
		{"AUTH PLAIN AHRlc3RlcgBzZWNyZXQ=", "235 authentication successful"},
		{"MAIL FROM:<sender@example.test>", "250 accepted"},
		{"RCPT TO:<recipient@example.test>", "250 accepted"},
		{"DATA", "354 awaiting message data"},
	} {
		if err := exchange(command.prefix, command.reply); err != nil {
			return err
		}
	}
	data, err := peer.ReadDotBytes()
	if err != nil {
		return err
	}
	message, err := mail.ReadMessage(bytes.NewReader(data))
	if err != nil {
		return err
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(message.Header.Get("Subject"))
	if err != nil || subject != "\u9a8c\u8bc1\u7801" {
		return errors.New("could not read UTF-8 subject")
	}
	body, err := io.ReadAll(quotedprintable.NewReader(message.Body))
	if err != nil || !strings.Contains(string(body), "\u4f60\u7684\u9a8c\u8bc1\u7801\u4e3a 123456\u3002") {
		return errors.New("could not read UTF-8 message body")
	}
	if err := peer.PrintfLine("250 queued"); err != nil {
		return err
	}
	return exchange("QUIT", "221 goodbye")
}
