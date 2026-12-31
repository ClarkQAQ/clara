package terminal

import (
	"context"
	"testing"

	"clara/internal/selected/chat/agent/shell"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/terminal"
)

func TestChildTerminalUsesOwnDirectory(t *testing.T) {
	var opened string
	manager := terminal.NewManager(func(_ context.Context, r terminal.Request) (terminal.Frame, error) {
		if r.Op == "open" {
			opened = r.Cwd
		}
		return terminal.Frame{Accepted: true}, nil
	}, nil)
	defer manager.Close()
	manager.SetValidateOpen(func(cwd string) error {
		target, err := agentfs.ResolveWorkspace(cwd, "device://parent/work", "")
		if err != nil {
			return err
		}
		if target.Scheme == "local" {
			return shell.ErrLocalShell
		}
		return nil
	})
	var current string
	items := ChildTerminals(manager, agentfs.Files{CwdSource: func() string { return current }})
	var open tool.Tool
	for _, item := range items {
		if item.Info().Name == "clara__terminal__open" {
			open = item
		}
	}
	if open == nil {
		t.Fatal("missing open tool")
	}
	for _, test := range []struct{ cwd, input, want string }{
		{"device://child/work", `{"wait":"none"}`, "device://child/work"},
		{"sftp://box/work", `{"wait":"none","cwd":"some dir"}`, "sftp://box/work/some%20dir"},
		{"local:///mnt", `{"wait":"none","cwd":"device://other/work"}`, "device://other/work"},
		{"local:///mnt", `{"wait":"none"}`, ""},
		{"device://child/work", `{"wait":"none","cwd":"local:///mnt"}`, ""},
	} {
		opened, current = "", test.cwd
		out, err := open.Run(t.Context(), model.ToolCall{Input: test.input})
		if err != nil || out.IsError != (test.want == "") || opened != test.want {
			t.Fatalf("cwd=%s input=%s: opened %s, %+v, %v", test.cwd, test.input, opened, out, err)
		}
	}
}
