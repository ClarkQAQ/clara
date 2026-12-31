package device_test

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"sync/atomic"
	"testing"

	"clara/internal/apperror"
	"clara/internal/selected/devices/cloud"
	"clara/pkg/tool/terminal"
	"clara/pkg/util/errs"
	"golang.org/x/crypto/ssh"
)

func TestSSHTerminalKeepsOriginalHost(t *testing.T) {
	ctx := t.Context()
	service, _ := connectionTestService(t, "", "one")
	key := connectionTestKey(t, service)
	config, pin := fixtureSSHConfig(t, "target", key)
	replacement, changed := fixtureSSHConfig(t, "target", key)
	var connections atomic.Int64
	address := sshListener(t, func(conn net.Conn) {
		defer conn.Close()
		connections.Add(1)
		_, channels, requests, err := ssh.NewServerConn(conn, config)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(requests)
		incoming, ok := <-channels
		if !ok {
			return
		}
		channel, commands, err := incoming.Accept()
		if err != nil {
			return
		}
		defer channel.Close()
		command := <-commands
		if command == nil || command.Type != "exec" {
			return
		}
		_ = command.Reply(true, nil)
		var request terminal.Request
		if json.NewDecoder(channel).Decode(&request) != nil {
			return
		}
		_ = json.NewEncoder(channel).Encode(terminal.Frame{Running: request.Op == "open"})
		_, _ = channel.SendRequest("exit-status", false, binary.BigEndian.AppendUint32(nil, 0))
	})
	host := device.Config{AccountID: "one", Alias: "work", Address: address, Username: "target", Enabled: true}
	if err := service.Put(ctx, host); err != nil {
		t.Fatal(err)
	}
	frame, err := service.SSHTerminal(ctx, "one", "work", terminal.Request{ID: "term_build", Op: "open"})
	if err != nil || !frame.Running || frame.SSHTarget.Fingerprint != pin || frame.SSHTarget.Username != "target" {
		t.Fatalf("first handshake: %+v %v", frame, err)
	}
	closeWindow := terminal.Request{ID: "term_build", Op: "close", SSHTarget: frame.SSHTarget}
	for _, value := range []terminal.SSHTarget{{Fingerprint: changed, Username: "target"}, {Fingerprint: pin, Username: "other"}} {
		host.Fingerprint, host.Username = value.Fingerprint, value.Username
		if err := service.Put(ctx, host); err != nil {
			t.Fatal(err)
		}
		if _, err := service.SSHTerminal(ctx, "one", "work", closeWindow); !device.TerminalClosePending("ssh", err) || connections.Load() != 1 {
			t.Fatalf("retried on a replacement target: %v", err)
		}
	}
	host.Username = "target"
	if err := service.Put(ctx, host); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SSHTerminal(ctx, "one", "work", closeWindow); err != nil || connections.Load() != 2 {
		t.Fatalf("original host: %v", err)
	}
	host.Address = sshListener(t, func(conn net.Conn) {
		defer conn.Close()
		if _, _, _, err := ssh.NewServerConn(conn, replacement); err == nil {
			t.Error("accepted replacement host key")
		}
	})
	if err := service.Put(ctx, host); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SSHTerminal(ctx, "one", "work", closeWindow); !device.TerminalClosePending("ssh", err) {
		t.Fatalf("host key changed at handshake: %v", err)
	}
	host.Address = sshListener(t, func(conn net.Conn) { _ = conn.Close() })
	if err := service.Put(ctx, host); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SSHTerminal(ctx, "one", "work", closeWindow); !device.TerminalClosePending("ssh", err) {
		t.Fatalf("connection interrupted at handshake: %v", err)
	}
}

func TestTerminalCloseRejected(t *testing.T) {
	for _, scheme := range []string{"device", "ssh", "container"} {
		for _, err := range []error{errs.ErrForbidden, errs.ErrUnauthorized, errs.ErrUnsupported, device.ErrInvalid,
			context.DeadlineExceeded, &net.OpError{Op: "dial", Err: errors.New("database failure")}} {
			if device.TerminalClosePending(scheme, err) {
				t.Fatalf("accepted rejected %s close: %v", scheme, err)
			}
		}
	}
}

func TestSSHTerminalDisabledOrDenied(t *testing.T) {
	ctx := t.Context()
	service, _ := connectionTestService(t, "", "one")
	config, pin := fixtureSSHConfig(t, "other", connectionTestKey(t, service))
	address := sshListener(t, func(conn net.Conn) {
		defer conn.Close()
		_, _, _, _ = ssh.NewServerConn(conn, config)
	})
	host := device.Config{AccountID: "one", Alias: "work", Address: address, Username: "target", Fingerprint: pin, Enabled: true}
	if err := service.Put(ctx, host); err != nil {
		t.Fatal(err)
	}
	closeWindow := func() error {
		_, err := service.SSHTerminal(ctx, "one", "work", terminal.Request{Op: "close", ID: "term_work",
			SSHTarget: terminal.SSHTarget{Fingerprint: pin, Username: "target"}})
		return err
	}
	err := closeWindow()
	if detail, _ := apperror.Details(err); detail.Reason != "terminal_ssh_access" ||
		!errors.Is(err, fs.ErrPermission) || device.TerminalClosePending("ssh", err) {
		t.Fatalf("SSH login rejection: %v", err)
	}
	if err := service.SetEnabled(ctx, "one", "work", false); err != nil {
		t.Fatal(err)
	}
	if err := closeWindow(); !device.TerminalClosePending("ssh", err) {
		t.Fatalf("paused connection: %v", err)
	}
	service.SetSSHEnabled(false)
	if err := closeWindow(); !errors.Is(err, device.ErrSSHDisabled) || device.TerminalClosePending("ssh", err) {
		t.Fatalf("disabled SSH: %v", err)
	}
}
