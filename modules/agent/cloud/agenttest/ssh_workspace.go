package agenttest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"

	"clara/internal/secret"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/devices/cloud"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func SetupAgentSSHWorkspace(t testing.TB, onConnect func()) (*agent.Service, string, string) {
	t.Helper()
	ctx := t.Context()
	s := New(t)
	box, err := secret.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	s.Devices, err = device.New(s.DB, box)
	if err != nil {
		t.Fatal(err)
	}
	s.Devices.SetSSHEnabled(true)
	keys, err := s.Devices.Keys(ctx, "one")
	if err != nil || len(keys) != 1 {
		t.Fatalf("device fixture key: %d keys, %v", len(keys), err)
	}
	address, fingerprint := startAgentSSHFixture(t, keys[0].Fingerprint, onConnect)
	remoteRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(remoteRoot, "workspace.txt"), []byte("remote agent fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, config := range []device.Config{
		{AccountID: "one", Alias: "fixture", Fingerprint: fingerprint},
		{AccountID: "one", Alias: "unverified"},
		{AccountID: "two", Alias: "foreign", Fingerprint: fingerprint},
	} {
		config.Address, config.Username, config.Enabled = address, "fixture", true
		if err := s.Devices.Put(ctx, config); err != nil {
			t.Fatal(err)
		}
	}
	return s, remoteRoot, fingerprint
}

func startAgentSSHFixture(t testing.TB, clientFingerprint string, onConnect func()) (address, fingerprint string) {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if conn.User() != "fixture" || ssh.FingerprintSHA256(key) != clientFingerprint {
			return nil, errors.New("unexpected test SSH user or key")
		}
		return nil, nil
	}}
	config.AddHostKey(signer)
	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			if onConnect != nil {
				onConnect()
			}
			go serveAgentSSHFixture(conn, config)
		}
	}()
	return listener.Addr().String(), ssh.FingerprintSHA256(signer.PublicKey())
}

func serveAgentSSHFixture(conn net.Conn, config *ssh.ServerConfig) {
	defer conn.Close()
	_, channels, requests, err := ssh.NewServerConn(conn, config)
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
					if bytes.Contains(req.Payload, []byte("find . -name")) {
						_, _ = channel.Write([]byte("./workspace.txt\n"))
					} else if bytes.Contains(req.Payload, []byte("grep -n remote")) {
						_, _ = channel.Write([]byte("workspace.txt:1:remote agent fixture\n"))
					} else if bytes.Contains(req.Payload, []byte("fixture-large.txt")) {
						_, _ = channel.Write(bytes.Repeat([]byte("x"), 1<<20))
					} else {
						_, _ = channel.Write([]byte("fixture SSH exec\n"))
					}
					_, _ = channel.SendRequest("exit-status", false, binary.BigEndian.AppendUint32(nil, 0))
					return
				default:
					_ = req.Reply(false, nil)
				}
			}
		}()
	}
}
