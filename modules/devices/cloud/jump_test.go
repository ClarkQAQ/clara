package device_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/secret"
	"clara/internal/selected/devices/cloud"
	"clara/internal/selected/settings/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"clara/internal/testutil/postgresfixture"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/tool/shell"
	"golang.org/x/crypto/ssh"
)

func TestAccountKeysAndSSHConnectionChain(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		exerciseAccountKeysAndSSHConnectionChain(t, "")
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		exerciseAccountKeysAndSSHConnectionChain(t, postgresfixture.DSN(t))
	})
}

func exerciseAccountKeysAndSSHConnectionChain(t *testing.T, dsn string) {
	ctx := t.Context()
	service, root := connectionTestService(t, dsn, "one", "two")
	var defaultIDs [6]string
	var group sync.WaitGroup
	for index := range defaultIDs {
		group.Go(func() {
			keys, err := service.Keys(ctx, "one")
			if err != nil || len(keys) != 1 {
				t.Errorf("load default keys: %d keys, %v", len(keys), err)
				return
			}
			defaultIDs[index] = keys[0].ID
		})
	}
	group.Wait()
	for _, id := range defaultIDs {
		if id == "" || id != defaultIDs[0] {
			t.Fatalf("default key creation was not unique: %v", defaultIDs)
		}
	}
	keys, err := service.Keys(ctx, "one")
	if err != nil || len(keys) != 1 {
		t.Fatalf("load own keys: %d keys, %v", len(keys), err)
	}
	targetKey := keys[0]
	other, err := service.Keys(ctx, "two")
	if err != nil || len(other) != 1 || targetKey.PublicKey == other[0].PublicKey || len(targetKey.PrivateKey) != 0 {
		t.Fatalf("account keys are not isolated: %v", err)
	}
	jumpKey, err := service.CreateKey(ctx, "one", "Bastion")
	if err != nil {
		t.Fatal(err)
	}
	stored, err := service.DB.SSHKey.Get(ctx, jumpKey.ID)
	if err != nil || len(stored.PrivateKey) == 0 || bytes.Contains(stored.PrivateKey, []byte("OPENSSH PRIVATE KEY")) || len(jumpKey.PrivateKey) != 0 {
		t.Fatalf("private key storage: %v", err)
	}
	relayKey, err := service.CreateKey(ctx, "one", "Relay")
	if err != nil {
		t.Fatal(err)
	}

	const targetPrivate = "lab-target.invalid:22"
	const relayPrivate = "lab-relay.invalid:22"
	targetConfig, targetPin := fixtureSSHConfig(t, "target", targetKey.Fingerprint)
	targetAddress := sshListener(t, func(conn net.Conn) { serveSSH(conn, targetConfig) })
	relayConfig, relayPin := fixtureSSHConfig(t, "relay", relayKey.Fingerprint)
	relayAddress := sshListener(t, func(conn net.Conn) { serveForwardingSSH(conn, relayConfig, targetPrivate, targetAddress, false) })
	jumpConfig, jumpPin := fixtureSSHConfig(t, "jump", jumpKey.Fingerprint)
	jumpAddress := sshListener(t, func(conn net.Conn) { serveForwardingSSH(conn, jumpConfig, relayPrivate, relayAddress, true) })
	jump := device.Config{AccountID: "one", Alias: "bastion", Address: jumpAddress, Username: "jump", Fingerprint: jumpPin, KeyID: jumpKey.ID, Enabled: true}
	relay := device.Config{AccountID: "one", Alias: "relay", Address: relayPrivate, Username: "relay", Fingerprint: relayPin, KeyID: relayKey.ID, JumpAlias: jump.Alias, Enabled: true}
	target := device.Config{AccountID: "one", Alias: "workstation", Address: targetPrivate, Username: "target", Fingerprint: targetPin, KeyID: targetKey.ID, JumpAlias: relay.Alias, Enabled: true}
	put := func(value device.Config) {
		t.Helper()
		if err := service.Put(ctx, value); err != nil {
			t.Fatalf("save %s: %v", value.Alias, err)
		}
	}
	put(jump)
	put(relay)
	foreign := target
	foreign.KeyID = other[0].ID
	if err := service.Put(ctx, foreign); !errors.Is(err, device.ErrKeyRequired) {
		t.Fatalf("accepted foreign key: %v", err)
	}
	put(target)
	foreign.AccountID = "two"
	if err := service.Put(ctx, foreign); !errors.Is(err, device.ErrJumpUnavailable) {
		t.Fatalf("accepted an upstream connection from another account: %v", err)
	}
	duplicate := target
	duplicate.CreateOnly = true
	duplicate.Username = "different-user"
	if err := service.Put(ctx, duplicate); !errors.Is(err, device.ErrAliasExists) {
		t.Fatalf("create-only replaced the existing connection: %v", err)
	}
	for _, value := range []device.Config{jump, target} {
		value.JumpAlias = target.Alias
		if err := service.Put(ctx, value); !errors.Is(err, device.ErrInvalid) {
			t.Fatalf("accepted a cycle through %s: %v", value.Alias, err)
		}
	}
	states := func() map[string]*ent.Device {
		t.Helper()
		devices, _, err := service.ListWithKeys(ctx, "one")
		if err != nil {
			t.Fatal(err)
		}
		byAlias := make(map[string]*ent.Device, len(devices))
		for _, item := range devices {
			byAlias[item.Alias] = item
		}
		return byAlias
	}
	probe := func(alias, wantStage, wantAlias string) {
		t.Helper()
		up, stage, failureAlias, err := service.Probe(ctx, "one", alias)
		if err != nil || up != (wantStage == "") || stage != wantStage || failureAlias != wantAlias {
			t.Fatalf("probe %s: up=%t stage=%q alias=%q want=%q/%q err=%v", alias, up, stage, failureAlias, wantStage, wantAlias, err)
		}
		item := states()[alias]
		if item == nil || item.CheckedAt == 0 || item.Connected != up || item.ProbeFailure != stage || item.ProbeFailureAlias != failureAlias {
			t.Fatalf("probe %s was not saved: %+v", alias, item)
		}
	}
	probe(jump.Alias, "", "")
	probe(relay.Alias, "sftp", relay.Alias)
	probe(target.Alias, "", "")
	if _, err := service.Runner(ctx, "two", target.Alias); err == nil {
		t.Fatal("target exposed to another account")
	}
	if aliases, err := service.EnabledAliases(ctx, "one"); err != nil || !slices.Equal(aliases, []string{jump.Alias, relay.Alias, target.Alias}) {
		t.Fatalf("workspace aliases %v: %v", aliases, err)
	}
	runner, err := service.Runner(ctx, "one", target.Alias)
	if err != nil {
		t.Fatal(err)
	}
	process, err := runner.Start(ctx, shell.Spec{Command: "echo reached-target"})
	if err != nil {
		t.Fatal(err)
	}
	defer process.Close()
	poll, err := process.Poll(ctx, time.Second)
	if err != nil || !strings.Contains(poll.Output, "reached-target") {
		t.Fatalf("SSH over two upstream connections: %+v, %v", poll, err)
	}
	name := filepath.Join(root, "shared.txt")
	if err := os.WriteFile(name, []byte("from the target"), 0600); err != nil {
		t.Fatal(err)
	}
	files, closeFiles, err := service.Files(ctx, "one", target.Alias)
	if err != nil {
		t.Fatal(err)
	}
	file, err := files.ReadFile(ctx, corefs.Path(name), 1024)
	_ = closeFiles()
	if err != nil || string(file) != "from the target" {
		t.Fatalf("SFTP over two upstream connections: %q, %v", file, err)
	}
	if err := service.DeleteKey(ctx, "two", jumpKey.ID); err == nil {
		t.Fatal("foreign account deleted the jump key")
	}
	if err := service.DeleteKey(ctx, "one", jumpKey.ID); !errors.Is(err, device.ErrKeyInUse) {
		t.Fatalf("deleted referenced jump key: %v", err)
	}
	for _, alias := range []string{jump.Alias, relay.Alias} {
		if err := service.Delete(ctx, "one", alias); !errors.Is(err, device.ErrDeviceInUse) {
			t.Fatalf("deleted referenced connection %s: %v", alias, err)
		}
	}

	wrongPin := "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	badTarget := target
	badTarget.Fingerprint = wrongPin
	put(badTarget)
	probe(target.Alias, "target-auth", target.Alias)
	badTarget = target
	badTarget.Address = "refused.invalid:22"
	put(badTarget)
	probe(target.Alias, "forward", relay.Alias)
	put(target)
	badRelay := relay
	badRelay.Fingerprint = wrongPin
	put(badRelay)
	probe(target.Alias, "jump-auth", relay.Alias)
	put(relay)
	probe(relay.Alias, "sftp", relay.Alias)
	probe(target.Alias, "", "")
	assertDownstreamInvalidated := func(before map[string]*ent.Device) {
		t.Helper()
		after := states()
		for _, alias := range []string{relay.Alias, target.Alias} {
			item := after[alias]
			if item == nil || before[alias] == nil || item.CheckedAt != 0 || item.Connected || item.ProbeFailure != "" || item.ProbeFailureAlias != "" || item.Revision <= before[alias].Revision {
				t.Fatalf("stale connection result for %s: %+v", alias, item)
			}
		}
	}
	badJump := jump
	badJump.Fingerprint = wrongPin
	before := states()
	put(badJump)
	assertDownstreamInvalidated(before)
	probe(target.Alias, "jump-auth", jump.Alias)
	put(jump)
	probe(relay.Alias, "sftp", relay.Alias)
	probe(target.Alias, "", "")
	before = states()
	if err := service.SetEnabled(ctx, "one", jump.Alias, false); err != nil {
		t.Fatal(err)
	}
	assertDownstreamInvalidated(before)
	probe(target.Alias, "configuration", jump.Alias)
	if _, err := service.Runner(ctx, "one", target.Alias); !errors.Is(err, device.ErrJumpUnavailable) {
		t.Fatalf("disabled first upstream connection allowed access: %v", err)
	}
	if aliases, err := service.EnabledAliases(ctx, "one"); err != nil || len(aliases) != 0 {
		t.Fatalf("disabled connection descendants exposed as workspaces %v: %v", aliases, err)
	}
	for _, alias := range []string{target.Alias, relay.Alias, jump.Alias} {
		if err := service.Delete(ctx, "one", alias); err != nil {
			t.Fatalf("delete %s: %v", alias, err)
		}
	}
	if err := service.DeleteKey(ctx, "one", jumpKey.ID); err != nil {
		t.Fatal(err)
	}
}

