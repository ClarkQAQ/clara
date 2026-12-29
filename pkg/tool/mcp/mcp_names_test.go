package mcp

import (
	"slices"
	"strings"
	"testing"
)

func TestMCPNames(t *testing.T) {
	entries := []Name{
		{"first", "--shared toolbox!!", "ping"},
		{"second", "shared___toolbox", "ping"},
		{"third", "shared_toolbox_a7937b", "run"},
		{"first", "--shared toolbox!!", "fetch.map"},
		{"", "svc", "a-b"},
		{"", "svc", "a_b"},
		{"", "Test", strings.Repeat("x", 63)},
		{"", "文档", "run📁"},
		{"", strings.Repeat("z", 29) + " --first", "ping"},
	}
	want := []string{
		"mcp__shared_toolbox_a7937b64__ping",
		"mcp__shared_toolbox__ping",
		"mcp__shared_toolbox_a7937b__run",
		"mcp__shared_toolbox_a7937b64__fetch_map",
		"mcp__svc__a_b_0e5c3ecc",
		"mcp__svc__a_b_7544fe5c",
		"mcp__Test__" + strings.Repeat("x", 44) + "_91d731f5",
		"mcp__server__run__",
		"mcp__" + strings.Repeat("z", 29) + "__ping",
	}
	if got := Names(entries); !slices.Equal(got, want) {
		t.Fatalf("names: %q, want %q", got, want)
	}
	entries[4], entries[5] = entries[5], entries[4]
	got := Names(entries)
	if got[4] != want[5] || got[5] != want[4] {
		t.Fatal("relisting changed tool names", got)
	}
}

func TestMCPRemoteNames(t *testing.T) {
	part := "mcp__" + strings.Repeat("a", 30) + "_cf4853__"
	local := []string{part + "prompt", "mcp__other__run"}
	remote := []string{part + "prompt", part + "fetch__map", "mcp__extra__list", "mcp__other__" + strings.Repeat("x", 52)}
	got := RemoteNames(local, remote)
	if !slices.Equal(got, RemoteNames(local, remote)) || got[0] == local[0] || got[2] != remote[2] || len(got[3]) > 64 {
		t.Fatalf("remote names: %v", got)
	}
	prefix, ok := strings.CutSuffix(got[0], "__prompt")
	if !ok || !strings.HasPrefix(prefix, strings.TrimSuffix(part, "__")+"_") || got[1] != prefix+"__fetch__map" {
		t.Fatalf("inconsistent namespace: %v", got)
	}
}
