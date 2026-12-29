package shell_test

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"clara/pkg/core"
	"clara/pkg/tool/shell"
)

func TestBackgroundSnapshotsDoNotConsumeAndExitIsRetained(t *testing.T) {
	commands := shell.NewCommands(shell.NewLocal())
	defer commands.Close()
	result, err := commands.Start(t.Context(), shell.Spec{Command: "printf first; sleep 1.3; printf last; exit 7"}, time.Second)
	id := result.Terminal.ID
	if err != nil || id == "" || !strings.Contains(result.Content, "first") {
		t.Fatalf("start: %+v %v", result, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	var info shell.TerminalInfo
	for time.Now().Before(deadline) {
		if err := commands.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		for _, value := range commands.Terminals() {
			if value.ID == id {
				info = value
			}
		}
		if info.Status != "running" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if info.Status != "failed" || info.Poll.ExitCode != 7 || !strings.Contains(info.Poll.Output, "firstlast") {
		t.Fatalf("snapshot %+v", info)
	}
	final, err := commands.Poll(t.Context(), id, "", time.Second)
	if err != nil || !final.IsError || final.Terminal != info || !strings.Contains(final.Content, "last") || strings.Contains(final.Content, "first") {
		t.Fatalf("monitor stole or duplicated output: %+v %v", final, err)
	}
	if len(commands.Terminals()) != 0 {
		t.Fatal("completed cursor not retired")
	}
}

func TestCanceledWaitAndConcurrentStopKeepCorrectState(t *testing.T) {
	commands := shell.NewCommands(shell.NewLocal())
	defer commands.Close()
	commands.NoDefaultTimeout = true
	start, err := commands.Start(t.Context(), shell.Spec{Command: "printf ready; sleep 30"}, time.Second)
	id := start.Terminal.ID
	if err != nil || id == "" {
		t.Fatalf("start: %+v %v", start, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { _, err := commands.Poll(ctx, id, "", 30*time.Second); done <- err }()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("wait not canceled: %v", err)
	}
	if err := commands.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if commands.Terminals()[0].Status != "running" {
		t.Fatal("canceled wait killed process")
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		result, err := commands.Poll(t.Context(), id, "", 30*time.Second)
		if err != nil || result.IsError || !strings.Contains(result.Content, "Command stopped") {
			t.Errorf("concurrent stop lost its reason: %+v %v", result, err)
		}
	}()
	go func() {
		defer wg.Done()
		if err := commands.Stop(t.Context(), id); err != nil {
			t.Error(err)
		}
	}()
	wg.Wait()
	for _, info := range commands.Terminals() {
		if info.ID == id && info.Status != "stopped" {
			t.Fatalf("stop lost race: %+v", info)
		}
	}
}

func TestNoTimeoutIsExplicitOptInForRunners(t *testing.T) {
	runner := shell.NewLocal()
	process, err := runner.Start(t.Context(), shell.Spec{Command: "sleep 0.15; printf done", Timeout: 20 * time.Millisecond, NoTimeout: true})
	if err != nil {
		t.Fatal(err)
	}
	defer process.Close()
	result, err := process.Poll(t.Context(), time.Second)
	if err != nil || result.TimedOut || !strings.Contains(result.Output, "done") {
		t.Fatalf("no-timeout %+v %v", result, err)
	}
	limited, err := runner.Start(t.Context(), shell.Spec{Command: "sleep 5", Timeout: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer limited.Close()
	result, err = limited.Poll(t.Context(), time.Second)
	if err != nil || !result.TimedOut {
		t.Fatalf("explicit timeout lost %+v %v", result, err)
	}
}

type snapshotFixtureRunner struct {
	process *snapshotFixtureProcess
	spec    shell.Spec
}

func (r *snapshotFixtureRunner) Start(_ context.Context, spec shell.Spec) (shell.Process, error) {
	r.spec = spec
	r.process = &snapshotFixtureProcess{}
	return r.process, nil
}

type snapshotFixtureProcess struct {
	finished atomic.Bool
	lastWait time.Duration
}

func (p *snapshotFixtureProcess) Write(context.Context, string) error { return nil }
func (p *snapshotFixtureProcess) Kill(context.Context) error {
	p.finished.Store(true)
	return nil
}
func (p *snapshotFixtureProcess) Close() error { return p.Kill(context.Background()) }
func (p *snapshotFixtureProcess) Poll(_ context.Context, wait time.Duration) (shell.Poll, error) {
	p.lastWait = wait
	return shell.Poll{Running: !p.finished.Load(), Output: "retained output"}, nil
}
func (p *snapshotFixtureProcess) Snapshot(context.Context) (shell.Poll, error) {
	return shell.Poll{Running: !p.finished.Load(), Output: "retained output"}, nil
}

func TestCommandWaitDuration(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		wait, startWait, pollWait time.Duration
	}{
		{"zero", 0, 5 * time.Second, 10 * time.Second},
		{"negative", -1, 5 * time.Second, 10 * time.Second},
		{"subsecond", 125 * time.Millisecond, 125 * time.Millisecond, 125 * time.Millisecond},
		{"long", math.MaxInt64, math.MaxInt64, math.MaxInt64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &snapshotFixtureRunner{}
			commands := shell.NewCommands(runner)
			defer commands.Close()
			start, err := commands.Start(t.Context(), shell.Spec{Command: "fixture"}, tc.wait)
			if err != nil || start.Terminal.ID == "" || runner.process.lastWait != tc.startWait {
				t.Fatalf("start wait %s: %+v %v", tc.startWait, start, err)
			}
			result, err := commands.Poll(t.Context(), start.Terminal.ID, "", tc.wait)
			if err != nil || result.IsError || runner.process.lastWait != tc.pollWait {
				t.Fatalf("poll wait %s: %+v %v", tc.pollWait, result, err)
			}
		})
	}
}

func TestCommandRuntimeLimit(t *testing.T) {
	runner := &snapshotFixtureRunner{}
	commands := shell.NewCommands(runner)
	defer commands.Close()
	result, err := commands.Start(t.Context(), shell.Spec{Command: "fixture", Timeout: -1}, 0)
	if err != nil || !result.IsError || runner.process != nil {
		t.Fatalf("invalid timeout: %+v %v", result, err)
	}
	ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Timeout: 25 * time.Hour})
	result, err = commands.Start(ctx, shell.Spec{Command: "fixture"}, 0)
	if err != nil || result.IsError || runner.spec.Timeout != 25*time.Hour {
		t.Fatalf("inherited runtime limit: %+v %v", runner.spec, err)
	}
	for _, tc := range []struct {
		unlimited     bool
		timeout, want time.Duration
		noTimeout     bool
	}{
		{false, 0, 10 * time.Minute, false},
		{true, 0, 10 * time.Minute, true},
		{true, 24 * time.Hour, 24 * time.Hour, false},
		{false, 25 * time.Hour, 25 * time.Hour, false},
	} {
		commands.NoDefaultTimeout = tc.unlimited
		result, err := commands.Start(t.Context(), shell.Spec{Command: "fixture", Timeout: tc.timeout}, 0)
		if err != nil || result.IsError || runner.spec.Timeout != tc.want || runner.spec.NoTimeout != tc.noTimeout {
			t.Fatalf("runtime limit %+v: %+v %v", tc, runner.spec, err)
		}
	}
}

func TestCompletedTerminalKeepsUnreadOutputAndNotifiesOnlyChanges(t *testing.T) {
	runner := &snapshotFixtureRunner{}
	commands := shell.NewCommands(runner)
	defer commands.Close()
	var notifications atomic.Int32
	commands.OnChange = func(shell.TerminalInfo) { notifications.Add(1) }
	var oldest, latest string
	for i := range 34 {
		start, err := commands.Start(t.Context(), shell.Spec{Command: "fixture"}, time.Second)
		id := start.Terminal.ID
		if err != nil || id == "" {
			t.Fatalf("start: %+v %v", start, err)
		}
		if i == 0 {
			oldest = id
		}
		latest = id
		before := notifications.Load()
		if err := commands.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		if notifications.Load() != before {
			t.Fatal("unchanged snapshot produced notification")
		}
		runner.process.finished.Store(true)
		if err := commands.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if len(commands.Terminals()) != 34 || notifications.Load() != 34 {
		t.Fatalf("cache %d, notifications %d", len(commands.Terminals()), notifications.Load())
	}
	for _, id := range []string{oldest, latest} {
		retained, err := commands.Poll(t.Context(), id, "", 0)
		if err != nil || retained.IsError || !strings.Contains(retained.Content, "retained output") {
			t.Fatalf("retained: %+v %v", retained, err)
		}
	}
}

func TestStopAllAndExplicitBackgroundTimeout(t *testing.T) {
	commands := shell.NewCommands(shell.NewLocal())
	commands.NoDefaultTimeout = true
	defer commands.Close()
	for range 2 {
		if start, err := commands.Start(t.Context(), shell.Spec{Command: "sleep 30"}, time.Second); err != nil || start.Terminal.ID == "" {
			t.Fatalf("start: %+v %v", start, err)
		}
	}
	if err := commands.Stop(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	for _, info := range commands.Terminals() {
		if info.Status != "stopped" {
			t.Fatalf("stop all: %+v", info)
		}
		result, err := commands.Poll(t.Context(), info.ID, "", 0)
		if err != nil || result.IsError || !strings.Contains(result.Content, "Command stopped") {
			t.Fatalf("user stop was not explicit: %+v %v", result, err)
		}
	}
	start, err := commands.Start(t.Context(), shell.Spec{Command: "sleep 30", Timeout: 2 * time.Second}, time.Second)
	id := start.Terminal.ID
	if err != nil || id == "" {
		t.Fatalf("start: %+v %v", start, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := commands.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		if commands.Terminals()[0].Status != "running" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	info := commands.Terminals()[0]
	if info.ID != id || info.Status != "timed_out" {
		t.Fatalf("explicit timeout ignored by unlimited host: %+v", info)
	}
}

func TestCanceledStdinWriteDoesNotKillTerminal(t *testing.T) {
	commands := shell.NewCommands(shell.NewLocal())
	defer commands.Close()
	start, err := commands.Start(t.Context(), shell.Spec{Command: "sleep 30"}, time.Second)
	if err != nil || start.Terminal.ID == "" {
		t.Fatalf("start: %+v %v", start, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := commands.Poll(ctx, start.Terminal.ID, strings.Repeat("x", 1<<20), 0); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked stdin write did not cancel: %v", err)
	}
	if err := commands.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if commands.Terminals()[0].Status != "running" {
		t.Fatal("canceling stdin killed the background process")
	}
}

func TestConcurrentStopAndSessionCloseReapTheProcess(t *testing.T) {
	commands := shell.NewCommands(shell.NewLocal())
	start, err := commands.Start(t.Context(), shell.Spec{Command: "sleep 30"}, time.Second)
	id := start.Terminal.ID
	if err != nil || id == "" {
		t.Fatalf("start: %+v %v", start, err)
	}
	var group sync.WaitGroup
	for _, close := range []func() error{func() error { return commands.Stop(t.Context(), id) }, commands.Close} {
		group.Go(func() {
			if err := close(); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	for _, info := range commands.Terminals() {
		if info.Status == "running" || info.Poll.Running {
			t.Fatalf("session close left a live process: %+v", info)
		}
	}
}
