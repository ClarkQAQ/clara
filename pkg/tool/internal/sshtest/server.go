package sshtest

import (
	"clara/pkg/tool/shell"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"golang.org/x/crypto/ssh"
	"net"
	"testing"
	"time"
)

func Server(t *testing.T, serve func(ssh.Channel, <-chan *ssh.Request)) shell.SSHConfig {
	t.Helper()
	listen := net.ListenConfig{}
	listener, err := listen.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if string(password) == "fixture" {
				return nil, nil
			}
			return nil, errors.New("invalid fixture password")
		},
	}
	config.AddHostKey(signer)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		server, channels, requests, err := ssh.NewServerConn(conn, config)
		if err != nil {
			return
		}
		defer server.Close()
		go ssh.DiscardRequests(requests)
		for incoming := range channels {
			if incoming.ChannelType() != "session" {
				_ = incoming.Reject(ssh.UnknownChannelType, "expected session")
				continue
			}
			channel, requests, err := incoming.Accept()
			if err == nil {
				serve(channel, requests)
			}
		}
	}()
	return shell.SSHConfig{
		Address: listener.Addr().String(), User: "fixture", Password: "fixture",
		HostKeyCallback: ssh.FixedHostKey(signer.PublicKey()), Timeout: 3 * time.Second,
	}
}
