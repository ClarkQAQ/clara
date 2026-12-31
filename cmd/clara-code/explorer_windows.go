package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"clara/internal/selected/cli/code"
	"clara/pkg/util/filelock"
	"golang.org/x/sys/windows"
)

func runFromExplorer(ctx context.Context) bool {
	if !explorerParent() {
		return false
	}
	kernel := windows.NewLazySystemDLL("kernel32.dll")
	var pid uint32
	count, _, _ := kernel.NewProc("GetConsoleProcessList").Call(uintptr(unsafe.Pointer(&pid)), 1)
	if !privateConsole(count, windows.Stdin, windows.Stdout, windows.Stderr) {
		return false
	}
	// Windows 11 24H2 honors the manifest. Older systems create a private console.
	if count == 1 {
		kernel.NewProc("FreeConsole").Call()
	}
	err := cli.RunDeviceTray(ctx)
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, filelock.ErrBusy) {
		title, _ := windows.UTF16PtrFromString("Clara Code")
		message, _ := windows.UTF16PtrFromString(strings.ReplaceAll(err.Error(), "\x00", "�"))
		windows.MessageBox(0, message, title, windows.MB_ICONERROR)
		os.Exit(1)
	}
	return true
}

func explorerParent() bool {
	dir, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		return false
	}
	parent, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(os.Getppid()))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(parent)
	explorer := filepath.Join(dir, "explorer.exe")
	size := uint32(len(explorer) + 1)
	name := make([]uint16, size)
	if windows.QueryFullProcessImageName(parent, 0, &name[0], &size) != nil {
		return false
	}
	return strings.EqualFold(windows.UTF16ToString(name[:size]), explorer)
}

func privateConsole(processes uintptr, handles ...windows.Handle) bool {
	if processes > 1 {
		return false
	}
	for _, handle := range handles {
		if handle == 0 || handle == windows.InvalidHandle {
			continue
		}
		var mode uint32
		if processes == 0 || windows.GetConsoleMode(handle, &mode) != nil {
			return false
		}
	}
	return true
}
