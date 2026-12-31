package device_test

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/selected/devices/cloud"
	"golang.org/x/crypto/ssh"
)

func serveStatusSSH(conn net.Conn, config *ssh.ServerConfig, run func(string) (string, int)) {
	defer conn.Close()
	_, channels, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	incoming := <-channels
	if incoming == nil {
		return
	}
	channel, requests, err := incoming.Accept()
	if err != nil {
		return
	}
	defer channel.Close()
	req := <-requests
	var payload struct{ Command string }
	if req == nil || req.Type != "exec" || ssh.Unmarshal(req.Payload, &payload) != nil {
		return
	}
	output, code := run(payload.Command)
	if code < 0 {
		_ = req.Reply(false, nil)
		return
	}
	_ = req.Reply(true, nil)
	_, _ = channel.Write([]byte(output))
	_, _ = channel.SendRequest("exit-status", false, binary.BigEndian.AppendUint32(nil, uint32(code)))
}

const sshStatusOutput = "Welcome to test\r\nclara.status.os=macos\nclara.status.hostname=work.local\n" +
	"clara.status.arch=arm64\nclara.status.cpus=8\nclara.status.memory_bytes=1024\nclara.status.memory_available=0\n" +
	"clara.status.disk_bytes=9000\nclara.status.disk_used=4500\nclara.status.volume=/\n" +
	"clara.status.cpu_percent=50\nclara.status.load_1=0\n"

