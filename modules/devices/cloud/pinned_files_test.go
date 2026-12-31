package device_test

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"

	ent "clara/ent/cloud"
	"clara/internal/selected/devices/cloud"
	corefs "clara/pkg/tool/fs"
)

func TestSFTPLearnsBothHostFingerprintsThroughJump(t *testing.T) {
	ctx := t.Context()
	service, root := connectionTestService(t, "", "one", "two")
	key := connectionTestKey(t, service)
	name := filepath.Join(root, "plan-read.txt")
	if err := os.WriteFile(name, []byte("remote plan fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	const privateAddress = "lab-target.invalid:22"
	targetConfig, targetPin := fixtureSSHConfig(t, "target", key)
	targetAddress := sshListener(t, func(conn net.Conn) { serveSSH(conn, targetConfig) })
	jumpConfig, jumpPin := fixtureSSHConfig(t, "jump", key)
	jumpAddress := sshListener(t, func(conn net.Conn) {
		serveForwardingSSH(conn, jumpConfig, privateAddress, targetAddress, false)
	})
	jump := device.Config{AccountID: "one", Alias: "jump", Address: jumpAddress, Username: "jump", Enabled: true}
	target := device.Config{AccountID: "one", Alias: "target", Address: privateAddress, Username: "target", JumpAlias: jump.Alias, Enabled: true}
	for _, value := range []device.Config{jump, target} {
		if err := service.Put(ctx, value); err != nil {
			t.Fatal(err)
		}
		assertHostFingerprint(t, service, "one", value.Alias, "")
	}
	files, closeFiles, err := service.Files(ctx, "one", target.Alias)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFiles()
	data, err := files.ReadFile(ctx, corefs.Path(name), 1024)
	if err != nil || string(data) != "remote plan fixture" {
		t.Fatalf("read through SFTP route: %q, %v", data, err)
	}
	if tail, err := files.ReadAt(ctx, corefs.Path(name), 7, 64<<20+1); err != nil || string(tail) != "plan fixture" {
		t.Fatalf("large SFTP range: %q, %v", tail, err)
	}
	assertHostFingerprint(t, service, "one", jump.Alias, jumpPin)
	assertHostFingerprint(t, service, "one", target.Alias, targetPin)
	if _, _, err := service.Files(ctx, "two", target.Alias); !ent.IsNotFound(err) {
		t.Fatalf("foreign account reached pinned route: %v", err)
	}
	if err := service.SetEnabled(ctx, "one", jump.Alias, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.Files(ctx, "one", target.Alias); !errors.Is(err, device.ErrJumpUnavailable) {
		t.Fatalf("pinned route accepted a disabled upstream: %v", err)
	}
}
