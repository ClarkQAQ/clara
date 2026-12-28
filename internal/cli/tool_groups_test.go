//go:build unix

package cli

import (
	"strings"
	"testing"
	"time"
)

func TestToolGroupCommandRemovedInTmux(t *testing.T) {
	isolateTerminalHosts(t)
	call := startTmux(t, t.TempDir(), "--demo", "--cwd", t.TempDir())
	call("resize-window", "-t", "cursor", "-x", "100", "-y", "28")
	await := func(want string) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		var text string
		for time.Now().Before(deadline) {
			text = call("capture-pane", "-p", "-t", "cursor")
			if strings.Contains(strings.Join(strings.Fields(text), " "), want) {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("missing %q in pane:\n%s", want, text)
	}
	await("Ready")
	call("send-keys", "-t", "cursor", "-l", "/tools session codemode off")
	call("send-keys", "-t", "cursor", "Enter")
	await("unknown command /tools")
}