func TestSSHStatus(t *testing.T) {
	ctx := t.Context()
	s, _ := connectionTestService(t, "", "one", "two")
	key := connectionTestKey(t, s)
	host, pin := fixtureSSHConfig(t, "target", key)
	other, _ := fixtureSSHConfig(t, "target", key)
	var calls atomic.Int32
	var restricted, replaced atomic.Bool
	address := sshListener(t, func(conn net.Conn) {
		config := host
		if replaced.Load() {
			config = other
		}
		serveStatusSSH(conn, config, func(command string) (string, int) {
			calls.Add(1)
			switch {
			case restricted.Load():
				return "", -1
			case command == "uname -s":
				return "Login banner\nDarwin\n", 0
			case strings.HasPrefix(command, "sh -c ") && strings.Contains(command, "vm_stat"):
				return sshStatusOutput, 0
			default:
				return "unknown command", 1
			}
		})
	})
	value := device.Config{AccountID: "one", Alias: "work", Username: "target", Address: address, Enabled: true}
	if err := s.Put(ctx, value); err != nil {
		t.Fatal(err)
	}
	query := func() device.Status {
		t.Helper()
		d, err := s.CollectStatus(ctx, "one", "ssh", "work")
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if _, err := s.Status(ctx, "two", "ssh", "work"); !ent.IsNotFound(err) {
		t.Fatalf("wrong owner: %v", err)
	}
	if before, err := s.Status(ctx, "one", "ssh", "work"); err != nil || before.Reason != "device_status_pending" || calls.Load() != 0 {
		t.Fatalf("initial read: %+v %v", before, err)
	}
	current := query()
	if current.State != "online" || current.Reason != "" || current.Usage == nil || *current.Usage.MemoryPercent != 100 ||
		current.Spec.Hostname != "work.local" || current.LastSeenAt == 0 || current.SampledAt != current.SpecSampledAt {
		t.Fatalf("initial: %+v", current)
	}
	assertHostFingerprint(t, s, "one", "work", pin)
	cached, err := s.Status(ctx, "one", "ssh", "work")
	if err != nil || cached.CheckedAt != current.SampledAt || cached.State != "online" || cached.Usage == nil || calls.Load() != 2 {
		t.Fatalf("unexpected snapshot: %+v %v (%d commands)", cached, err, calls.Load())
	}
	if d := query(); calls.Load() != 3 || d.Reason != "" {
		t.Fatalf("refresh: %+v (%d commands)", d, calls.Load())
	}
	restricted.Store(true)
	denied := query()
	if denied.State != "online" || denied.Usage != nil || denied.Reason != "device_status_restricted" || *denied.Spec != *current.Spec {
		t.Fatalf("SSH without exec: %+v", denied)
	}
	if d, err := s.Status(ctx, "one", "ssh", "work"); err != nil || d.State != "online" || d.Usage != nil || d.Reason != denied.Reason {
		t.Fatalf("restricted snapshot: %+v %v", d, err)
	}
	replaced.Store(true)
	if d := query(); d.State != "unknown" || d.Reason != "device_status_unreachable" || d.Usage != nil ||
		d.LastSeenAt != denied.LastSeenAt || *d.Spec != *current.Spec {
		t.Fatalf("changed fingerprint: %+v", d)
	}
	if d, err := s.Status(ctx, "one", "ssh", "work"); err != nil || d.State != "unknown" || d.Usage != nil || d.Reason != "device_status_unreachable" || d.LastSeenAt != denied.LastSeenAt {
		t.Fatalf("unreachable snapshot: %+v %v", d, err)
	}
	s.SetSSHEnabled(false)
	if d := query(); d.Reason != "ssh_disabled" || d.Usage != nil || d.Spec == nil {
		t.Fatalf("disabled: %+v", d)
	}
	s.SetSSHEnabled(true)
	if d, err := s.Status(ctx, "one", "ssh", "work"); err != nil || d.Reason != "device_status_pending" || d.Spec == nil {
		t.Fatalf("re-enabled: %+v %v", d, err)
	}
	if err := s.SetEnabled(ctx, "one", "work", false); err != nil {
		t.Fatal(err)
	}
	if d := query(); d.Enabled || d.Reason != "device_paused" || d.Spec == nil || d.Usage != nil {
		t.Fatalf("paused: %+v", d)
	}
	value.Username, value.Enabled = "new-user", false
	if err := s.Put(ctx, value); err != nil {
		t.Fatal(err)
	}
	if d := query(); d.Spec != nil || d.SpecSampledAt != 0 || d.LastSeenAt != 0 {
		t.Fatalf("inherited another target's sample: %+v", d)
	}
}

func TestSSHStatusCancelAndReplace(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s, _ := connectionTestService(t, "", "one")
	host, _ := fixtureSSHConfig(t, "target", connectionTestKey(t, s))
	started, finish := make(chan struct{}), make(chan struct{})
	address := sshListener(t, func(conn net.Conn) {
		serveStatusSSH(conn, host, func(command string) (string, int) {
			if command == "uname -s" {
				return "command not found", 1
			}
			if !strings.HasPrefix(command, "powershell.exe -NoProfile -NonInteractive -EncodedCommand ") {
				return "", -1
			}
			select {
			case started <- struct{}{}:
			case <-ctx.Done():
			}
			select {
			case <-finish:
			case <-ctx.Done():
			}
			return strings.Replace(sshStatusOutput, "macos", "windows", 1), 0
		})
	})
	value := device.Config{AccountID: "one", Alias: "work", Username: "target", Address: address, Enabled: true}
	if err := s.Put(ctx, value); err != nil {
		t.Fatal(err)
	}
	run := func(query context.Context) <-chan error {
		t.Helper()
		done := make(chan error, 1)
		go func() {
			_, err := s.CollectStatus(query, "one", "ssh", "work")
			done <- err
		}()
		select {
		case <-started:
		case err := <-done:
			t.Fatalf("query ended before sampling: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		return done
	}
	query, stop := context.WithCancel(ctx)
	done := run(query)
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	done = run(ctx)
	if err := s.Delete(ctx, "one", "work"); err != nil {
		t.Fatal(err)
	}
	value.Enabled = false
	if err := s.Put(ctx, value); err != nil {
		t.Fatal(err)
	}
	close(finish)
	if err := <-done; !errors.Is(err, device.ErrDeviceChanged) {
		t.Fatalf("replaced host: %v", err)
	}
	if d, err := s.Status(ctx, "one", "ssh", "work"); err != nil || d.Spec != nil || d.LastSeenAt != 0 {
		t.Fatalf("stale sample: %+v %v", d, err)
	}
}

func TestSSHStatusJumpAndProbeHistory(t *testing.T) {
	ctx := t.Context()
	s, _ := connectionTestService(t, "", "one")
	key := connectionTestKey(t, s)
	target, _ := fixtureSSHConfig(t, "target", key)
	const address = "work.invalid:22"
	dest := sshListener(t, func(conn net.Conn) {
		serveStatusSSH(conn, target, func(command string) (string, int) {
			if command == "uname -s" {
				return "Darwin", 0
			}
			return sshStatusOutput, 0
		})
	})
	gateway, _ := fixtureSSHConfig(t, "jump", key)
	var unavailable atomic.Bool
	jump := sshListener(t, func(conn net.Conn) {
		if unavailable.Load() {
			_ = conn.Close()
			return
		}
		serveForwardingSSH(conn, gateway, address, dest, true)
	})
	gw := device.Config{AccountID: "one", Alias: "jump", Address: jump, Username: "jump", Enabled: true}
	if err := s.Put(ctx, gw); err != nil {
		t.Fatal(err)
	}
	if ok, _, _, err := s.Probe(ctx, "one", "jump"); !ok || err != nil {
		t.Fatalf("first probe: %v, %v", ok, err)
	}
	past := s.DB.Device.Query().OnlyX(ctx)
	if past.LastSeenAt == 0 || past.LastSeenAt != past.CheckedAt {
		t.Fatalf("successful check: %d %d", past.LastSeenAt, past.CheckedAt)
	}
	s.DB.Device.UpdateOne(past).SetLastSeenAt(0).ExecX(ctx)
	unavailable.Store(true)
	if ok, _, _, err := s.Probe(ctx, "one", "jump"); ok || err != nil {
		t.Fatalf("failed probe: %v, %v", ok, err)
	}
	if d, err := s.Status(ctx, "one", "ssh", "jump"); err != nil || d.LastSeenAt != past.CheckedAt || d.Usage != nil {
		t.Fatalf("lost the previous successful probe: %+v %v", d, err)
	}
	unavailable.Store(false)
	if err := s.Put(ctx, device.Config{AccountID: "one", Alias: "target", Address: address, Username: "target", JumpAlias: "jump", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if d, err := s.CollectStatus(ctx, "one", "ssh", "target"); err != nil || d.State != "online" || d.Spec == nil || d.Usage == nil {
		t.Fatalf("through jump: %+v %v", d, err)
	}
	if err := s.SetEnabled(ctx, "one", "jump", false); err != nil {
		t.Fatal(err)
	}
	if d, err := s.CollectStatus(ctx, "one", "ssh", "target"); err != nil || d.State != "unknown" || d.Spec == nil || d.Usage != nil {
		t.Fatalf("paused jump: %+v %v", d, err)
	}
	gw.Username, gw.Enabled = "changed", false
	if err := s.Put(ctx, gw); err != nil {
		t.Fatal(err)
	}
	if d, err := s.Status(ctx, "one", "ssh", "target"); err != nil || d.Spec != nil || d.LastSeenAt != 0 {
		t.Fatalf("changed route: %+v %v", d, err)
	}
}

func TestSSHStatusOverlapsManualProbe(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s, _ := connectionTestService(t, "", "one")
	host, _ := fixtureSSHConfig(t, "target", connectionTestKey(t, s))
	sampling, finish := make(chan struct{}), make(chan struct{})
	address := sshListener(t, func(conn net.Conn) {
		select {
		case <-sampling:
			serveForwardingSSH(conn, host, "", "", true)
			return
		default:
		}
		serveStatusSSH(conn, host, func(command string) (string, int) {
			if command == "uname -s" {
				return "Darwin", 0
			}
			close(sampling)
			select {
			case <-finish:
			case <-ctx.Done():
			}
			return sshStatusOutput, 0
		})
	})
	if err := s.Put(ctx, device.Config{AccountID: "one", Alias: "work", Username: "target", Address: address, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.CollectStatus(ctx, "one", "ssh", "work")
		done <- err
	}()
	select {
	case <-sampling:
	case err := <-done:
		t.Fatalf("check exited before sampling: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if ok, _, _, err := s.Probe(ctx, "one", "work"); err != nil || !ok {
		t.Fatalf("manual probe: %v %v", ok, err)
	}
	probe := s.DB.Device.Query().OnlyX(ctx)
	close(finish)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	row := s.DB.Device.Query().OnlyX(ctx)
	d := s.SSHStatus(row, true)
	if !row.Connected || row.CheckedAt != probe.CheckedAt || row.CheckedAt == 0 || d.CheckedAt < row.CheckedAt ||
		d.LastSeenAt < probe.LastSeenAt || d.State != "online" || d.Usage == nil {
		t.Fatalf("manual=%v, automatic=%+v", row, d)
	}
}

func TestSSHStatusDisconnectAfterPlatformCheck(t *testing.T) {
	ctx := t.Context()
	s, _ := connectionTestService(t, "", "one")
	host, _ := fixtureSSHConfig(t, "target", connectionTestKey(t, s))
	var attempts atomic.Int32
	address := sshListener(t, func(conn net.Conn) {
		if attempts.Add(1) > 1 {
			_ = conn.Close()
			return
		}
		serveStatusSSH(conn, host, func(command string) (string, int) { return "Linux", 0 })
	})
	if err := s.Put(ctx, device.Config{AccountID: "one", Alias: "work", Username: "target", Address: address, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CollectStatus(ctx, "one", "ssh", "work"); err != nil {
		t.Fatal(err)
	}
	d, err := s.Status(ctx, "one", "ssh", "work")
	if err != nil || attempts.Load() != 2 || d.State == "online" || d.Reason != "device_status_unreachable" || d.LastSeenAt != 0 || d.CheckedAt == 0 {
		t.Fatalf("second handshake: %+v %v", d, err)
	}
}