func TestSSHConnectionChainCancelsStalledHandshake(t *testing.T) {
	t.Run("caller", func(t *testing.T) { checkStalledHandshake(t, false, false) })
	t.Run("deployment", func(t *testing.T) { checkStalledHandshake(t, true, false) })
	t.Run("probe", func(t *testing.T) { checkStalledHandshake(t, true, true) })
}

func checkStalledHandshake(t *testing.T, disable, probe bool) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	service, _ := connectionTestService(t, "", "one")
	keys, err := service.Keys(ctx, "one")
	if err != nil || len(keys) != 1 {
		t.Fatalf("load default key: %d keys, %v", len(keys), err)
	}
	const targetPrivate = "lab-stalled.invalid:22"
	const relayPrivate = "lab-relay.invalid:22"
	peerReady := make(chan error, 1)
	peerClosed := make(chan error, 1)
	targetAddress := sshListener(t, func(conn net.Conn) {
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		reader := bufio.NewReader(conn)
		_, err := reader.ReadString('\n')
		peerReady <- err
		if err == nil {
			_, err = reader.ReadByte()
			peerClosed <- err
		}
	})
	relayConfig, relayPin := fixtureSSHConfig(t, "relay", keys[0].Fingerprint)
	relayAddress := sshListener(t, func(conn net.Conn) { serveForwardingSSH(conn, relayConfig, targetPrivate, targetAddress, false) })
	jumpConfig, jumpPin := fixtureSSHConfig(t, "jump", keys[0].Fingerprint)
	jumpAddress := sshListener(t, func(conn net.Conn) { serveForwardingSSH(conn, jumpConfig, relayPrivate, relayAddress, false) })
	for _, value := range []device.Config{
		{AccountID: "one", Alias: "bastion", Address: jumpAddress, Username: "jump", Fingerprint: jumpPin, Enabled: true},
		{AccountID: "one", Alias: "relay", Address: relayPrivate, Username: "relay", Fingerprint: relayPin, JumpAlias: "bastion", Enabled: true},
		{AccountID: "one", Alias: "target", Address: targetPrivate, Username: "target", Fingerprint: relayPin, JumpAlias: "relay", Enabled: true},
	} {
		if err := service.Put(ctx, value); err != nil {
			t.Fatalf("save %s: %v", value.Alias, err)
		}
	}
	runner, err := service.Runner(ctx, "one", "target")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		if probe {
			_, _, _, err := service.Probe(ctx, "one", "target")
			done <- err
			return
		}
		process, err := runner.Start(ctx, shell.Spec{Command: "echo fixture"})
		if process != nil {
			_ = process.Close()
		}
		done <- err
	}()
	select {
	case err := <-peerReady:
		if err != nil {
			t.Fatalf("target did not receive the SSH version: %v", err)
		}
	case err := <-done:
		t.Fatalf("SSH session finished before the target handshake: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("target handshake did not start")
	}
	if disable {
		service.SetSSHEnabled(false)
	} else {
		cancel()
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled SSH connection returned %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("SSH connection did not stop after cancellation")
	}
	select {
	case err := <-peerClosed:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("stalled target socket closed with %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("forwarded target socket remained open after cancellation")
	}
}

func connectionTestService(t *testing.T, dsn string, accounts ...string) (*device.Service, string) {
	t.Helper()
	ctx := t.Context()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Initialize(ctx, store.Config{DataRoot: root, DatabaseURL: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, account := range accounts {
		if err := testutil.Account(ctx, db, account, account+"@test.local"); err != nil {
			t.Fatal(err)
		}
	}
	box, err := secret.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	service, err := device.New(db, box)
	if err != nil {
		t.Fatal(err)
	}
	service.SetSSHEnabled(true)
	return service, root
}

func fixtureSSHConfig(t *testing.T, username, fingerprint string) (*ssh.ServerConfig, string) {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	host, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if conn.User() != username || ssh.FingerprintSHA256(key) != fingerprint {
			return nil, errors.New("unexpected username or SSH key")
		}
		return nil, nil
	}}
	config.AddHostKey(host)
	return config, ssh.FingerprintSHA256(host.PublicKey())
}

func serveForwardingSSH(conn net.Conn, config *ssh.ServerConfig, allowedAddress, targetAddress string, sessions bool) {
	defer conn.Close()
	_, channels, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	for incoming := range channels {
		if incoming.ChannelType() == "session" && sessions {
			serveSSHSession(incoming)
			continue
		}
		var payload struct {
			Host       string
			Port       uint32
			OriginHost string
			OriginPort uint32
		}
		if incoming.ChannelType() != "direct-tcpip" || ssh.Unmarshal(incoming.ExtraData(), &payload) != nil ||
			net.JoinHostPort(payload.Host, strconv.FormatUint(uint64(payload.Port), 10)) != allowedAddress {
			_ = incoming.Reject(ssh.Prohibited, "target unavailable")
			continue
		}
		go func() {
			upstream, err := net.DialTimeout("tcp", targetAddress, time.Second)
			if err != nil {
				_ = incoming.Reject(ssh.ConnectionFailed, "target unavailable")
				return
			}
			defer upstream.Close()
			channel, requests, err := incoming.Accept()
			if err != nil {
				return
			}
			defer channel.Close()
			go ssh.DiscardRequests(requests)
			done := make(chan struct{})
			go func() {
				_, _ = io.Copy(channel, upstream)
				_ = channel.CloseWrite()
				close(done)
			}()
			_, _ = io.Copy(upstream, channel)
			_ = upstream.Close()
			<-done
		}()
	}
}

func TestSSHAndProbeRuntimeTimeouts(t *testing.T) {
	service, _ := connectionTestService(t, "", "one")
	address := sshListener(t, func(conn net.Conn) {
		defer conn.Close()
		_, _ = io.Copy(io.Discard, conn)
	})
	config := device.Config{AccountID: "one", Alias: "slow", Address: address, Username: "slow", Enabled: true}
	if err := service.Put(t.Context(), config); err != nil {
		t.Fatal(err)
	}
	values := runtimesettings.Defaults()
	values.Overrides.HTTPTimeout = 30 * time.Millisecond
	settings, err := runtimesettings.OpenWithDefaults(t.Context(), service.DB, values)
	if err != nil {
		t.Fatal(err)
	}
	service.Settings = settings
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	runner, err := service.Runner(ctx, "one", "slow")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Start(ctx, shell.Spec{Command: "echo hello"}); !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		t.Fatalf("SSH handshake = %v, caller = %v", err, ctx.Err())
	}
	if _, _, err := service.Files(ctx, "one", "slow"); !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		t.Fatalf("SFTP handshake = %v, caller = %v", err, ctx.Err())
	}
	values = settings.Current()
	values.Revision++
	values.Overrides.HTTPTimeout = 45 * time.Millisecond
	settings.PublishCommitted(values)
	connected, stage, alias, err := service.Probe(ctx, "one", "slow")
	if err != nil || connected || stage != "target-auth" || alias != "slow" || ctx.Err() != nil {
		t.Fatalf("probe = %v %s %s %v, caller = %v", connected, stage, alias, err, ctx.Err())
	}
}
