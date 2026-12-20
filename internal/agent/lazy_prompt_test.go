package agent

import (
	"context"
	"strings"
	"testing"

	"clara/internal/blob"
	"clara/internal/testutil/sharefixture"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestCloudInputSnapshotsSurviveRestart(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	skills := s.Blobs.Scope(blob.Space)
	if err := skills.Mkdir(ctx, "one", "/writing", 0755, false); err != nil {
		t.Fatal(err)
	}
	change := func(revision string) {
		t.Helper()
		writeTestMemory(t, s, "memory-"+revision)
		if err := s.Blobs.Scope(blob.Instructions).Write(ctx, "one", blob.InstructionsPath, []byte("rules-"+revision), 0600, true, true); err != nil {
			t.Fatal(err)
		}
		folder, err := skills.Stat(ctx, "one", "/writing")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Blobs.CreateSkill(ctx, "one", folder.ID, "skill-"+revision, []byte("---\ntype: skill\n---\ndraft")); err != nil {
			t.Fatal(err)
		}
	}
	change("initial")
	submitTest(t, s, chat.ID, "initial request", "steer")
	j := nextJob(t, s, chat.ID)
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	change("updated")
	submitTest(t, s, chat.ID, "steering request", "steer")
	if _, err = s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	change("unseen")
	capture := &capturedPromptModel{}
	s.Model = capture
	if err := s.run(ctx, j); err != nil {
		t.Fatal(err)
	}
	if len(capture.calls) != 1 {
		t.Fatalf("requests = %d", len(capture.calls))
	}
	first := capture.calls[0]
	body := promptLayerText(first, model.MessageRoleUser)
	before, after, ok := strings.Cut(body, "initial request")
	if !ok || strings.Contains(before, "updated") || strings.Contains(body, "unseen") {
		t.Fatal("recovery projected the wrong input revision")
	}
	requirePromptText(t, before, "rules-initial", "skill-initial")
	requirePromptText(t, after, "rules-updated", "skill-updated")
	requireMemoryImmediatelyBefore(t, first, "memory-initial", "initial request")
	requireMemoryImmediatelyBefore(t, first, "memory-updated", "steering request")
	submitTest(t, s, chat.ID, "next input", "steer")
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	last := capture.calls[1]
	requireStableRequestPrefix(t, first, last)
	requirePromptText(t, promptLayerText(last, model.MessageRoleUser), "rules-unseen", "skill-unseen")
	requireMemoryImmediatelyBefore(t, last, "memory-unseen", "next input")
}

func TestCloudSharedCatalogReusesPositionUntilRevoked(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	skills := s.Blobs.Scope(blob.Space)
	if err := skills.Mkdir(ctx, "two", "/writing", 0755, false); err != nil {
		t.Fatal(err)
	}
	folder, err := skills.Stat(ctx, "two", "/writing")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Blobs.CreateSkill(ctx, "two", folder.ID, "shared-marker", []byte("---\ntype: skill\n---\ntext")); err != nil {
		t.Fatal(err)
	}
	pack, err := skills.Stat(ctx, "two", "/writing")
	if err != nil {
		t.Fatal(err)
	}
	sharefixture.Join(t, ctx, s.Blobs, "two", "one", blob.ShareTarget{EntryID: pack.ID}, blob.ShareViewer)
	capture := &capturedPromptModel{}
	s.Model = capture
	input := func(text string) model.Call {
		t.Helper()
		submitTest(t, s, chat.ID, text, "steer")
		if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
			t.Fatal(err)
		}
		return capture.calls[len(capture.calls)-1]
	}
	first := input("read catalog")
	second := input("check again")
	requireStableRequestPrefix(t, first, second)
	user := promptLayerText(second, model.MessageRoleUser)
	if strings.Count(user, "shared-marker/SKILL.md") != 1 || strings.Index(user, "shared-marker/SKILL.md") > strings.Index(user, "read catalog") {
		t.Fatal("shared catalog moved or repeated")
	}
	working, err := workingContext(ctx, s.DB.Client, chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(working.PromptWindow), "shared-marker") {
		t.Fatal("shared catalog persisted in prompt window")
	}
	if err := s.Blobs.RemoveMember(ctx, "two", pack.ID, "one"); err != nil {
		t.Fatal(err)
	}
	last := input("read authorized packs")
	if strings.Contains(promptLayerText(last, model.MessageRoleUser), "shared-marker") {
		t.Fatal("replayed a revoked catalog")
	}
}

