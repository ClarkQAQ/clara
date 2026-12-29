// Package process launches local shells and manages their native terminals.
package process

import "os"

// Spec describes the process itself. The caller manages timeouts and output retention.
type Spec struct {
	Command     string
	Workdir     string
	Env         map[string]string
	OneShot     bool
	TTY         bool
	Interactive bool
	Cols, Rows  int
	// OnShellExit reports when a one-shot shell exits, before its descendants finish writing.
	OnShellExit func()
}

// TerminalSize supplies the default dimensions for missing columns or rows.
func TerminalSize(cols, rows int) (int, int) {
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	return cols, rows
}

func environment(overrides map[string]string) []string {
	env := append([]string(nil), os.Environ()...)
	for key, value := range overrides {
		env = append(env, key+"="+value)
	}
	return env
}
