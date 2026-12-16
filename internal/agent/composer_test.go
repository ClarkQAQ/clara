package agent

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"clara/internal/composer"
	"clara/internal/db/ent"
	"clara/internal/db/ent/message"
	"clara/pkg/model"
)

func TestComposerChatModelInputs(t *testing.T) {
	ctx := t.Context()
	s, space, page := testKnowledge(t, "manual")
	source := ordinaryTest(t, s)
	if err := s.DB.Message.Create().SetKey("original").SetConversationID(source.ID).SetRole("user").SetTurnID("").
		SetBody("read-on-demand-only").SetCreatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	archived := true
	if _, err := s.Update(ctx, "one", source.ID, nil, &archived, nil, true); err != nil {
		t.Fatal(err)
	}
	resident, err := s.Create(ctx, "one", "", true)
	if err != nil {
		t.Fatal(err)
	}
	project := testProject(t, s, "chat-refs")
	inside, err := s.CreateInProject(ctx, "one", "Project", false, project.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	sidebar, err := s.GetOrCreatePageConversation(ctx, "one", space.ID, page.ID)
	if err != nil {
		t.Fatal(err)
	}
	part := composer.Part{Chat: &composer.Chat{ConversationID: source.ID, Title: "Selected title"}}
	content := &composer.Content{Parts: []composer.Part{part, {Text: " and "}, part}}
	for _, target := range []*ent.Conversation{resident, inside, sidebar} {
		result, err := s.Submit(ctx, "one", target.ID, SubmitInput{ComposerContent: content})
		if err != nil {
			t.Fatal(err)
		}
		root := ""
		if target == inside {
			root = "/project-" + project.ID
		}
		rows, err := pendingRunInputs(ctx, s.DB.Client, nextJob(t, s, target.ID), root)
		if err != nil || len(rows) != 1 {
			t.Fatalf("pending inputs for %q: %+v, %v", target.Title, rows, err)
		}
		body := rows[0].Body
		if !strings.HasPrefix(body, content.Text()) || strings.Count(body, source.ID) != 1 ||
			!strings.Contains(body, "message_search") || !strings.Contains(body, `"title":"Selected title"`) ||
			!strings.Contains(body, `"owner_id":"`+source.ID+`"`) || strings.Contains(body, "read-on-demand-only") {
			t.Fatalf("references in %q: %q", target.Title, body)
		}
		if err := s.Stop(ctx, "one", target.ID, false, result.TurnID); err != nil {
			t.Fatal(err)
		}
	}

	chat := ordinaryTest(t, s)
	content.Parts = append(content.Parts, composer.Part{Chat: &composer.Chat{ConversationID: resident.ID, Title: resident.Title}})
	first, err := s.Submit(ctx, "one", chat.ID, SubmitInput{ComposerContent: content})
	if err != nil {
		t.Fatal(err)
	}
	capture := &capturedPromptModel{}
	s.Model = capture
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	prompt := promptLayerText(capture.calls[0], model.MessageRoleUser)
	if strings.Count(prompt, source.ID) != 1 || strings.Count(prompt, resident.ID) != 1 ||
		strings.Index(prompt, source.ID) >= strings.Index(prompt, resident.ID) || strings.Contains(prompt, "read-on-demand-only") {
		t.Fatalf("model received incorrect references: %q", prompt)
	}
	if stored := transcript(t, s, chat.ID); !reflect.DeepEqual(stored, []string{"user:" + content.Text(), "assistant:Demo reply: " + content.Text()}) {
		t.Fatalf("lookup instructions in transcript: %q", stored)
	}
	if _, err := s.MoveProjectConversation(ctx, "one", chat.ID, project.ID, nil, SidebarOrder{}); err != nil {
		t.Fatal(err)
	}
	rebuilt, err := workingContext(ctx, s.DB.Client, chat.ID)
	if err != nil || strings.Count(string(rebuilt.History), source.ID) != 1 || strings.Count(string(rebuilt.History), resident.ID) != 1 {
		t.Fatalf("project context rebuild lost chat references: %v, %v", rebuilt, err)
	}
	branch, err := s.Branch(ctx, "one", chat.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	retry, err := s.Regenerate(ctx, "one", branch.ID, "", branchMessageKey(branch.ID, answerMessageKey(first.TurnID)), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := pendingRunInputs(ctx, s.DB.Client, nextJob(t, s, branch.ID), "")
	if err != nil || len(rows) != 1 || strings.Count(rows[0].Body, source.ID) != 1 {
		t.Fatalf("branch retry: %+v, %v", rows, err)
	}
	if err := s.Stop(ctx, "one", branch.ID, false, retry); err != nil {
		t.Fatal(err)
	}
	queued := queueTest(t, s, branch.ID).Messages
	if len(queued) != 1 || queued[0].Draft != content.Text() || queued[0].Text != content.Text() || !reflect.DeepEqual(queued[0].ComposerContent, content) {
		t.Fatalf("stopped queue lost references: %+v", queued)
	}
}

func TestComposerReferenceLimitsCountDistinctSources(t *testing.T) {
	s, space, page := testKnowledge(t, "instructions")
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	skill := composer.Part{Skill: &composer.Skill{Name: "Review", Path: "/mnt/skill-packs/one/review/SKILL.md"}}
	wiki := composer.Part{Wiki: &composer.Wiki{Title: page.Title, SpaceID: space.ID, PageID: page.ID}}
	var content composer.Content
	for range 101 {
		content.Parts = append(content.Parts, skill, wiki)
	}
	first := submitTest(t, s, chat.ID, "previous", "steer")
	result, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Mode: "queue", ComposerContent: &content})
	if err != nil {
		t.Fatal(err)
	}
	queue := queueTest(t, s, chat.ID)
	if len(queue.Messages) != 1 || len(queue.Messages[0].Skills) != 1 || len(queue.Messages[0].KnowledgeReferences) != 1 {
		t.Fatalf("resource list: %+v", queue.Messages)
	}
	for range 2 {
		withdrawn, err := s.ChangeQueue(ctx, "one", chat.ID, result.MessageID, "withdraw", queue.Version, "withdraw-once")
		if err != nil || withdrawn.Withdrawn == nil || !reflect.DeepEqual(withdrawn.Withdrawn.ComposerContent, &content) {
			t.Fatalf("withdraw: %+v, %v", withdrawn.Withdrawn, err)
		}
	}
	var tooMany composer.Content
	for i := range 101 {
		tooMany.Parts = append(tooMany.Parts, composer.Part{Skill: &composer.Skill{Name: "Review", Path: fmt.Sprintf("/pack/%d/SKILL.md", i)}})
	}
	if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{ComposerContent: &tooMany}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("101 distinct skills: %v", err)
	}
	if err := s.Stop(ctx, "one", chat.ID, false, first.TurnID); err != nil {
		t.Fatal(err)
	}
	unauthorized := &composer.Content{Parts: []composer.Part{{Wiki: &composer.Wiki{SpaceID: "unknown", Title: "Page"}}}}
	if _, err := s.Regenerate(ctx, "one", chat.ID, first.TurnID, "", nil, &TurnInputEdit{MessageID: first.MessageID, ComposerContent: unauthorized}); err == nil {
		t.Fatal("accepted an inaccessible Wiki source on edit")
	}
}

