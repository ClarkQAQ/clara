package device

import (
	"clara-cloud/internal/testutil"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clara-cloud/internal/db"
	"clara-cloud/internal/db/query"
	"clara-code/pkg/tool"
	corefs "clara-code/pkg/tool/fs"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func TestPinnedDeviceAndSFTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(key, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	_, host, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(host)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	config := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, public ssh.PublicKey) (*ssh.Permissions, error) {
		if ssh.FingerprintSHA256(public) != ssh.FingerprintSHA256(signer.PublicKey()) {
			t.Error("unexpected SSH identity")
		}
		return nil, nil
	}}
	config.AddHostKey(hostSigner)
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go serveSSH(connection, config)
		}
	}()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	database, err := db.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	for _, account := range []string{"one", "two"} {
		if err := testutil.Account(ctx, database, account, account+"@test.local"); err != nil {
			t.Fatal(err)
		}
	}
	devices, err := New(database, base64.StdEncoding.EncodeToString(pem.EncodeToMemory(block)))
	if err != nil {
		t.Fatal(err)
	}
	value := query.Device{AccountID: "one", Alias: "fixture", Address: listener.Addr().String(), Username: "clara", Fingerprint: ssh.FingerprintSHA256(hostSigner.PublicKey()), Enabled: 1}
	if err := devices.Put(ctx, value); err != nil {
		t.Fatal(err)
	}
	if _, err := devices.Runner(ctx, "two", "fixture"); err == nil {
		t.Fatal("cross-account SSH accepted")
	}
	runner, err := devices.Runner(ctx, "one", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	process, err := runner.Start(ctx, tool.Spec{Command: "echo cloud"})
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
	value.Fingerprint = "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	if err := devices.Put(ctx, value); err != nil {
		t.Fatal(err)
	}
	runner, err = devices.Runner(ctx, "one", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Start(ctx, tool.Spec{Command: "echo denied"}); err == nil {
		t.Fatal("untrusted host key accepted")
	}
	value.Enabled = 0
	if err := devices.Put(ctx, value); err != nil {
		t.Fatal(err)
	}
	if _, err := devices.Runner(ctx, "one", "fixture"); err == nil {
		t.Fatal("revoked device available")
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
					_ = req.Reply(true, nil)
					_, _ = channel.Write([]byte("cloud\n"))
					_, _ = channel.SendRequest("exit-status", false, binary.BigEndian.AppendUint32(nil, 0))
					return
				default:
					_ = req.Reply(false, nil)
				}
			}
		}()
	}
}
