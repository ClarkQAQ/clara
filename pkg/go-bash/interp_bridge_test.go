package gobash_test

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	gobash "clara-cloud/pkg/go-bash"
	gbfs "clara-cloud/pkg/go-bash/fs"
)

// TestPhase5SmokeForLoop is the §5.7 acceptance: a vanilla for-loop
// prints 1\n2\n3\n via the in-memory bridge.
func TestPhase5SmokeForLoop(t *testing.T) {
	b, err := gobash.New(gobash.BashOptions{})
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.Exec(context.Background(),
		"for i in 1 2 3; do echo $i; done",
		gobash.ExecOptions{})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if res.Stdout != "1\n2\n3\n" {
		t.Errorf("Stdout = %q; want %q", res.Stdout, "1\n2\n3\n")
	}
	if res.ExitCode != 0 {
		t.Errorf("ExitCode = %d; want 0", res.ExitCode)
	}
}

// TestPhase5SmokeSubshellScope is the §5.7 acceptance for the
// subshell-isolation case: assignments inside (…) must not leak to the
// outer scope.
func TestPhase5SmokeSubshellScope(t *testing.T) {
	b, err := gobash.New(gobash.BashOptions{})
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.Exec(context.Background(),
		"x=1; (x=2; echo $x); echo $x",
		gobash.ExecOptions{})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if res.Stdout != "2\n1\n" {
		t.Errorf("Stdout = %q; want %q", res.Stdout, "2\n1\n")
	}
}

// TestPhase5SmokeVFSRedirect mirrors the spec final smoke test
// against the in-memory VFS — write via `>`, read via `<`, all going
// through the OpenHandler installed by interp.BuildRunner. The literal
// `cat greeting.txt` form from the spec line 1611 needs the `cat`
// built-in from Phase 10 (the stub commandExecHandler currently falls
// through to mvdan/sh's DefaultExecHandler, which would `os/exec` the
// host `cat` and miss the VFS). We exercise the redirect side here and
// defer the cat-builtin check to Phase 10's acceptance fixture.
func TestPhase5SmokeVFSRedirect(t *testing.T) {
	b, err := gobash.New(gobash.BashOptions{})
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.Exec(context.Background(),
		`echo "Hello" > greeting.txt; read line < greeting.txt; echo "$line"`,
		gobash.ExecOptions{})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if res.Stdout != "Hello\n" {
		t.Errorf("Stdout = %q; want %q", res.Stdout, "Hello\n")
	}
	// The host disk must NOT have a greeting.txt at the runner Dir.
	got, err := b.FS().ReadFile("/home/user/greeting.txt")
	if err != nil {
		t.Fatalf("VFS ReadFile: %v", err)
	}
	if string(got) != "Hello\n" {
		t.Errorf("VFS contents = %q; want %q", got, "Hello\n")
	}
}

