package agentfs

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"clara/pkg/tool"
)

func TestVirtualTerminals(t *testing.T) {
	store, _ := workspaceStore(t)
	ns := Namespace{Store: store, Account: "one"}
	var mu sync.Mutex
	var saved []byte
	create := func() *tool.TerminalManager {
		backend := TerminalBackend(ns, nil, func() string { return DefaultCwd }, CommandOptions{})
		m := tool.NewTerminalManager(backend, func(data []byte) error {
			mu.Lock()
			defer mu.Unlock()
			saved = data
			return nil
		})
		mu.Lock()
		defer mu.Unlock()
		if err := m.Restore(saved); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := create()
	t.Cleanup(func() { _ = m.Destroy(context.Background()) })
	type response struct {
		Terminal, Output, Status, Waited, Cwd, Foreground string
		Running                                           bool
		ExitCode                                          *int
	}
	action := func(input string) response {
		t.Helper()
		data, err := m.Action(t.Context(), "tab", false, []byte(input))
		if err != nil {
			t.Fatalf("%s: %v", input, err)
		}
		var out response
		if err = json.Unmarshal(data, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	first := action(`{"op":"open","name":"work","command":"mkdir Design && cd Design && export LANG=zh_CN.UTF-8 && export DROP=1 && localname=sample && a=(red blue) && print_name() { echo restored-$localname-${a[1]}; }"}`)
	if first.Cwd != "local:///mnt/Design" {
		t.Fatalf("first: %+v", first)
	}
	other := action(`{"op":"open","command":"pwd; echo $LANG"}`)
	if other.Cwd != "local:///mnt" || strings.Contains(other.Output, "zh_CN.UTF-8") {
		t.Fatalf("other: %+v", other)
	}
	env := action(`{"op":"send","window":"work","keys":["unset DROP; echo $LANG; echo prior-$localname; pwd","Enter"]}`)
	if !strings.Contains(env.Output, "prior-sample") || !strings.Contains(env.Output, "zh_CN.UTF-8") || !strings.Contains(env.Output, "/mnt/Design") {
		t.Fatalf("environment: %+v", env)
	}
	multi := action(`{"op":"send","window":1,"keys":["for x in 2 3; do","Enter","echo item-$x","Enter","done","Enter","echo next-$LANG","Enter"]}`)
	if !strings.Contains(multi.Output, "item-3") || !strings.Contains(multi.Output, "next-zh_CN") {
		t.Fatalf("multiline: %+v", multi)
	}
	action(`{"op":"send","window":1,"keys":["read answer; echo got-$answer","Enter"],"wait":"none"}`)
	reader := action(`{"op":"send","window":1,"keys":["stdin","Enter"],"match":"got-stdin","timeout":2}`)
	if reader.Waited != "match" {
		t.Fatalf("stdin: %+v", reader)
	}
	busy := action(`{"op":"send","window":1,"keys":["sleep 30","Enter"],"wait":"none"}`)
	if busy.Foreground != "sleep" {
		t.Fatalf("missing foreground process: %+v", busy)
	}
	cancel := action(`{"op":"send","window":1,"keys":["C-c"]}`)
	if !strings.Contains(cancel.Output, "^C") {
		t.Fatalf("C-c: %+v", cancel)
	}
	work := action(`{"op":"send","window":1,"keys":["echo done >> file; echo reached-$LANG; sleep 30","Enter"],"match":"reached-zh_CN","timeout":2}`)
	if work.Waited != "match" {
		t.Fatalf("interrupted: %+v", work)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m = create()
	restored := action(`{"op":"read","window":1,"offset":0}`)
	if restored.Status != "interrupted" || restored.Terminal != first.Terminal || !strings.Contains(restored.Output, "item-3") {
		t.Fatalf("restore: %+v", restored)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m = create()
	again := action(`{"op":"read","window":1,"offset":0}`)
	if again.Status != "interrupted" || strings.Count(again.Output, "Command interrupted by restart.") != 1 {
		t.Fatalf("second restart: %+v", again)
	}
	resumed := action(`{"op":"send","window":1,"keys":["echo saved-$LANG-$DROP; cat file; print_name","Enter"]}`)
	if !strings.Contains(resumed.Output, "saved-zh_CN.UTF-8-\r\n") || !strings.Contains(resumed.Output, "done") || !strings.Contains(resumed.Output, "restored-sample-blue") {
		t.Fatalf("after restore: %+v", resumed)
	}
	body, err := store.Read(t.Context(), "one", "/Design/file")
	if err != nil || string(body) != "done\n" {
		t.Fatalf("replayed file: %q, %v", body, err)
	}
	action(`{"op":"send","window":1,"keys":["echo part"],"wait":"none"}`)
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m = create()
	pending := action(`{"op":"send","window":1,"keys":["ial-$localname","Enter"],"match":"partial-sample","timeout":2}`)
	if pending.Waited != "match" {
		t.Fatalf("lost pending input: %+v", pending)
	}
	exit := action(`{"op":"send","window":1,"keys":["exit 4","Enter"],"wait":"exit","timeout":1}`)
	if exit.ExitCode == nil || *exit.ExitCode != 4 {
		t.Fatalf("exit: %+v", exit)
	}
}
