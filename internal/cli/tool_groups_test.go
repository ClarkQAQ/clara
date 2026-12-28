//go:build unix

package cli

import (
	"strings"
	"testing"
	"time"
)

func TestToolGroupsInTmux(t *testing.T) {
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
	for _, step := range []struct{ command, row string }{
		{"/tools", "terminal on inherit on"},
		{"/tools global terminal off", "terminal off inherit off"},
		{"/tools session terminal on", "terminal off on on"},
		{"/tools session terminal inherit", "terminal off inherit off"},
	} {
		call("send-keys", "-t", "cursor", "-l", step.command)
		call("send-keys", "-t", "cursor", "Enter")
		await(step.row)
	}
}
