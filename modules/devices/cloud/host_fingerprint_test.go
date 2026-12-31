package device_test

import (
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/internal/selected/devices/cloud"
	"clara/pkg/tool/shell"
	"golang.org/x/crypto/ssh"
)

func TestSSHProbeLearnsOptionalHostFingerprint(t *testing.T) {
	ctx := t.Context()
	service, _ := connectionTestService(t, "", "one", "two")
	clientKey := connectionTestKey(t, service)
	original, originalPin := fixtureSSHConfig(t, "target", clientKey)
	replacement, _ := fixtureSSHConfig(t, "target", clientKey)
	var server atomic.Pointer[ssh.ServerConfig]
	server.Store(original)
	address := sshListener(t, func(conn net.Conn) { serveSSH(conn, server.Load()) })
	value := device.Config{AccountID: "one", Alias: "target", Address: address, Username: "target", Enabled: true}
	bad := value
	bad.Fingerprint = "SHA256:invalid"
	if err := service.Put(ctx, bad); !errors.Is(err, device.ErrInvalid) {
		t.Fatalf("accepted malformed host fingerprint: %v", err)
	}
	for _, owner := range []string{"one", "two"} {
		item := value
		item.AccountID = owner
		if err := service.Put(ctx, item); err != nil {
			t.Fatalf("save SSH connection with no host fingerprint: %v", err)
		}
		assertHostFingerprint(t, service, owner, item.Alias, "")
	}
	pendingRunner, err := service.Runner(ctx, "one", value.Alias)
	if err != nil {
		t.Fatal(err)
	}
	if up, stage, alias, err := service.Probe(ctx, "one", value.Alias); err != nil || !up || stage != "" || alias != "" {
		t.Fatalf("first probe: up=%t stage=%q alias=%q err=%v", up, stage, alias, err)
	}
	assertHostFingerprint(t, service, "one", value.Alias, originalPin)
	assertHostFingerprint(t, service, "two", value.Alias, "")
	server.Store(replacement)
	process, err := pendingRunner.Start(ctx, shell.Spec{Command: "echo denied"})
	if process != nil {
		_ = process.Close()
	}
	if err == nil {
		t.Fatal("a prepared connection accepted a conflicting first host fingerprint")
	}
	assertHostFingerprint(t, service, "one", value.Alias, originalPin)

	value.Enabled = false
	host, port, err := net.SplitHostPort(value.Address)
	if err != nil {
		t.Fatal(err)
	}
	value.Address = net.JoinHostPort(host, "0"+port)
	if err := service.Put(ctx, value); err != nil {
		t.Fatal(err)
	}
	assertHostFingerprint(t, service, "one", value.Alias, originalPin)
	if err := service.SetEnabled(ctx, "one", value.Alias, true); err != nil {
		t.Fatal(err)
	}
	if up, stage, alias, err := service.Probe(ctx, "one", value.Alias); err != nil || up || stage != "target-auth" || alias != value.Alias {
		t.Fatalf("probe after server key changed: up=%t stage=%q alias=%q err=%v", up, stage, alias, err)
	}
	assertHostFingerprint(t, service, "one", value.Alias, originalPin)
}

