//go:build unix

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clara/internal/selected/settings/code"
)

func TestConfigPTYTabSwitchesScope(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	p := startPTY(t, home, cwd)
	p.await(t, 0, "Ready")
	openSuggestions := func(keys, title, value string) {
		t.Helper()
		after := len(p.output())
		p.send(t, keys)
		p.await(t, after, title)
		after = strings.LastIndex(p.output(), title)
		p.await(t, after, "Tab")
		p.await(t, after, "Prompt suggestions")
		p.await(t, after, value)
		_, rows, _ := strings.Cut(p.output()[after:], "Prompt suggestions")
		first, _, _ := strings.Cut(rows, "\n")
		if !strings.Contains(first, value) {
			t.Fatalf("expected %q on the prompt suggestions row, got %q", value, first)
		}
		mark := len(p.output())
		p.send(t, "\r")
		p.await(t, mark, "tui.prompt_suggestions")
		p.await(t, strings.LastIndex(p.output(), "tui.prompt_suggestions"), value)
	}
	openSuggestions("/config\r", "[Global]", "Default (On)")
	mark := len(p.output())
	p.send(t, "\x1b[B\x1b[B\r")
	p.await(t, mark, "Saved for next launch")
	openSuggestions("\t", "[Project]", "Inherit (Off)")
	mark = len(p.output())
	p.send(t, "\x1b[B\r")
	p.await(t, mark, "Saved for next launch")
	mark = len(p.output())
	p.send(t, "\x1b")
	p.await(t, mark, "Ready")
	p.send(t, "/exit\r")
	if err := p.cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]bool{home: false, filepath.Join(cwd, ".clara"): true} {
		body, err := os.ReadFile(filepath.Join(dir, "settings.json"))
		if err != nil {
			t.Fatal(err)
		}
		var saved setting.Config
		if err := json.Unmarshal(body, &saved); err != nil || saved.TUI.PromptSuggestions == nil || *saved.TUI.PromptSuggestions != want {
			t.Fatalf("expected prompt_suggestions=%t in %s, got %s: %v", want, dir, body, err)
		}
	}
	t.Setenv("CLARA_CODE_HOME", home)
	c, err := setting.LoadWith(t.Context(), setting.LoadOptions{Cwd: cwd, SkipCloud: true})
	if err != nil || c.TUI.PromptSuggestions == nil || !*c.TUI.PromptSuggestions {
		t.Fatalf("reload after /config: %v %v", c.TUI.PromptSuggestions, err)
	}
}

func TestConfigPTYChangesTranscriptPageLength(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	p := startPTY(t, t.TempDir(), t.TempDir())
	p.await(t, 0, "Ready")
	press := func(keys, want string) {
		t.Helper()
		mark := len(p.output())
		p.send(t, keys)
		p.await(t, mark, want)
	}
	press("/help\r", "opens a read-only transcript")
	press("/config\r", "[Global]")
	press("\x1b[F", "Default (1000)")
	press("\r", "tui.pager_lines")
	press("7\r", "Saved · 7 lines per page")
	press("\t", "Inherit (7)")
	press("\x1b", "Ready")
	press("\x0f", "Page ")
	press("\x1b[H", "Page 1/")
	press("\x1b[C", "Page 2/")
	press("\x0f", "Ready")
	assertMainScreen(t, p.output())
}
