package tray

import (
	"context"
	"os/exec"
	"strings"
)

func hasDesktop(ctx context.Context) bool {
	// AppKit requires a window server connection in the current login session.
	name, err := exec.CommandContext(ctx, "/bin/launchctl", "managername").Output()
	return err == nil && strings.TrimSpace(string(name)) == "Aqua"
}
