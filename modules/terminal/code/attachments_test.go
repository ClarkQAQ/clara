package terminal

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clara/internal/selected/coding/code"
	session "clara/internal/selected/coding/code/store"
	"clara/internal/selected/settings/code"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tui"
	"clara/pkg/util/clipboard"
)

func TestSubmitSavedImagesOnce(t *testing.T) {
	a := testApp(t)
	a.host.Config.Images.MaxTotalBytes = 1 << 20
	for i := range 10 {
		img := image.NewRGBA(image.Rect(0, 0, 48, 32))
		for y := range 32 {
			for x := range 48 {
				img.SetRGBA(x, y, color.RGBA{R: byte(i*20 + x), G: byte(17*x + y), B: byte(45 * y), A: 255})
			}
		}
		var pngData bytes.Buffer
		if err := png.Encode(&pngData, img); err != nil {
			t.Fatal(err)
		}
		item, err := coding.AttachBytes(t.Context(), a.host.Config.Home, fmt.Sprintf("%d.png", i), pngData.Bytes(), a.host.Config.Images)
		if err != nil {
			t.Fatal(err)
		}
		a.editor.insertPending("")
		a.acceptAttachments(attachmentResult{owner: a.conv.Session.ID(), items: []session.Attachment{item}})
		if len(a.attachments) != i+1 || item.MediaType != "image/jpeg" {
			t.Fatalf("attachment %d was not added as JPEG: %+v", i, item)
		}
	}
	items := a.attachments
	a.handle(tui.Key{Code: "enter"})
	finishGoalViewTurn(t, a)
	turn, err := a.conv.Store.ReadTurn(0)
	if err != nil || len(turn.Attachments) != len(items) {
		t.Fatalf("submitted turn: %+v, %v", turn, err)
	}
	for i, item := range items {
		if turn.Attachments[i] != item {
			t.Fatalf("submission changed image %d: %+v => %+v", i, item, turn.Attachments[i])
		}
	}
}

func TestDraftDefersBlobVerificationUntilSubmit(t *testing.T) {
	a := testApp(t)
	a.host.Config.Images.MaxTotalBytes = 1 << 20
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 7, 5))); err != nil {
		t.Fatal(err)
	}
	next, err := coding.AttachBytes(t.Context(), a.host.Config.Home, "new.png", data.Bytes(), a.host.Config.Images)
	if err != nil {
		t.Fatal(err)
	}
	missing := session.Attachment{Hash: strings.Repeat("0", 64), Size: 1, Filename: "missing.png"}
	a.setDraft("[Image #1]", []session.Attachment{missing})
	a.editor.insertPending("")
	a.acceptAttachments(attachmentResult{owner: a.conv.Session.ID(), items: []session.Attachment{next}})
	if len(a.attachments) != 2 || a.attachments[1] != next {
		t.Fatal("adding an image reopened an existing attachment")
	}
	text := a.editor.text
	a.handle(tui.Key{Code: "enter"})
	if a.run != nil || a.editor.text != text || len(a.attachments) != 2 || a.attachments[0] != missing {
		t.Fatal("a failed image submission changed the draft")
	}
}