func TestPrivateImageRedactionKeepsMemoryAnchors(t *testing.T) {
	history := []model.Message{model.NewUserMessage("first"), model.NewUserMessage("second"),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ReasoningPart{Text: "private trace"}, model.TextPart{Text: "done"}}}}
	p := requestPrompt{memory: []memoryChange{{At: 1, Digest: "revision", Text: "account data"}}}
	_, w, err := p.prepareWindow(history, prompt.Window{})
	if err != nil {
		t.Fatal(err)
	}
	p.memory = nil
	p.privateImage = true
	prepared, err := p.prepare(t.Context(), Demo{}, history, w, false)
	if err != nil {
		t.Fatal(err)
	}
	text := promptHistoryJSON(t, prepared.Messages)
	if strings.Contains(text, "private trace") || strings.Count(text, "account data") != 1 || strings.Index(text, "account data") < strings.Index(text, "first") {
		t.Fatal("private image projection changed memory placement or retained reasoning")
	}
	next, err := prompt.LoadWindow(prepared.ContextState)
	if err != nil || !next.Matches(history) || memoryFromWindow(next).Digest != "revision" {
		t.Fatalf("redaction invalidated the prompt window: %v", err)
	}
}

func TestCloudToolFoldKeepsInputRevisions(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	capture := &capturedPromptModel{reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		if step == 2 {
			return calendarFixtureCall("fold_context", "{}"), nil
		}
		return residentTextStream("done"), nil
	}}
	s.Model = capture
	for _, rev := range []string{"previous", "current"} {
		writeTestMemory(t, s, "memory-"+rev)
		submitTest(t, s, chat.ID, "input-"+rev, "steer")
		if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
			t.Fatal(err)
		}
	}
	if len(capture.calls) != 3 {
		t.Fatalf("model calls = %d", len(capture.calls))
	}
	last := capture.calls[2]
	before, after, folded := strings.Cut(promptLayerText(last, model.MessageRoleUser), foldNotice)
	if !folded || strings.Contains(before, "memory-current") || strings.Contains(after, "input-previous") {
		t.Fatal("fold moved input-specific context before the handoff")
	}
	requireMemoryImmediatelyBefore(t, last, "memory-current", "input-current")
}

func TestCloudTruncatedApprovalRestoresFullPlan(t *testing.T) {
	const plan = "First step\nSecond step"
	p := requestPrompt{
		conversation: "chat", approvedID: "proposal",
		fragments: []prompt.Fragment{requestContext("approved_plan", "agent runtime", "", plan)},
	}
	key, _ := approvalMessageKeys(p.conversation, p.approvedID)
	header := messageHeader{id: key, channel: "web", event: "user"}
	history := func(text string) []model.Message {
		return []model.Message{model.NewUserMessage(header.prepend(approvedPlanInstruction + text))}
	}
	_, window, err := p.prepareWindow(history(plan), prompt.Window{})
	if err != nil {
		t.Fatal(err)
	}
	if len(window.Snapshot) != 0 {
		t.Fatal("complete approval was injected twice")
	}
	_, compacted, err := p.prepareCompactedWindow(history("First step"), []int{0, 1}, window)
	if err != nil {
		t.Fatal(err)
	}
	if len(compacted.Snapshot) != 1 || compacted.Snapshot[0].Text != plan {
		t.Fatal("approval header suppressed restoration of a truncated plan")
	}
}