func TestSSHCommandLearnsBothHostFingerprintsThroughJump(t *testing.T) {
	ctx := t.Context()
	service, _ := connectionTestService(t, "", "one")
	clientKey := connectionTestKey(t, service)
	const targetPrivate = "lab-target.invalid:22"
	targetConfig, targetPin := fixtureSSHConfig(t, "target", clientKey)
	targetAddress := sshListener(t, func(conn net.Conn) { serveSSH(conn, targetConfig) })
	jumpConfig, jumpPin := fixtureSSHConfig(t, "jump", clientKey)
	jumpAddress := sshListener(t, func(conn net.Conn) { serveForwardingSSH(conn, jumpConfig, targetPrivate, targetAddress, false) })
	for _, value := range []device.Config{
		{AccountID: "one", Alias: "jump", Address: jumpAddress, Username: "jump", Enabled: true},
		{AccountID: "one", Alias: "target", Address: targetPrivate, Username: "target", JumpAlias: "jump", Enabled: true},
	} {
		if err := service.Put(ctx, value); err != nil {
			t.Fatal(err)
		}
		assertHostFingerprint(t, service, "one", value.Alias, "")
	}
	runner, err := service.Runner(ctx, "one", "target")
	if err != nil {
		t.Fatal(err)
	}
	process, err := runner.Start(ctx, shell.Spec{Command: "echo reached-target"})
	if err != nil {
		t.Fatal(err)
	}
	defer process.Close()
	result, err := process.Poll(ctx, time.Second)
	if err != nil || result.Running || !strings.Contains(result.Output, "reached-target") {
		t.Fatalf("SSH command through newly pinned hosts: %+v, %v", result, err)
	}
	assertHostFingerprint(t, service, "one", "jump", jumpPin)
	assertHostFingerprint(t, service, "one", "target", targetPin)
}

func TestSSHHandshakeCannotPinEditedConnection(t *testing.T) {
	ctx := t.Context()
	service, _ := connectionTestService(t, "", "one")
	clientKey := connectionTestKey(t, service)
	oldConfig, _ := fixtureSSHConfig(t, "target", clientKey)
	newConfig, newPin := fixtureSSHConfig(t, "target", clientKey)
	accepted := make(chan struct{}, 1)
	resume := make(chan struct{})
	oldAddress := sshListener(t, func(conn net.Conn) {
		accepted <- struct{}{}
		select {
		case <-resume:
			serveSSH(conn, oldConfig)
		case <-ctx.Done():
			_ = conn.Close()
		}
	})
	newAddress := sshListener(t, func(conn net.Conn) { serveSSH(conn, newConfig) })
	value := device.Config{AccountID: "one", Alias: "target", Address: oldAddress, Username: "target", Enabled: true}
	if err := service.Put(ctx, value); err != nil {
		t.Fatal(err)
	}
	runner, err := service.Runner(ctx, "one", value.Alias)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		process, err := runner.Start(ctx, shell.Spec{Command: "echo stale"})
		if process != nil {
			_ = process.Close()
		}
		done <- err
	}()
	select {
	case <-accepted:
	case err := <-done:
		t.Fatalf("connection ended before it reached the old host: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("connection did not reach the old host")
	}
	value.Address = newAddress
	if err := service.Put(ctx, value); err != nil {
		t.Fatal(err)
	}
	close(resume)
	select {
	case err := <-done:
		if !errors.Is(err, device.ErrDeviceChanged) {
			t.Fatalf("stale handshake returned %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stale handshake did not finish")
	}
	assertHostFingerprint(t, service, "one", value.Alias, "")
	if up, stage, alias, err := service.Probe(ctx, "one", value.Alias); err != nil || !up || stage != "" || alias != "" {
		t.Fatalf("edited connection probe: up=%t stage=%q alias=%q err=%v", up, stage, alias, err)
	}
	assertHostFingerprint(t, service, "one", value.Alias, newPin)
}

func connectionTestKey(t *testing.T, service *device.Service) string {
	t.Helper()
	keys, err := service.Keys(t.Context(), "one")
	if err != nil || len(keys) != 1 {
		t.Fatalf("load default key: %d keys, %v", len(keys), err)
	}
	return keys[0].Fingerprint
}

func assertHostFingerprint(t *testing.T, service *device.Service, account, alias, want string) {
	t.Helper()
	devices, _, err := service.ListWithKeys(t.Context(), account)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range devices {
		if item.Alias == alias {
			if item.Fingerprint != want {
				t.Fatalf("%s/%s host fingerprint = %q, want %q", account, alias, item.Fingerprint, want)
			}
			return
		}
	}
	t.Fatalf("connection %s/%s is missing", account, alias)
}
