package process

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsShellSelection(t *testing.T) {
	system := `C:\Windows\System32`
	powershell := filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := filepath.Join(system, "cmd.exe")
	for _, want := range []string{"pwsh.exe", powershell, cmd, ""} {
		got, err := selectWindowsShell(func(candidate string) (string, error) {
			if candidate == want {
				return candidate, nil
			}
			return "", exec.ErrNotFound
		}, system)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("shell %q: got %q, %v", want, got, err)
		}
	}
	_, err := selectWindowsShell(func(string) (string, error) { return "", os.ErrPermission }, system)
	if !errors.Is(err, os.ErrPermission) {
		t.Errorf("shell lookup should surface access errors: %v", err)
	}
}

func TestWindowsShellExitAndUnicode(t *testing.T) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []struct{ shell, command string }{
		{filepath.Join(system, "cmd.exe"), `echo "中文 & space" & exit /b 23`},
		{filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"), `Write-Output '中文 & space'; exit 23`},
	} {
		t.Run(filepath.Base(fixture.shell), func(t *testing.T) {
			if _, err := os.Stat(fixture.shell); errors.Is(err, os.ErrNotExist) {
				t.Skip("shell unavailable")
			}
			var output strings.Builder
			stdin, wait, kill, err := Start(t.Context(), fixture.shell, Spec{Command: fixture.command, Workdir: t.TempDir()}, &output)
			if err != nil {
				t.Fatal(err)
			}
			defer stdin.Close()
			defer kill()
			code, err := wait()
			if got := output.String(); err != nil || code != 23 || !strings.Contains(got, "中文 & space") {
				t.Fatalf("code %d, output %q, error %v", code, got, err)
			}
		})
	}
}