// Each Exec starts from the constructor environment, matching upstream.
// Exports are visible in the current call but never survive into the next.
func TestPhase5ExportDoesNotPropagateAcrossExec(t *testing.T) {
	b, err := gobash.New(gobash.BashOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Exec(context.Background(), "export X=hello", gobash.ExecOptions{}); err != nil {
		t.Fatalf("Exec 1: %v", err)
	}
	res, err := b.Exec(context.Background(), "echo $X", gobash.ExecOptions{})
	if err != nil {
		t.Fatalf("Exec 2: %v", err)
	}
	if res.Stdout != "\n" {
		t.Errorf("Stdout = %q; want %q", res.Stdout, "\n")
	}
}

// TestPhase5PerCallEnvDoesNotPolluteBase covers the §5.6 + §5.7 contract:
// when ExecOptions.Env is supplied (without ReplaceEnv), the per-call
// vars and any exports made during the call stay local to that call.
func TestPhase5PerCallEnvDoesNotPolluteBase(t *testing.T) {
	b, err := gobash.New(gobash.BashOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// Per-call overrides and script exports must both be ephemeral.
	_, err = b.Exec(context.Background(),
		"export X=should_not_persist",
		gobash.ExecOptions{Env: map[string]string{"X": "once"}})
	if err != nil {
		t.Fatalf("Exec 1: %v", err)
	}
	res, err := b.Exec(context.Background(), "echo \"got=${X:-unset}\"", gobash.ExecOptions{})
	if err != nil {
		t.Fatalf("Exec 2: %v", err)
	}
	if res.Stdout != "got=unset\n" {
		t.Errorf("per-call export leaked: Stdout = %q; want %q",
			res.Stdout, "got=unset\n")
	}
}

// ReplaceEnv replaces only this call's environment; exports remain local.
func TestPhase5ReplaceEnvDoesNotPersistExports(t *testing.T) {
	b, err := gobash.New(gobash.BashOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = b.Exec(context.Background(),
		"export Y=persists",
		gobash.ExecOptions{Env: map[string]string{"BASE": "1"}, ReplaceEnv: true})
	if err != nil {
		t.Fatalf("Exec 1: %v", err)
	}
	res, err := b.Exec(context.Background(), "echo \"y=${Y:-unset}\"", gobash.ExecOptions{})
	if err != nil {
		t.Fatalf("Exec 2: %v", err)
	}
	if res.Stdout != "y=unset\n" {
		t.Errorf("ReplaceEnv+export leaked: Stdout = %q", res.Stdout)
	}
}

// TestPhase5SetEPropagates is the §5.7 acceptance for `set -e`: after a
// non-zero command, the script aborts and ExitCode reflects the failure.
func TestPhase5SetEPropagates(t *testing.T) {
	b, err := gobash.New(gobash.BashOptions{})
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.Exec(context.Background(),
		"set -e; false; echo should_not_run",
		gobash.ExecOptions{})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if res.ExitCode == 0 {
		t.Errorf("ExitCode = 0; want non-zero (set -e abort)")
	}
	if strings.Contains(res.Stdout, "should_not_run") {
		t.Errorf("set -e did not abort: Stdout = %q", res.Stdout)
	}
}

func TestCdAndAccessUseVirtualFilesystem(t *testing.T) {
	root := filepath.ToSlash(filepath.Join(t.TempDir(), "virtual"))
	b, err := gobash.New(gobash.BashOptions{
		Cwd: root,
		Files: map[string]gbfs.FileInit{
			root + "/visible":    {Dir: true},
			root + "/restricted": {Dir: true},
			root + "/read-only":  {Content: []byte("virtual\n"), Mode: 0o400},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.FS().Chmod(root+"/restricted", 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name   string
		script string
		stdout string
		stderr string
		status int
	}{
		{name: "absolute", script: `cd "$PWD/visible" && pwd`, stdout: root + "/visible\n"},
		{name: "relative", script: `command cd visible && builtin cd .. && pwd`, stdout: root + "\n"},
		{name: "previous directory", script: `cd visible && cd - && printf '%s\n' "$PWD" "$OLDPWD"`, stdout: root + "\n" + root + "\n" + root + "/visible\n"},
		{name: "subshell", script: `(cd visible && pwd) && pwd`, stdout: root + "/visible\n" + root + "\n"},
		{name: "access predicates", script: `test -r read-only && ! test -w read-only && test -w restricted && test -x visible && ! test -x restricted`},
		{name: "restricted", script: `cd restricted; status=$?; pwd; exit "$status"`, stdout: root + "\n", stderr: "cd: permission denied: \"restricted\"\n", status: 1},
		{name: "missing", script: `cd missing`, stderr: "cd: no such file or directory: \"missing\"\n", status: 1},
		{name: "file", script: `cd read-only`, stderr: "cd: no such file or directory: \"read-only\"\n", status: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			res, err := b.Exec(t.Context(), tt.script, gobash.ExecOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if res.ExitCode != tt.status || res.Stdout != tt.stdout || res.Stderr != tt.stderr {
				t.Fatalf("%s returned exit %d, stdout %q, stderr %q", tt.script, res.ExitCode, res.Stdout, res.Stderr)
			}
		})
	}
}

// TestPhase5StdinPropagates re-asserts ExecOptions.Stdin wiring through
// the bridge (Phase 1 already covered this; we keep the assertion here
// so Phase 5's regression surface owns it explicitly).
func TestPhase5StdinPropagates(t *testing.T) {
	b, err := gobash.New(gobash.BashOptions{})
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.Exec(context.Background(),
		`read x; read y; echo "$x|$y"`,
		gobash.ExecOptions{Stdin: strings.NewReader("foo\nbar\n")})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if res.Stdout != "foo|bar\n" {
		t.Errorf("Stdout = %q; want %q", res.Stdout, "foo|bar\n")
	}
}

// TestPhase5StdoutWriterStillCapturesCorrectly confirms the
// caller-supplied Stdout writer keeps working through the bridge.
func TestPhase5StdoutWriterStillCapturesCorrectly(t *testing.T) {
	b, err := gobash.New(gobash.BashOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	res, err := b.Exec(context.Background(),
		"echo via-writer",
		gobash.ExecOptions{Stdout: &buf})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if buf.String() != "via-writer\n" {
		t.Errorf("writer captured %q; want %q", buf.String(), "via-writer\n")
	}
	if res.Stdout != "" {
		t.Errorf("Stdout should be empty when writer supplied; got %q", res.Stdout)
	}
}

// TestPhase5ParserLimitsSurfaceFromExec confirms the parser-side hard
// limits (§4.2) now surface from Exec because Phase 5 routes parsing
// through gobash/parser.Parse instead of raw syntax.NewParser. We use
// the smallest reproducible limit (MaxInputSize) to keep the test cheap.
func TestPhase5ParserLimitsSurfaceFromExec(t *testing.T) {
	b, err := gobash.New(gobash.BashOptions{})
	if err != nil {
		t.Fatal(err)
	}
	huge := strings.Repeat("a", (1<<20)+1) // MaxInputSize + 1
	_, err = b.Exec(context.Background(), huge, gobash.ExecOptions{})
	if err == nil {
		t.Fatal("expected ParseError; got nil")
	}
	var pe *gobash.ParseError
	if !errors.As(err, &pe) {
		t.Fatalf("err = %T %v; want *gobash.ParseError", err, err)
	}
}
