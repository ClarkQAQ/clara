//go:build !windows

package process

import (
	"strings"
	"testing"
)

func TestOneShotReturnsExitAndCompleteOutput(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	shell, err := ResolveShell()
	if err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	exits := 0
	stdin, wait, _, err := Start(t.Context(), shell, Spec{
		Command: "printf '%s' \"$CLARA_TEST_VALUE\"; printf ' done' >&2; exit 23",
		Env:     map[string]string{"CLARA_TEST_VALUE": "ready"},
		Workdir: t.TempDir(), OneShot: true,
		OnShellExit: func() { exits++ },
	}, &output)
	if err != nil {
		t.Fatal(err)
	}
	_ = stdin.Close()
	code, err := wait()
	if err != nil || code != 23 || exits != 1 || output.String() != "ready done" {
		t.Fatalf("exit %d (%d events), output %q, error %v", code, exits, output.String(), err)
	}
}
