package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"clara/pkg/util/process"
	"golang.org/x/sys/windows"
)

func TestWindowsJobChild(t *testing.T) {
	if os.Getenv("CLARA_TEST_JOB_CHILD") != "1" {
		t.Skip("subprocess fixture")
	}
	time.Sleep(time.Minute)
}

func TestWindowsProcessTreeAndConPTY(t *testing.T) {
	shell, err := process.ResolveShell()
	if err != nil {
		t.Fatal(err)
	}
	if strings.EqualFold(filepath.Base(shell), "cmd.exe") {
		t.Skip("this test uses the standard Windows PowerShell installation")
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tty := range []bool{false, true} {
		t.Run(fmt.Sprintf("tty=%t", tty), func(t *testing.T) {
			process, err := NewLocal().Start(t.Context(), Spec{
				Command: "$p = Start-Process -FilePath $env:CLARA_TEST_EXE -ArgumentList '-test.run=^TestWindowsJobChild$' -PassThru; Write-Output ('CLARA-PID=' + $p.Id + ':'); Start-Sleep 60",
				Workdir: t.TempDir(), TTY: tty, Timeout: 10 * time.Second,
				Env: map[string]string{"CLARA_TEST_EXE": executable, "CLARA_TEST_JOB_CHILD": "1"},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer process.Close()
			var output string
			for {
				poll, err := process.Poll(t.Context(), 100*time.Millisecond)
				if err != nil {
					t.Fatal(err)
				}
				output += poll.Output
				_, suffix, found := strings.Cut(output, "CLARA-PID=")
				pidText, _, complete := strings.Cut(suffix, ":")
				if found && complete {
					pid, err := strconv.ParseUint(pidText, 10, 32)
					if err != nil {
						t.Fatal(err, output)
					}
					child, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
					if err != nil {
						t.Fatal(err)
					}
					defer windows.CloseHandle(child)
					if err := process.Close(); err != nil {
						t.Fatal(err)
					}
					if state, err := windows.WaitForSingleObject(child, 3000); err != nil || state != windows.WAIT_OBJECT_0 {
						t.Fatalf("descendant remained running: %d, %v", state, err)
					}
					break
				}
				if !poll.Running {
					t.Fatal("child PID was not captured", output)
				}
			}
		})
	}
}
