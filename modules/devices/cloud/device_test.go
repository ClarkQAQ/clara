package device_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"clara/internal/config"
	"clara/internal/secret"
	cloudshell "clara/internal/selected/chat/agent/shell"
	"clara/internal/selected/devices/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
	"clara/pkg/model"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
	shelltool "clara/pkg/tool/shell"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func TestPinnedDeviceAndSFTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, host, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(host)
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	database, err := testutil.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	billingfixture.Enable(t, database, 0)
	for _, account := range []string{"one", "two"} {
		if err := testutil.Account(ctx, database, account, account+"@test.local"); err != nil {
			t.Fatal(err)
		}
	}
	box, err := secret.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	devices, err := device.New(database, box)
	if err != nil {
		t.Fatal(err)
	}
	values := runtimesettings.Defaults()
	values.Storage.MaxFileBytes = 1 << 20
	values.Overrides.HTTPTimeout = 4 * time.Minute
	values.Overrides.ToolTimeout = time.Hour
	devices.Settings, err = runtimesettings.OpenWithDefaults(ctx, database, values)
	if err != nil {
		t.Fatal(err)
	}
	devices.SetSSHEnabled(true)
	keys, err := devices.Keys(ctx, "one")
	if err != nil || len(keys) != 1 {
		t.Fatalf("default SSH key: %v (%d keys)", err, len(keys))
	}
	sshConfig := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, public ssh.PublicKey) (*ssh.Permissions, error) {
		if ssh.FingerprintSHA256(public) != keys[0].Fingerprint {
			t.Error("unexpected SSH identity")
		}
		return nil, nil
	}}
	sshConfig.AddHostKey(hostSigner)
	address := sshListener(t, func(conn net.Conn) { serveSSH(conn, sshConfig) })
	value := device.Config{AccountID: "one", Alias: "fixture", Address: address, Username: "clara", Fingerprint: ssh.FingerprintSHA256(hostSigner.PublicKey()), Enabled: true}
	if err := devices.Put(ctx, value); err != nil {
		t.Fatal(err)
	}
	other := value
	other.AccountID, other.Alias = "two", "other-device"
	if err := devices.Put(ctx, other); err != nil {
		t.Fatal(err)
	}
	if aliases, err := devices.EnabledAliases(ctx, "one"); err != nil || !slices.Equal(aliases, []string{"fixture"}) {
		t.Fatalf("account aliases %v: %v", aliases, err)
	}
	if _, err := devices.Runner(ctx, "two", "fixture"); err == nil {
		t.Fatal("cross-account SSH accepted")
	}
	runner, err := devices.Runner(ctx, "one", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	process, err := runner.Start(ctx, shelltool.Spec{Command: "echo cloud"})
	if err != nil {
		t.Fatal(err)
	}
	defer process.Close()
	poll, err := process.Poll(ctx, time.Second)
	if err != nil || !strings.Contains(poll.Output, "cloud") {
		t.Fatalf("%+v %v", poll, err)
	}
	name := filepath.Join(root, "fixture.txt")
	if err := os.WriteFile(name, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	files, closeFiles, err := devices.Files(ctx, "one", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	defer closeFiles()
	file, err := files.ReadFile(ctx, corefs.Path(name), 1024)
	if err != nil || string(file) != "data" {
		t.Fatalf("read %q %v", file, err)
	}
	store, err := blob.New(ctx, database, config.Env{DataRoot: root, BlobBackend: "localfs", MaxFileBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	store.UseRuntimeSettings(devices.Settings)
	remoteDirectory := (&url.URL{Scheme: "sftp", Host: "fixture", Path: root}).String()
	remoteFile := (&url.URL{Scheme: "sftp", Host: "fixture", Path: name}).String()
	remoteWorkdir := (&url.URL{Scheme: "ssh", Host: "fixture", Path: root}).String()
	runTool := func(item tool.Tool, input any) (tool.Result, error) {
		t.Helper()
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		return item.Run(ctx, model.ToolCall{Input: string(raw)})
	}
	for _, test := range []struct {
		name, account, cwd string
		remote             bool
		want               string
	}{
		{name: "active SSH", account: "one", cwd: remoteWorkdir, remote: true, want: root + "' || exit\necho device"},
		{name: "active SFTP routes the shell", account: "one", cwd: remoteDirectory, remote: true, want: root + "' || exit\necho device"},
		{name: "local files have no shell", account: "one", cwd: "local:///", remote: true},
		{name: "ordinary agent cannot use SSH", account: "one", cwd: remoteWorkdir},
		{name: "other account cannot use SSH", account: "two", cwd: remoteWorkdir, remote: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			shell := cloudshell.New(agentfs.Files{Store: store, Devices: devices, Account: test.account, CwdSource: func() string { return test.cwd }, RemoteAllowed: test.remote})
			limits := devices.Settings.Limits()
			if timeout := shell.Info().Timeout; timeout > 0 && timeout < limits.ToolTimeout {
				t.Fatalf("shell timeout %v cuts into configured tool timeout", timeout)
			}
			output, err := runTool(shell, map[string]string{"command": "echo device"})
			if test.want == "" {
				if err == nil && !output.IsError {
					t.Fatalf("unexpected command access: %+v", output)
				}
			} else if err != nil || output.IsError || !strings.Contains(output.Content, test.want) {
				t.Fatalf("command output %+v: %v", output, err)
			} else if value, ok := output.ScriptValue.(shelltool.Output); !ok || value.ExitCode != 0 || output.Content != "Exit 0\n"+value.Output {
				t.Fatalf("unexpected shell script result %+v", output.ScriptValue)
			}
		})
	}
	active := remoteDirectory
	fileTools := (agentfs.Files{Store: store, Devices: devices, Account: "one", CwdSource: func() string { return active }, RemoteAllowed: true}).Tools()
	for _, filePath := range []string{"fixture.txt", name} {
		if output, err := runTool(fileTools.Read(), map[string]string{"path": filePath}); err != nil || output.IsError || output.Content != "data" {
			t.Fatalf("read %q in active SFTP workspace %+v: %v", filePath, output, err)
		}
	}
	if output, err := runTool(fileTools.Copy(), map[string]string{"from": remoteFile, "to": "local:///mnt/output/fixture.txt"}); err != nil || output.IsError {
		t.Fatalf("copy remote artifact %+v: %v", output, err)
	}
	if output, err := store.Read(ctx, "one", "/output/fixture.txt"); err != nil || string(output) != "data" {
		t.Fatalf("copied local artifact %q: %v", output, err)
	}
	remoteTree := filepath.Join(root, "artifact tree")
	if err := os.Mkdir(remoteTree, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(remoteTree, "nested.txt"), []byte("nested"), 0600); err != nil {
		t.Fatal(err)
	}
	remoteTreeURI := (&url.URL{Scheme: "sftp", Host: "fixture", Path: remoteTree}).String()
	if output, err := runTool(fileTools.Copy(), map[string]string{"from": remoteTreeURI, "to": "local:///mnt/output/tree"}); err != nil || output.IsError {
		t.Fatalf("copy remote directory %+v: %v", output, err)
	}
	if output, err := store.Read(ctx, "one", "/output/tree/nested.txt"); err != nil || string(output) != "nested" {
		t.Fatalf("copied local tree entry %q: %v", output, err)
	}
	glob, err := runTool(fileTools.Glob(), map[string]string{"path": "local:///mnt/output", "pattern": "/mnt/output/tree/nested.txt"})
	globPath, info, _ := strings.Cut(glob.Content, "\t")
	if err != nil || glob.IsError || !strings.HasSuffix(globPath, "/output/tree/nested.txt") || info != "file\t6" {
		t.Fatalf("account-root glob from remote workspace %+v: %v", glob, err)
	}
	if output, err := runTool(fileTools.Glob(), map[string]string{"path": "local:///mnt/output", "pattern": globPath}); err != nil || output.IsError || output.Content != glob.Content {
		t.Fatalf("glob with returned canonical path %+v: %v", output, err)
	}
	if output, err := runTool(fileTools.Grep(), map[string]any{"path": ".", "query": "data", "include": []string{name}}); err != nil || output.IsError || !strings.Contains(output.Content, "fixture.txt:1:data") {
		t.Fatalf("device-root grep %+v: %v", output, err)
	}
	if err := store.Write(ctx, "one", "/output/AGENTS.md", []byte("account workspace rules"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	const deviceRule = "device workspace rules\n"
	const deviceRuleTail = "device workspace final rule"
	remoteRules := strings.Repeat(deviceRule, int(store.MaxFileBytes())/len(deviceRule)+1) + deviceRuleTail
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte(remoteRules), 0600); err != nil {
		t.Fatal(err)
	}
	read, err := runTool(fileTools.Read(), map[string]any{"path": "local:///mnt/output/fixture.txt"})
	if err != nil || read.IsError || !strings.Contains(read.Content, "account workspace rules") || strings.Contains(read.Content, "device workspace rules") {
		t.Fatalf("local read through a remote working directory %+v: %v", read, err)
	}
	if output, err := runTool(fileTools.Read(), map[string]string{"path": "fixture.txt"}); err != nil || output.IsError || !strings.HasSuffix(output.Content, remoteRules) || strings.Contains(output.Content, "account workspace rules") {
		t.Fatalf("device file instructions: read %d bytes (want at least %d), tool error: %t, %v", len(output.Content), len(remoteRules), output.IsError, err)
	}
	active = "local:///"
	if output, err := runTool(fileTools.Edit(), map[string]any{"path": "local:///mnt/output/fixture.txt", "edits": []map[string]any{{"oldText": read.ScriptValue, "newText": "edited"}}}); err != nil || output.IsError {
		t.Fatalf("edit after switching workspace %+v: %v", output, err)
	}
	if output, err := store.Read(ctx, "one", "/output/fixture.txt"); err != nil || string(output) != "edited" {
		t.Fatalf("edited local artifact %q: %v", output, err)
	}
	for _, boundary := range []struct {
		account string
		remote  bool
	}{{account: "one"}, {account: "two", remote: true}} {
		fileTools := (agentfs.Files{Store: store, Devices: devices, Account: boundary.account, Cwd: "local:///", RemoteAllowed: boundary.remote}).Tools()
		if output, err := runTool(fileTools.Read(), map[string]string{"path": remoteFile}); err == nil && !output.IsError {
			t.Fatalf("unexpected SFTP access for %+v: %+v", boundary, output)
		}
	}
	value.Fingerprint = "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	if err := devices.Put(ctx, value); err != nil {
		t.Fatal(err)
	}
	runner, err = devices.Runner(ctx, "one", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Start(ctx, shelltool.Spec{Command: "echo denied"}); err == nil {
		t.Fatal("untrusted host key accepted")
	}
	value.Enabled = false
	if err := devices.Put(ctx, value); err != nil {
		t.Fatal(err)
	}
	if _, err := devices.Runner(ctx, "one", "fixture"); err == nil {
		t.Fatal("revoked device available")
	}
	if aliases, err := devices.EnabledAliases(ctx, "one"); err != nil || len(aliases) != 0 {
		t.Fatalf("revoked device alias %v: %v", aliases, err)
	}
}

func TestSSHShutdown(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	service, root := connectionTestService(t, "", "one")
	config, pin := fixtureSSHConfig(t, "user", connectionTestKey(t, service))
	disconnected := make(chan struct{}, 4)
	address := sshListener(t, func(conn net.Conn) {
		serveSSH(conn, config)
		disconnected <- struct{}{}
	})
	value := device.Config{AccountID: "one", Alias: "test", Address: address, Username: "user", Fingerprint: pin, Enabled: true}
	if err := service.Put(ctx, value); err != nil {
		t.Fatal(err)
	}
	remote, closeFiles, err := service.Files(ctx, "one", "test")
	if err != nil {
		t.Fatal(err)
	}
	defer closeFiles()
	runner, err := service.Runner(ctx, "one", "test")
	if err != nil {
		t.Fatal(err)
	}
	spec := shelltool.Spec{Command: "wait-for-disconnect"}
	process, err := runner.Start(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	defer process.Close()
	service.SetSSHEnabled(true)
	if _, err := remote.Stat(ctx, corefs.Path(root)); err != nil {
		t.Fatalf("unchanged settings interrupted SFTP: %v", err)
	}
	service.SetSSHEnabled(false)
	for range 2 {
		select {
		case <-disconnected:
		case <-time.After(2 * time.Second):
			t.Fatal("SSH session remained open")
		}
	}
	if poll, _ := process.Poll(ctx, time.Second); poll.Running {
		t.Fatal("command is still running")
	}
	if _, err := remote.Stat(ctx, corefs.Path(root)); err == nil {
		t.Fatal("SFTP session survived shutdown")
	}
	if aliases, err := service.EnabledAliases(ctx, "one"); err != nil || len(aliases) != 0 {
		t.Fatalf("aliases while disabled: %v, %v", aliases, err)
	}
	if _, _, _, err := service.Probe(ctx, "one", "test"); !errors.Is(err, device.ErrSSHDisabled) {
		t.Fatalf("probe while disabled: %v", err)
	}
	if _, _, err := service.Files(ctx, "one", "test"); !errors.Is(err, device.ErrSSHDisabled) {
		t.Fatalf("files while disabled: %v", err)
	}
	if _, err := service.Runner(ctx, "one", "test"); !errors.Is(err, device.ErrSSHDisabled) {
		t.Fatalf("new runner while disabled: %v", err)
	}
	service.SetSSHEnabled(true)
	if _, err := runner.Start(ctx, spec); !errors.Is(err, device.ErrSSHDisabled) {
		t.Fatalf("old runner after restart: %v", err)
	}
	if ok, _, _, err := service.Probe(ctx, "one", "test"); !ok || err != nil {
		t.Fatalf("probe after restart: %v, %v", ok, err)
	}
}

func serveSSH(connection net.Conn, config *ssh.ServerConfig) {
	defer connection.Close()
	_, channels, requests, err := ssh.NewServerConn(connection, config)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	for incoming := range channels {
		if incoming.ChannelType() != "session" {
			_ = incoming.Reject(ssh.UnknownChannelType, "session required")
			continue
		}
		serveSSHSession(incoming)
	}
}

func serveSSHSession(incoming ssh.NewChannel) {
	channel, requests, err := incoming.Accept()
	if err != nil {
		return
	}
	go func() {
		defer channel.Close()
		for req := range requests {
			switch req.Type {
			case "subsystem":
				_ = req.Reply(true, nil)
				server, err := sftp.NewServer(channel)
				if err == nil {
					defer server.Close()
					_ = server.Serve()
				}
				return
			case "exec":
				var payload struct{ Command string }
				if err := ssh.Unmarshal(req.Payload, &payload); err != nil {
					_ = req.Reply(false, nil)
					return
				}
				_ = req.Reply(true, nil)
				if payload.Command == "wait-for-disconnect" {
					_, _ = io.Copy(io.Discard, channel)
					return
				}
				_, _ = channel.Write([]byte(payload.Command + "\n"))
				_, _ = channel.SendRequest("exit-status", false, binary.BigEndian.AppendUint32(nil, 0))
				return
			default:
				_ = req.Reply(false, nil)
			}
		}
	}()
}

func sshListener(t *testing.T, serve func(net.Conn)) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go serve(connection)
		}
	}()
	return listener.Addr().String()
}
