package terminal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"clara/internal/selected/coding/code"
	session "clara/internal/selected/coding/code/store"
	"clara/internal/selected/settings/code"
	"clara/pkg/tui"
	"clara/pkg/util/clipboard"
)

type attachmentResult struct {
	items       []session.Attachment
	text, owner string
	err         error
}

func (r *attachmentResult) paste(ctx context.Context, home string, limits setting.Images, content clipboard.Content) {
	if len(content.Image) == 0 {
		r.text = content.Text
		return
	}
	item, err := coding.AttachBytes(ctx, home, "clipboard.png", content.Image, limits)
	if err != nil {
		r.err = err
		return
	}
	r.items = []session.Attachment{item}
}

func (a *app) loadAttachments(paths []string, original string) bool {
	if a.conv == nil {
		return false
	}
	if len(paths) > 0 && !a.conv.SupportsImages() {
		a.notice(errors.New("this model does not support image inputs; switch models before attaching images"))
		return false
	}
	if a.attachmentResults != nil {
		a.hint = "An image is already loading"
		return false
	}
	home, cwd, limits := a.host.Config.Home, a.space.Cwd, a.conv.ImageLimits()
	owner := a.conv.Store.Meta().ID
	out := make(chan attachmentResult, 1)
	a.attachmentResults = out
	ctx := a.ctx
	timeout := a.host.Config.Timeouts.Clipboard()
	a.editor.insertPending(original)
	go func() {
		result := attachmentResult{owner: owner}
		if len(paths) == 0 {
			content, err := clipboard.Read(ctx, timeout)
			if errors.Is(err, clipboard.ErrUnavailable) {
				result.err = fmt.Errorf("%w; use /attach PATH", err)
			} else if err != nil {
				result.err = err
			} else {
				result.paste(ctx, home, limits, content)
			}
			out <- result
			return
		}
		if limits.ExceedsAttachmentCount(len(paths)) {
			result.err = errors.New("too many image attachments")
			out <- result
			return
		}
		total := 0
		for _, path := range paths {
			item, err := coding.LoadAttachment(ctx, home, cwd, path, limits)
			if err != nil {
				result.err = err
				break
			}
			total += item.Size
			if limits.ExceedsTotalBytes(total) {
				result.err = errors.New("images exceed the total attachment byte limit")
				break
			}
			result.items = append(result.items, item)
		}
		out <- result
	}()
	return true
}
func (a *app) acceptAttachments(result attachmentResult) {
	a.attachmentResults = nil
	if a.conv == nil || result.owner != a.conv.Store.Meta().ID {
		return
	}
	pending := -1
	for i, span := range a.editor.images {
		if span.pending {
			pending = i
			break
		}
	}
	if pending < 0 {
		return
	}
	span := a.editor.images[pending]
	if result.err == nil && len(result.items) > 0 {
		result.err = coding.CheckDraftImages(a.host.Config.Home, a.conv.ImageLimits(), a.attachments, result.items)
		if result.err == nil && !a.conv.SupportsImages() {
			result.err = errors.New("this model does not support image inputs; switch models and attach again")
		}
	}
	before := a.editor.at
	text := result.text
	if result.err != nil {
		text = span.original
	}
	a.editor.delete(span.start, span.end)
	a.editor.insert(text)
	if result.err == nil {
		for _, item := range result.items {
			a.editor.insertImage(item)
		}
	}
	end := a.editor.at
	if before <= span.start {
		a.editor.at = before
	} else if before >= span.end {
		a.editor.at = before + end - span.end
	}
	a.syncDraftImages()
	if result.err != nil {
		a.notice(result.err)
	}
}

