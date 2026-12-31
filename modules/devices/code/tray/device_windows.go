package tray

import (
	"context"

	"golang.org/x/sys/windows"
)

func hasDesktop(context.Context) bool {
	return windows.GetShellWindow() != 0
}