func TestInlineComposerModelAndBranch(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	one := composer.Part{Skill: &composer.Skill{Name: "Review", Path: "/mnt/skill-packs/one/review/SKILL.md", Description: "First"}}
	two := composer.Part{Skill: &composer.Skill{Name: "Review", Path: "/mnt/shared/other/review/SKILL.md", EntryID: "other"}}
	content := &composer.Content{Parts: []composer.Part{{Text: "Before "}, two, {Text: " and "}, one, two, {Text: " after"}}}
	first, err := s.Submit(ctx, "one", chat.ID, SubmitInput{ComposerContent: content})
	if err != nil {
		t.Fatal(err)
	}
	capture := &capturedPromptModel{}
	s.Model = capture
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	prompt := promptLayerText(capture.calls[0], model.MessageRoleUser)
	if strings.Count(prompt, one.Skill.Path) != 1 || strings.Count(prompt, two.Skill.Path) != 1 ||
		strings.Index(prompt, two.Skill.Path) > strings.Index(prompt, one.Skill.Path) || !strings.Contains(prompt, content.Text()) {
		t.Fatalf("model instructions and draft: %q", prompt)
	}
	branch, err := s.Branch(ctx, "one", chat.ID, "branch", "")
	if err != nil {
		t.Fatal(err)
	}
	copied, err := s.DB.Message.Query().Where(message.KeyEQ(branchMessageKey(branch.ID, first.MessageID))).Only(ctx)
	if err != nil || !reflect.DeepEqual(copied.ComposerContent, content) {
		t.Fatalf("branch lost inline content: %v, %v", copied, err)
	}
	if body, err := historyMessageBody(ctx, s.DB.Client, copied, "/project"); err != nil || body != content.Text() {
		t.Fatalf("project history: %q, %v", body, err)
	}
	branchedTurn, err := s.Regenerate(ctx, "one", branch.ID, "", branchMessageKey(branch.ID, answerMessageKey(first.TurnID)), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Stop(ctx, "one", branch.ID, false, branchedTurn); err != nil {
		t.Fatal(err)
	}
	queue := queueTest(t, s, branch.ID)
	if len(queue.Messages) != 1 || queue.Messages[0].Draft != content.Text() || len(queue.Messages[0].Skills) != 2 ||
		!reflect.DeepEqual(queue.Messages[0].ComposerContent, content) {
		t.Fatalf("stopped branch retry lost the editable draft: %+v", queue)
	}
	if err := s.DB.Event.Create().SetConversationID(chat.ID).SetTurnID(first.TurnID).SetKind(ToolBoundaryEvent).SetBody("").SetCreatedAt(now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	edited := &composer.Content{Parts: []composer.Part{one, {Text: " revised"}}}
	turn, err := s.Regenerate(ctx, "one", chat.ID, first.TurnID, "", nil, &TurnInputEdit{MessageID: first.MessageID, ComposerContent: edited})
	if err != nil {
		t.Fatal(err)
	}
	correction, err := s.DB.Message.Query().Where(message.TurnIDEQ(turn), message.RoleEQ("user")).Only(ctx)
	if err != nil || correction.ReplyTo != first.MessageID || !reflect.DeepEqual(correction.ComposerContent, edited) ||
		strings.Contains(correction.Body, two.Skill.Path) || !strings.Contains(correction.Body, one.Skill.Path) {
		t.Fatalf("correction did not use the revised references: %v, %v", correction, err)
	}
	pending, err := pendingRunInputs(ctx, s.DB.Client, nextJob(t, s, chat.ID), "")
	if err != nil || len(pending) != 1 || pending[0].QuotedBody != content.Text() {
		t.Fatalf("the earlier request should be quoted without skill instructions: %+v, %v", pending, err)
	}
}