func (a *app) manageAttachments() {
	p := &picker{kind: "attachments", title: "Image attachments · " + a.host.Config.TUI.Hint("picker", "delete_attachment") + " removes selected image"}
	for i, item := range a.attachments {
		p.items = append(p.items, choice{id: fmt.Sprint(i), label: fmt.Sprintf("[Image #%d] %s · %dx%d", i+1, item.Filename, item.Width, item.Height)})
	}
	if len(p.items) == 0 {
		a.hint = "No image attachments"
		return
	}
	a.picker = p
}
func (p *painter) attachmentHistory(items []session.Attachment) []string {
	var rows []string
	for i, item := range items {
		rows = append(rows, p.Style(tui.Dim, tui.Truncate(fmt.Sprintf("  [Image #%d] %s · %dx%d", i+1, item.Filename, item.Width, item.Height), p.Width)))
	}
	if len(rows) > 0 {
		rows = append(rows, "")
	}
	return rows
}
func (a *app) replayAttachments(items []session.Attachment) {
	if len(items) == 0 {
		return
	}
	copy := append([]session.Attachment(nil), items...)
	if a.view.cell(session.Cell{Kind: "attachments", Attachments: copy}) {
		a.reflow = true
	}
}
func (a *app) keyContext() string {
	if a.loginForm != nil || a.setup != nil && a.setup.step == setupProtocol {
		return "picker"
	}
	if a.question != nil {
		return "question"
	}
	if a.picker != nil && a.picker.history == nil {
		if a.picker.kind == "rewind" || a.picker.kind == checklistPicker {
			return "rewind"
		}
		return "picker"
	}
	return "composer"
}
func (a *app) configureUI() {
	t := a.host.Config.TUI
	a.view.home = a.host.Config.Home
	a.view.markdown = t.Markdown
	a.view.previewLines = t.ToolOutputLines
	a.view.animate = t.Animations
	switch t.Color {
	case "", "auto":
		_, disabled := os.LookupEnv("NO_COLOR")
		a.view.Color = !disabled
	case "always":
		a.view.Color = true
	case "never":
		a.view.Color = false
	}
}
func (a *app) hints(text string) string {
	if !setting.Enabled(a.host.Config.TUI.ShowTooltips) {
		return ""
	}
	context := a.keyContext()
	replacements := map[string]string{"Enter": a.host.Config.TUI.Hint(context, "confirm"), "Esc": a.host.Config.TUI.Hint(context, "cancel")}
	if context == "composer" {
		replacements["Enter"] = a.host.Config.TUI.Hint(context, "submit")
		replacements["Shift+Tab"] = a.host.Config.TUI.Hint(context, "cycle_mode")
		replacements["Alt+Enter"] = a.host.Config.TUI.Hint(context, "newline")
		if replacements["Alt+Enter"] == "Alt+Enter" {
			replacements["Alt+Enter"] = "Shift+Enter / Alt+Enter"
		}
	}
	if context == "question" {
		replacements["Enter"] = a.host.Config.TUI.Hint(context, "submit")
		replacements["Tab"] = a.host.Config.TUI.Hint(context, "notes")
	}
	if context == "rewind" {
		replacements["Ctrl+T"] = a.host.Config.TUI.Hint(context, "details")
	}
	var pairs []string
	for _, old := range []string{"Shift+Tab", "Alt+Enter", "Ctrl+T", "Enter", "Esc", "Tab"} {
		if replacement := replacements[old]; replacement != "" {
			pairs = append(pairs, old, replacement)
		}
	}
	switch context {
	case "composer":
		pairs = append(pairs, "↑/↓", a.host.Config.TUI.Hint(context, "history_previous")+"/"+a.host.Config.TUI.Hint(context, "history_next"))
	case "picker":
		pairs = append(pairs, "↑/↓", a.host.Config.TUI.Hint(context, "previous")+"/"+a.host.Config.TUI.Hint(context, "next"))
	}
	if context == "rewind" {
		pairs = append(pairs, "←/→", a.host.Config.TUI.Hint(context, "previous")+"/"+a.host.Config.TUI.Hint(context, "next"), "↑/↓", a.host.Config.TUI.Hint(context, "scroll_up")+"/"+a.host.Config.TUI.Hint(context, "scroll_down"))
	}
	text = strings.NewReplacer(pairs...).Replace(text)
	return text
}
func (a *app) restoreDraft(text string, items []session.Attachment) {
	if a.editor.text == "" {
		a.setDraft(text, items)
		return
	}
	if len(a.attachments) == 0 {
		for _, item := range items {
			a.editor.insertImage(item)
		}
		a.syncDraftImages()
	}
}
func (a *app) bindKey(input tui.Key) tui.Key {
	if input.Code != "text" && input.Code != "paste" {
		input.Code = a.host.Config.TUI.Dispatch(a.keyContext(), input.Code)
	}
	return input
}
func (a *app) animationInterval() time.Duration {
	if a.question != nil || !setting.Enabled(a.host.Config.TUI.Animations) {
		return time.Second
	}
	return 100 * time.Millisecond
}

func (a *app) questionHints(text string) string {
	if !setting.Enabled(a.host.Config.TUI.ShowTooltips) {
		return ""
	}
	for _, pair := range [][2]string{{"tab", a.host.Config.TUI.Hint("question", "notes")}, {"enter", a.host.Config.TUI.Hint("question", "submit")}, {"esc", a.host.Config.TUI.Hint("question", "cancel")}} {
		text = strings.ReplaceAll(text, pair[0], pair[1])
	}
	return text
}
