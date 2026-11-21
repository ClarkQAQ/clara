package device_test

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"clara-cloud/ent"
	"clara-cloud/internal/device"
	corefs "clara-code/pkg/tool/fs"
)

func TestPinnedFilesRequireFingerprintsForTheWholeRoute(t *testing.T) {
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
	var accepts atomic.Int32
	jumpAddress := sshListener(t, func(conn net.Conn) {
		accepts.Add(1)
		serveForwardingSSH(conn, jumpConfig, privateAddress, targetAddress, false)
	})
	jump := device.Config{AccountID: "one", Alias: "jump", Address: jumpAddress, Username: "jump", Enabled: true}
	target := device.Config{AccountID: "one", Alias: "target", Address: privateAddress, Username: "target", JumpAlias: jump.Alias, Enabled: true}
	put := func(values ...device.Config) {
		t.Helper()
		for _, value := range values {
			if err := service.Put(ctx, value); err != nil {
				t.Fatal(err)
			}
		}
	}
	put(jump, target)
	assertBlocked := func(alias string) {
		t.Helper()
		_, closeFiles, err := service.PinnedFiles(ctx, "one", target.Alias)
		if closeFiles != nil {
			_ = closeFiles()
		}
		if !errors.Is(err, device.ErrHostPinRequired) || accepts.Load() != 0 {
			t.Fatalf("missing %s fingerprint: accepted TCP connections=%d, err=%v", alias, accepts.Load(), err)
		}
		assertHostFingerprint(t, service, "one", alias, "")
	}
	assertBlocked(jump.Alias)
	jump.Fingerprint = jumpPin
	put(jump)
	assertBlocked(target.Alias)
	target.Fingerprint = targetPin
	put(target)
	files, closeFiles, err := service.PinnedFiles(ctx, "one", target.Alias)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFiles()
	data, err := files.ReadFile(ctx, corefs.Path(name), 1024)
	if err != nil || string(data) != "remote plan fixture" {
		t.Fatalf("read through pinned SFTP route: %q, %v", data, err)
	}
	if _, _, err := service.PinnedFiles(ctx, "two", target.Alias); !ent.IsNotFound(err) {
		t.Fatalf("foreign account reached pinned route: %v", err)
	}
	if err := service.SetEnabled(ctx, "one", jump.Alias, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.PinnedFiles(ctx, "one", target.Alias); !errors.Is(err, device.ErrJumpUnavailable) {
		t.Fatalf("pinned route accepted a disabled upstream: %v", err)
	}
}
