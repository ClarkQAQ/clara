//go:build unix

package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSubmittedHighlightsAndPathPastePTY(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	skill := filepath.Join(cwd, ".agents", "skills", "git-commit")
	if err := os.MkdirAll(skill, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("---\nname: git-commit\ndescription: Commit changes\n---\nReview first."), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "test image.png"), imagePNG(t), 0600); err != nil {
		t.Fatal(err)
	}
	p := startPTY(t, home, cwd, "-c", "tui.color=always")
	p.await(t, 0, "Ready")
	p.send(t, "/attach \"test image.png\"\r")
	const marker = "\x1b[36m[Image #1]\x1b[0m"
	p.await(t, 0, marker)
	p.send(t, " $git\t\x1b[200~\"test image.png\"\x1b[201~")
	const styled = marker + " \x1b[36m$git-commit\x1b[0m \"test image.png\""
	p.await(t, 0, styled)
	mark := len(p.output())
	p.send(t, "\r")
	p.await(t, mark, styled+"\r\n")
	p.await(t, mark, `Demo response: [Image #1] $git-commit "test image.png"`)
	p.await(t, strings.LastIndex(p.output(), "Demo response:"), "Ready")

	mark = len(p.output())
	p.send(t, "/new\r")
	p.await(t, mark, "New conversation · session_")
	p.send(t, "/resume\r")
	p.await(t, mark, "Resume a conversation")
	mark = len(p.output())
	p.send(t, "\r")
	p.await(t, mark, styled+"\r\n")
}

func TestAttachmentCardsAndConfigOverridesInTmux(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	path := filepath.Join(cwd, "test image.png")
	if err := os.WriteFile(path, imagePNG(t), 0600); err != nil {
		t.Fatal(err)
	}
	call := startTmux(t, home, "--demo", "--cwd", cwd, "-c", "tui.animations=false", "-c", "tui.tool_output_lines=3")
	await := func(needle string) string {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		var text string
		for time.Now().Before(deadline) {
			text = call("capture-pane", "-p", "-t", "cursor")
			if strings.Contains(text, needle) {
				return text
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("missing %s:\n%s", needle, text)
		return ""
	}
	tip := promptTip(await("Ready"))
	if tip == "" {
		t.Fatal("missing initial prompt tip")
	}
	call("send-keys", "-t", "cursor", "-l", "/attach \""+path+"\"")
	call("send-keys", "-t", "cursor", "Enter")
	await("❯ [Image #1]")
	call("send-keys", "-t", "cursor", "-l", " after")
	call("send-keys", "-t", "cursor", "Home")
	call("send-keys", "-t", "cursor", "-l", "before ")
	await("❯ before [Image #1] after")
	var ix, iy, iv int
	if _, err := fmt.Sscanf(call("display-message", "-p", "-t", "cursor", "#{cursor_x} #{cursor_y} #{cursor_flag}"), "%d %d %d", &ix, &iy, &iv); err != nil {
		t.Fatal(err)
	}
	if ix != 9 || iv != 1 {
		t.Fatal("inline editing displaced native cursor", ix, iy, iv)
	}
	call("resize-window", "-t", "cursor", "-x", "48", "-y", "16")
	await("[Image #1]")
	call("send-keys", "-t", "cursor", "C-g")
	await("Image attachments")
	call("send-keys", "-t", "cursor", "Delete")
	await("❯ before  after")
	call("send-keys", "-t", "cursor", "C-u", "C-k")
	await(tip)
	text := call("capture-pane", "-p", "-t", "cursor")
	if strings.Contains(text, "[Image #1]") {
		t.Fatal("deleted attachment left resize residue", text)
	}
	var x, y, visible int
	if _, err := fmt.Sscanf(call("display-message", "-p", "-t", "cursor", "#{cursor_x} #{cursor_y} #{cursor_flag}"), "%d %d %d", &x, &y, &visible); err != nil {
		t.Fatal(err)
	}
	if x != 2 || visible != 1 {
		t.Fatalf("attachment UI displaced cursor: %d %d %d", x, y, visible)
	}
}
