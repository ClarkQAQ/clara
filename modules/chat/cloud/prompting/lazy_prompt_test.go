package prompting_test

import (
	"context"
	"strings"
	"testing"

	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	"clara/internal/selected/chat/cloud/checkpoint"
	runevents "clara/internal/selected/chat/cloud/events"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/prompting"
	"clara/internal/selected/sharing/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/internal/testutil/sharefixture"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestCloudInputSnapshotsSurviveRestart(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	skills := s.Blobs.Scope(blob.Space)
	if err := skills.Mkdir(ctx, "one", "/writing", 0755, false); err != nil {
		t.Fatal(err)
	}
	change := func(revision string) {
		t.Helper()
		agenttest.WriteTestMemory(t, s, "memory-"+revision)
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
	agenttest.SubmitTest(t, s, chat.ID, "initial request", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	change("updated")
	agenttest.SubmitTest(t, s, chat.ID, "steering request", "steer")
	if _, err = s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	change("unseen")
	capture := &agenttest.CapturedPromptModel{}
	s.Model = capture
	if err := s.Execution.Run(ctx, j); err != nil {
		t.Fatal(err)
	}
	if len(capture.Calls) != 1 {
		t.Fatalf("requests = %d", len(capture.Calls))
	}
	first := capture.Calls[0]
	body := agenttest.PromptLayerText(first, model.MessageRoleUser)
	before, after, ok := strings.Cut(body, "initial request")
	if !ok || strings.Contains(before, "updated") || strings.Contains(body, "unseen") {
		t.Fatal("recovery projected the wrong input revision")
	}
	agenttest.RequirePromptText(t, before, "rules-initial", "skill-initial")
	agenttest.RequirePromptText(t, after, "rules-updated", "skill-updated")
	agenttest.RequireMemoryImmediatelyBefore(t, first, "memory-initial", "initial request")
	agenttest.RequireMemoryImmediatelyBefore(t, first, "memory-updated", "steering request")
	agenttest.SubmitTest(t, s, chat.ID, "next input", "steer")
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	last := capture.Calls[1]
	agenttest.RequireStableRequestPrefix(t, first, last)
	agenttest.RequirePromptText(t, agenttest.PromptLayerText(last, model.MessageRoleUser), "rules-unseen", "skill-unseen")
	agenttest.RequireMemoryImmediatelyBefore(t, last, "memory-unseen", "next input")
}

func TestCloudSharedCatalogReusesPositionUntilRevoked(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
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
	sharefixture.Join(t, ctx, s.Blobs, "two", "one", sharing.ShareTarget{EntryID: pack.ID}, blob.ShareViewer)
	capture := &agenttest.CapturedPromptModel{}
	s.Model = capture
	input := func(text string) model.Call {
		t.Helper()
		agenttest.SubmitTest(t, s, chat.ID, text, "steer")
		if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
			t.Fatal(err)
		}
		return capture.Calls[len(capture.Calls)-1]
	}
	first := input("read catalog")
	second := input("check again")
	agenttest.RequireStableRequestPrefix(t, first, second)
	user := agenttest.PromptLayerText(second, model.MessageRoleUser)
	if strings.Count(user, "shared-marker/SKILL.md") != 1 || strings.Index(user, "shared-marker/SKILL.md") > strings.Index(user, "read catalog") {
		t.Fatal("shared catalog moved or repeated")
	}
	working, err := chatlog.WorkingContext(ctx, s.DB.Client, chat.ID)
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
	if strings.Contains(agenttest.PromptLayerText(last, model.MessageRoleUser), "shared-marker") {
		t.Fatal("replayed a revoked catalog")
	}
}

func TestPrivateImageRedactionKeepsMemoryAnchors(t *testing.T) {
	history := []model.Message{model.NewUserMessage("first"), model.NewUserMessage("second"),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ReasoningPart{Text: "private trace"}, model.TextPart{Text: "done"}}}}
	p := prompting.Request{Memory: []checkpoint.MemoryChange{{At: 1, Digest: "revision", Text: "account data"}}}
	_, w, err := p.PrepareWindow(history, prompt.Window{})
	if err != nil {
		t.Fatal(err)
	}
	p.Memory = nil
	p.PrivateImage = true
	prepared, err := p.Prepare(t.Context(), demo.Fixture{}, history, w, false)
	if err != nil {
		t.Fatal(err)
	}
	text := agenttest.PromptHistoryJSON(t, prepared.Messages)
	if strings.Contains(text, "private trace") || strings.Count(text, "account data") != 1 || strings.Index(text, "account data") < strings.Index(text, "first") {
		t.Fatal("private image projection changed memory placement or retained reasoning")
	}
	next, err := prompt.LoadWindow(prepared.ContextState)
	if err != nil || !next.Matches(history) || prompting.MemoryFromWindow(next).Digest != "revision" {
		t.Fatalf("redaction invalidated the prompt window: %v", err)
	}
}

func TestCloudToolFoldKeepsInputRevisions(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	capture := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		if step == 2 {
			return agenttest.CalendarFixtureCall("clara__context__fold", "{}"), nil
		}
		return agenttest.ResidentTextStream("done"), nil
	}}
	s.Model = capture
	for _, rev := range []string{"previous", "current"} {
		agenttest.WriteTestMemory(t, s, "memory-"+rev)
		agenttest.SubmitTest(t, s, chat.ID, "input-"+rev, "steer")
		if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
			t.Fatal(err)
		}
	}
	if len(capture.Calls) != 3 {
		t.Fatalf("model calls = %d", len(capture.Calls))
	}
	last := capture.Calls[2]
	before, after, folded := strings.Cut(agenttest.PromptLayerText(last, model.MessageRoleUser), runevents.FoldNotice)
	if !folded || strings.Contains(before, "memory-current") || strings.Contains(after, "input-previous") {
		t.Fatal("fold moved input-specific context before the handoff")
	}
	agenttest.RequireMemoryImmediatelyBefore(t, last, "memory-current", "input-current")
}

func TestCloudTruncatedApprovalRestoresFullPlan(t *testing.T) {
	const plan = "First step\nSecond step"
	p := prompting.Request{
		Conversation: "chat", ApprovedID: "proposal",
		Fragments: []prompt.Fragment{prompting.RequestContext("approved_plan", "agent runtime", "", plan)},
	}
	key := chatlog.ApprovalMessageKey(p.Conversation, p.ApprovedID)
	header := chatlog.MessageHeader{ID: key, Channel: "web", Event: "user"}
	history := func(text string) []model.Message {
		return []model.Message{model.NewUserMessage(header.Prepend(chatlog.ApprovedPlanInstruction + text))}
	}
	_, window, err := p.PrepareWindow(history(plan), prompt.Window{})
	if err != nil {
		t.Fatal(err)
	}
	if len(window.Snapshot) != 0 {
		t.Fatal("complete approval was injected twice")
	}
	_, compacted, err := p.PrepareCompactedWindow(history("First step"), []int{0, 1}, window)
	if err != nil {
		t.Fatal(err)
	}
	if len(compacted.Snapshot) != 1 || compacted.Snapshot[0].Text != plan {
		t.Fatal("approval header suppressed restoration of a truncated plan")
	}
}