func writeTestImage(t *testing.T, a *app) string {
	t.Helper()
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 7, 5))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(a.space.Cwd, "two words.png")
	if err := os.WriteFile(path, data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPastedImagePathsStayText(t *testing.T) {
	a := testApp(t)
	path := writeTestImage(t, a)
	for _, text := range []string{
		path, `"` + path + `"`, `two\ words.png`, "file://" + strings.ReplaceAll(path, " ", "%20"),
		"first.png second.jpg", "missing.webp", "file://%zz",
	} {
		a.editor.replace("前后")
		a.editor.at = len("前")
		a.handle(tui.Key{Code: "paste", Text: text})
		if a.attachmentResults != nil || len(a.editor.images) != 0 || len(a.attachments) != 0 ||
			a.editor.text != "前"+text+"后" || a.editor.at != len("前"+text) || len(a.view.history) != 0 {
			t.Fatalf("path paste %q changed the draft or started loading: %+v", text, a.editor)
		}
	}
	a.editor.replace("")
	a.handle(tui.Key{Code: "paste", Text: path})
	a.handle(tui.Key{Code: "enter"})
	finishGoalViewTurn(t, a)
	turn, err := a.conv.Store.ReadTurn(0)
	if err != nil || turn.Prompt != path || len(turn.Attachments) != 0 {
		t.Fatalf("submitted path: %+v, %v", turn, err)
	}
}

func TestAttachDraftDeleteAndCapabilityChange(t *testing.T) {
	a := testApp(t)
	path := writeTestImage(t, a)
	a.editor.replace(`/attach "` + path + `"`)
	a.handle(tui.Key{Code: "enter"})
	if a.attachmentResults == nil {
		t.Fatal("/attach did not start loading")
	}
	a.handle(tui.Key{Code: "text", Text: "after"})
	a.handle(tui.Key{Code: "home"})
	a.handle(tui.Key{Code: "text", Text: "Explain this: "})
	select {
	case result := <-a.attachmentResults:
		a.acceptAttachments(result)
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	if a.editor.text != "Explain this: [Image #1]after" || len(a.attachments) != 1 {
		t.Fatal("image conversion lost draft", a.editor.text, a.attachments)
	}
	if rows := a.pane().Rows; !strings.Contains(strings.Join(rows, "\n"), "❯ Explain this: [Image #1]after") {
		t.Fatal(rows)
	}
	original := append([]session.Attachment(nil), a.attachments...)
	a.manageAttachments()
	a.handle(tui.Key{Code: "delete"})
	if len(a.attachments) != 0 || a.picker != nil {
		t.Fatal("attachment deletion failed")
	}
	a.restoreDraft("retry text", original)
	if a.editor.text != "Explain this: [Image #1]after" || len(a.attachments) != 1 {
		t.Fatal("retry replaced a newer draft")
	}
	a.host.Config.Models["text"] = setting.Model{ID: "text", InputModalities: []string{"text"}}
	a.conv.Host.Config = a.host.Config
	if err := a.conv.ChangeModel(t.Context(), "text", ""); err != nil {
		t.Fatal(err)
	}
	a.start(a.editor.text)
	if a.run != nil || len(a.attachments) != 1 || a.editor.text != "Explain this: [Image #1]after" {
		t.Fatal("unsupported submit destroyed the draft")
	}
	a.acceptAttachments(attachmentResult{owner: a.conv.Session.ID(), err: errors.New("bad image")})
	if len(a.attachments) != 1 || a.editor.text != "Explain this: [Image #1]after" {
		t.Fatal("failed loading destroyed draft")
	}
}

func TestConfiguredKeysKeepPasteAndAttachmentActionsDistinct(t *testing.T) {
	a := testApp(t)
	a.host.Config.TUI.Keymap = map[string]map[string]string{"composer": {"paste_image": "alt-v", "attachments": "alt-g"}, "picker": {"delete_attachment": "ctrl-x"}}
	if err := a.host.Config.TUI.ValidateKeys(); err != nil {
		t.Fatal(err)
	}
	if got := a.bindKey(tui.Key{Code: "ctrl-v"}); got.Code != "unbound" {
		t.Fatal(got)
	}
	if got := a.bindKey(tui.Key{Code: "alt-v"}); got.Code != "ctrl-v" {
		t.Fatal(got)
	}
	if got := a.bindKey(tui.Key{Code: "paste", Text: "你好"}); got.Code != "paste" || got.Text != "你好" {
		t.Fatal(got)
	}
	a.picker = &picker{kind: "attachments"}
	if got := a.bindKey(tui.Key{Code: "ctrl-x"}); got.Code != "delete" {
		t.Fatal(got)
	}
	if hint := a.hints("↑/↓ Select Enter Confirm Esc Back"); !strings.Contains(hint, "Enter Confirm") {
		t.Fatal(hint)
	}
}

func TestNoReasoningModelStillHasSelectableDefault(t *testing.T) {
	a := testApp(t)
	a.host.Config.Models["text"] = setting.Model{ID: "text", SupportedReasoningLevels: []model.ReasoningEffort{}}
	a.picker = &picker{kind: "model", items: []choice{{id: "text", label: "text"}}}
	a.handle(tui.Key{Code: "enter"})
	if a.picker == nil || a.picker.kind != "effort" || len(a.picker.items) != 3 || a.picker.items[0].id != "" || a.picker.items[1].id != "swarm" || a.picker.items[2].id != "persistent" {
		t.Fatal("model with no reasoning could not be selected")
	}
}

func TestClipboardOnlyAttachesImageData(t *testing.T) {
	a := testApp(t)
	path := writeTestImage(t, a)
	paste := func(content clipboard.Content) {
		a.editor.insertPending("")
		result := attachmentResult{owner: a.conv.Session.ID()}
		result.paste(t.Context(), a.host.Config.Home, a.host.Config.Images, content)
		a.acceptAttachments(result)
	}
	a.editor.replace("existing ")
	paste(clipboard.Content{Text: path})
	if a.editor.text != "existing "+path || len(a.editor.images) != 0 || len(a.view.history) != 0 {
		t.Fatal("clipboard path changed the draft", a.editor.text)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	paste(clipboard.Content{Image: data})
	if a.editor.text != "existing "+path+"[Image #1]" || len(a.attachments) != 1 || a.attachments[0].Filename != "clipboard.png" {
		t.Fatal("clipboard image not attached", a.editor.text, a.attachments)
	}
}

func TestLateImageSubmissionKeepsTheNextComposerDraft(t *testing.T) {
	a := testApp(t)
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 4, 3))); err != nil {
		t.Fatal(err)
	}
	image, err := session.SaveAttachment(a.host.Config.Home, session.Attachment{Filename: "late.png", MediaType: "image/png"}, data.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	run, err := a.conv.Start(t.Context(), prompt.Execute, "initial")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	a.run = run
	a.stopRun = func() {}
	a.setDraft("late [Image #1]", []session.Attachment{image})
	a.handle(tui.Key{Code: "enter"})
	next := image
	next.Filename = "unsent.png"
	a.setDraft("unsent [Image #1] text", []session.Attachment{next})
	a.onRunEvent(runEvent{done: true})
	if a.run == nil || a.run == run {
		t.Fatal("late image did not start a new turn")
	}
	if _, err := a.run.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	turn, err := a.conv.Store.ReadTurn(1)
	if err != nil || turn.Prompt != "late [Image #1]" || len(turn.Attachments) != 1 || turn.Attachments[0].Filename != "late.png" {
		t.Fatal("late turn consumed a different draft", turn, err)
	}
	if a.editor.text != "unsent [Image #1] text" || len(a.attachments) != 1 || a.attachments[0].Filename != "unsent.png" {
		t.Fatal("unsubmitted draft was lost", a.editor.text, a.attachments)
	}
}

func TestApprovingPlanKeepsComposerDraftAndAttachments(t *testing.T) {
	a := testApp(t)
	a.setPlanMode(true)
	a.submit("Prepare the approach.\n\n<proposed_plan>\n# Verify the result\n</proposed_plan>")
	finishGoalViewTurn(t, a)
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	attachment, err := session.SaveAttachment(a.host.Config.Home, session.Attachment{Filename: "draft.png", MediaType: "image/png"}, data.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	const draft = "Unsubmitted draft [Image #1]"
	a.setDraft(draft, []session.Attachment{attachment})
	if a.picker == nil {
		t.Fatal("proposal picker was not shown")
	}
	a.selectPlanAction("implement", a.picker.preview)
	if a.run == nil {
		t.Fatal("plan execution did not start")
	}
	a.interrupt()
	finishGoalViewTurn(t, a)
	if a.editor.text != draft || len(a.attachments) != 1 || a.attachments[0] != attachment {
		t.Fatalf("approval changed the composer draft: %q, %+v", a.editor.text, a.attachments)
	}
}
