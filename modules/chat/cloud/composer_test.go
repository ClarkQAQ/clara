package conversation_test

import (
	"encoding/base64"
	"fmt"
	"reflect"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/message"
	"clara/internal/apperror"
	"clara/internal/secret"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/execution"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/composer"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/projects"
	"clara/internal/selected/devices/cloud"
	"clara/internal/testutil/desktopfixture"
	"clara/pkg/model"
)

func TestComposerDeviceModelInputs(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	box, err := secret.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	s.Devices, err = device.New(s.DB, box)
	if err != nil {
		t.Fatal(err)
	}
	s.Devices.SetSSHEnabled(true)
	if err := s.Devices.Put(ctx, device.Config{AccountID: "one", Alias: "build", Enabled: true, Address: "127.0.0.1:22", Username: "fixture-user"}); err != nil {
		t.Fatal(err)
	}
	const a, b = "ABCD-1234_abcd", "EFGH-5678_efgh"
	desktopfixture.Connect(t, s.Devices, "one", b)
	desktopfixture.Connect(t, s.Devices, "one", a)
	first, cursor, err := s.Devices.SearchReferences(ctx, "one", "FIXTURE", "", 1)
	if err != nil || len(first) != 1 || first[0].Kind != "desktop" || first[0].ID != a || cursor == "" {
		t.Fatalf("first desktop: %v, %v", first, err)
	}
	second, next, err := s.Devices.SearchReferences(ctx, "one", "fixture", cursor, 1)
	if err != nil || len(second) != 1 || second[0].ID != b || second[0].Name != first[0].Name || next != "" {
		t.Fatalf("second desktop with the same name: %v, %v", second, err)
	}
	desktop := composer.Part{Device: &first[0]}
	ssh := composer.Part{Device: &composer.Device{Kind: "ssh", ID: "build", Name: "build"}}
	content := &composer.Content{Parts: []composer.Part{desktop, {Text: " to "}, ssh, {Text: " and "}, desktop}}
	temp, err := s.Conversations.CreateTemporaryConversation(ctx, "one", "Temporary", "")
	if err != nil {
		t.Fatal(err)
	}
	personal, err := s.Conversations.Create(ctx, "one", "", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, chat := range []*ent.Conversation{temp, personal} {
		sent, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{ComposerContent: content})
		if err != nil {
			t.Fatal(err)
		}
		rows, err := execution.PendingRunInputs(ctx, s.DB.Client, agenttest.NextJob(t, s, chat.ID), "")
		if err != nil || len(rows) != 1 {
			t.Fatalf("device inputs: %+v, %v", rows, err)
		}
		body := rows[0].Body
		if !strings.HasPrefix(body, "Device fixture to build and Device fixture") || strings.Contains(body, b) ||
			strings.Contains(body, "127.0.0.1") || strings.Contains(body, "fixture-user") {
			t.Fatalf("device input: %q", body)
		}
		for _, target := range []string{"device://" + a + "/", "sftp://build/", "ssh://build/"} {
			if strings.Count(body, target) != 1 {
				t.Fatalf("expected one occurrence of %s in %q", target, body)
			}
		}
		if err := s.Conversations.Stop(ctx, "one", chat.ID, false, sent.TurnID); err != nil {
			t.Fatal(err)
		}
	}
	const renamed = "Design studio"
	if err := s.Devices.RenameDesktop(ctx, "one", a, renamed); err != nil {
		t.Fatal(err)
	}
	found, _, err := s.Devices.SearchReferences(ctx, "one", "studio", "", 3)
	if err != nil || len(found) != 1 || found[0].ID != a || found[0].Name != renamed {
		t.Fatalf("renamed desktop: %v, %v", found, err)
	}
	chat := agenttest.OrdinaryTest(t, s)
	content.Parts = append(content.Parts, composer.Part{Chat: &composer.Chat{ConversationID: personal.ID, Title: personal.Title}})
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{ComposerContent: content}); err != nil {
		t.Fatal(err)
	}
	capture := &agenttest.CapturedPromptModel{}
	s.Model = capture
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(agenttest.RequireDeveloperPrefix(t, capture.Calls[0]), renamed) {
		t.Fatal("desktop name changed the cached instructions")
	}
	agenttest.RequirePromptText(t, agenttest.PromptLayerText(capture.Calls[0], model.MessageRoleUser), renamed, "Device fixture to build", "ssh://build/", "device://"+a+"/", personal.ID)
	if stored := agenttest.Transcript(t, s, chat.ID); !reflect.DeepEqual(stored, []string{"user:" + content.Text(), "assistant:Demo reply: " + content.Text()}) {
		t.Fatalf("device metadata in transcript: %q", stored)
	}
	if err := s.Devices.SetDesktopEnabled(ctx, "one", a, false); err != nil {
		t.Fatal(err)
	}
	if remaining, _, err := s.Devices.SearchReferences(ctx, "one", "fixture", cursor, 1); err != nil || !reflect.DeepEqual(remaining, second) {
		t.Fatalf("first desktop disappeared before loading more: %v, %v", remaining, err)
	}
	if err := s.DB.Session.DeleteOneID("session-" + b).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	offline := composer.Device{Kind: "desktop", ID: "offline", Name: "Offline computer"}
	if err := s.DB.Session.Create().SetID("session-offline").SetAccountID("one").SetDesktop(true).SetClientID(offline.ID).SetDeviceName(offline.Name).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.DesktopDevice.Create().SetAccountID("one").SetDeviceID(offline.ID).SetName(offline.Name).SetLastSeenAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if devices, _, err := s.Devices.SearchReferences(ctx, "one", "", "", 3); err != nil || len(devices) != 1 || devices[0].Kind != "ssh" {
		t.Fatalf("unavailable desktops visible: %v, %v", devices, err)
	}
	for _, d := range []composer.Device{first[0], second[0], offline} {
		_, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{ComposerContent: &composer.Content{Parts: []composer.Part{{Device: &d}}}})
		if detail, ok := apperror.Details(err); !ok || detail.Reason != "device_reference_unavailable" || detail.Params["name"] != d.Name {
			t.Fatalf("unavailable desktop %s: %v", d.ID, err)
		}
	}
}

func TestComposerChatModelInputs(t *testing.T) {
	ctx := t.Context()
	s, _, page := agenttest.TestKnowledge(t, "manual")
	source := agenttest.OrdinaryTest(t, s)
	if err := s.DB.Message.Create().SetKey("original").SetConversationID(source.ID).SetRole("user").SetTurnID("").
		SetBody("read-on-demand-only").SetCreatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	archived := true
	if _, err := s.Conversations.Update(ctx, "one", source.ID, nil, &archived, nil, true); err != nil {
		t.Fatal(err)
	}
	resident, err := s.Conversations.Create(ctx, "one", "", true)
	if err != nil {
		t.Fatal(err)
	}
	project := agenttest.TestProject(t, s, "chat-refs")
	inside, err := s.Conversations.CreateInProject(ctx, "one", "Project", false, project.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	sidebar, err := s.Conversations.CreateInProject(ctx, "one", "Page", false, "", "", agenttest.TestPageChatMeta(page.ID))
	if err != nil {
		t.Fatal(err)
	}
	part := composer.Part{Chat: &composer.Chat{ConversationID: source.ID, Title: "Selected title"}}
	content := &composer.Content{Parts: []composer.Part{part, {Text: " and "}, part}}
	for _, target := range []*ent.Conversation{resident, inside, sidebar} {
		result, err := s.Conversations.Submit(ctx, "one", target.ID, chats.SubmitInput{ComposerContent: content})
		if err != nil {
			t.Fatal(err)
		}
		root := ""
		if target == inside {
			root = "/project-" + project.ID
		}
		rows, err := execution.PendingRunInputs(ctx, s.DB.Client, agenttest.NextJob(t, s, target.ID), root)
		if err != nil || len(rows) != 1 {
			t.Fatalf("pending inputs for %q: %+v, %v", target.Title, rows, err)
		}
		body := rows[0].Body
		if !strings.HasPrefix(body, content.Text()) || strings.Count(body, source.ID) != 1 ||
			!strings.Contains(body, "clara__context__list") || !strings.Contains(body, `"title":"Selected title"`) ||
			!strings.Contains(body, `"owner_id":"`+source.ID+`"`) || strings.Contains(body, "read-on-demand-only") {
			t.Fatalf("references in %q: %q", target.Title, body)
		}
		if err := s.Conversations.Stop(ctx, "one", target.ID, false, result.TurnID); err != nil {
			t.Fatal(err)
		}
	}

	chat := agenttest.OrdinaryTest(t, s)
	content.Parts = append(content.Parts, composer.Part{Chat: &composer.Chat{ConversationID: resident.ID, Title: resident.Title}})
	first, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{ComposerContent: content})
	if err != nil {
		t.Fatal(err)
	}
	capture := &agenttest.CapturedPromptModel{}
	s.Model = capture
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	prompt := agenttest.PromptLayerText(capture.Calls[0], model.MessageRoleUser)
	if strings.Count(prompt, source.ID) != 1 || strings.Count(prompt, resident.ID) != 1 ||
		strings.Index(prompt, source.ID) >= strings.Index(prompt, resident.ID) || strings.Contains(prompt, "read-on-demand-only") {
		t.Fatalf("model received incorrect references: %q", prompt)
	}
	if stored := agenttest.Transcript(t, s, chat.ID); !reflect.DeepEqual(stored, []string{"user:" + content.Text(), "assistant:Demo reply: " + content.Text()}) {
		t.Fatalf("lookup instructions in transcript: %q", stored)
	}
	if _, err := s.Projects.MoveConversation(ctx, "one", chat.ID, project.ID, nil, projects.SidebarOrder{}); err != nil {
		t.Fatal(err)
	}
	rebuilt, err := chatlog.WorkingContext(ctx, s.DB.Client, chat.ID)
	if err != nil || strings.Count(string(rebuilt.History), source.ID) != 1 || strings.Count(string(rebuilt.History), resident.ID) != 1 {
		t.Fatalf("project context rebuild lost chat references: %v, %v", rebuilt, err)
	}
	branch, err := s.Conversations.Branch(ctx, "one", chat.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	retry, err := s.Conversations.Regenerate(ctx, "one", branch.ID, "", chatlog.BranchMessageKey(branch.ID, chatlog.AnswerMessageKey(first.TurnID)), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := execution.PendingRunInputs(ctx, s.DB.Client, agenttest.NextJob(t, s, branch.ID), "")
	if err != nil || len(rows) != 1 || strings.Count(rows[0].Body, source.ID) != 1 {
		t.Fatalf("branch retry: %+v, %v", rows, err)
	}
	if err := s.Conversations.Stop(ctx, "one", branch.ID, false, retry); err != nil {
		t.Fatal(err)
	}
	queued := agenttest.QueueTest(t, s, branch.ID).Messages
	if len(queued) != 1 || queued[0].Draft != content.Text() || queued[0].Text != content.Text() || !reflect.DeepEqual(queued[0].ComposerContent, content) {
		t.Fatalf("stopped queue lost references: %+v", queued)
	}
}

func TestComposerReferenceDeduplicatesWithoutCountLimit(t *testing.T) {
	s, _, page := agenttest.TestKnowledge(t, "instructions")
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	skill := composer.Part{Skill: &composer.Skill{Name: "Review", Path: "/mnt/one/review/SKILL.md"}}
	wiki := composer.Part{Wiki: &composer.Wiki{Title: page.Title, PageID: page.ID}}
	var content composer.Content
	for range 101 {
		content.Parts = append(content.Parts, skill, wiki)
	}
	first := agenttest.SubmitTest(t, s, chat.ID, "previous", "steer")
	result, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Mode: "queue", ComposerContent: &content})
	if err != nil {
		t.Fatal(err)
	}
	queue := agenttest.QueueTest(t, s, chat.ID)
	if len(queue.Messages) != 1 || len(queue.Messages[0].Skills) != 1 || len(queue.Messages[0].KnowledgeReferences) != 1 {
		t.Fatalf("resource list: %+v", queue.Messages)
	}
	for range 2 {
		withdrawn, err := s.Conversations.ChangeQueue(ctx, "one", chat.ID, result.MessageID, "withdraw", queue.Version, "withdraw-once")
		if err != nil || withdrawn.Withdrawn == nil || !reflect.DeepEqual(withdrawn.Withdrawn.ComposerContent, &content) {
			t.Fatalf("withdraw: %+v, %v", withdrawn.Withdrawn, err)
		}
	}
	var distinct composer.Content
	for i := range 101 {
		distinct.Parts = append(distinct.Parts, composer.Part{Skill: &composer.Skill{Name: "Review", Path: fmt.Sprintf("/pack/%d/SKILL.md", i)}})
	}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{ComposerContent: &distinct, Mode: "queue"}); err != nil {
		t.Fatalf("101 distinct skills: %v", err)
	}
	pending := agenttest.QueueTest(t, s, chat.ID)
	if len(pending.Messages) != 1 || len(pending.Messages[0].Skills) != 101 {
		t.Fatal("distinct skills were not preserved")
	}
	if _, err := s.Conversations.ChangeQueue(ctx, "one", chat.ID, pending.Messages[0].ID, "remove", pending.Version); err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.Stop(ctx, "one", chat.ID, false, first.TurnID); err != nil {
		t.Fatal(err)
	}
	unauthorized := &composer.Content{Parts: []composer.Part{{Wiki: &composer.Wiki{PageID: "unknown", Title: "Page"}}}}
	if _, err := s.Conversations.Regenerate(ctx, "one", chat.ID, first.TurnID, "", nil, &chats.TurnInputEdit{MessageID: first.MessageID, ComposerContent: unauthorized}); err == nil {
		t.Fatal("accepted an inaccessible Wiki source on edit")
	}
}

func TestInlineComposerModelAndBranch(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	one := composer.Part{Skill: &composer.Skill{Name: "Review", Path: "/mnt/one/review/SKILL.md", Description: "First"}}
	two := composer.Part{Skill: &composer.Skill{Name: "Review", Path: "/shared/other/review/SKILL.md", EntryID: "other"}}
	content := &composer.Content{Parts: []composer.Part{{Text: "Before "}, two, {Text: " and "}, one, two, {Text: " after"}}}
	first, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{ComposerContent: content})
	if err != nil {
		t.Fatal(err)
	}
	capture := &agenttest.CapturedPromptModel{}
	s.Model = capture
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	prompt := agenttest.PromptLayerText(capture.Calls[0], model.MessageRoleUser)
	if strings.Count(prompt, one.Skill.Path) != 1 || strings.Count(prompt, two.Skill.Path) != 1 ||
		strings.Index(prompt, two.Skill.Path) > strings.Index(prompt, one.Skill.Path) || !strings.Contains(prompt, content.Text()) {
		t.Fatalf("model instructions and draft: %q", prompt)
	}
	branch, err := s.Conversations.Branch(ctx, "one", chat.ID, "branch", "")
	if err != nil {
		t.Fatal(err)
	}
	copied, err := s.DB.Message.Query().Where(message.KeyEQ(chatlog.BranchMessageKey(branch.ID, first.MessageID))).Only(ctx)
	if err != nil || !reflect.DeepEqual(copied.ComposerContent, content) {
		t.Fatalf("branch lost inline content: %v, %v", copied, err)
	}
	if body, err := chats.HistoryMessageBody(ctx, s.DB.Client, copied, "/project"); err != nil || body != content.Text() {
		t.Fatalf("project history: %q, %v", body, err)
	}
	branchedTurn, err := s.Conversations.Regenerate(ctx, "one", branch.ID, "", chatlog.BranchMessageKey(branch.ID, chatlog.AnswerMessageKey(first.TurnID)), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.Stop(ctx, "one", branch.ID, false, branchedTurn); err != nil {
		t.Fatal(err)
	}
	queue := agenttest.QueueTest(t, s, branch.ID)
	if len(queue.Messages) != 1 || queue.Messages[0].Draft != content.Text() || len(queue.Messages[0].Skills) != 2 ||
		!reflect.DeepEqual(queue.Messages[0].ComposerContent, content) {
		t.Fatalf("stopped branch retry lost the editable draft: %+v", queue)
	}
	if err := s.DB.Event.Create().SetConversationID(chat.ID).SetTurnID(first.TurnID).SetKind(checkpoint.ToolBoundaryEvent).SetBody("").SetCreatedAt(host.Now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	edited := &composer.Content{Parts: []composer.Part{one, {Text: " revised"}}}
	turn, err := s.Conversations.Regenerate(ctx, "one", chat.ID, first.TurnID, "", nil, &chats.TurnInputEdit{MessageID: first.MessageID, ComposerContent: edited})
	if err != nil {
		t.Fatal(err)
	}
	correction, err := s.DB.Message.Query().Where(message.TurnIDEQ(turn), message.RoleEQ("user")).Only(ctx)
	if err != nil || correction.ReplyTo != first.MessageID || !reflect.DeepEqual(correction.ComposerContent, edited) ||
		strings.Contains(correction.Body, two.Skill.Path) || !strings.Contains(correction.Body, one.Skill.Path) {
		t.Fatalf("correction did not use the revised references: %v, %v", correction, err)
	}
	pending, err := execution.PendingRunInputs(ctx, s.DB.Client, agenttest.NextJob(t, s, chat.ID), "")
	if err != nil || len(pending) != 1 || pending[0].QuotedBody != content.Text() {
		t.Fatalf("the earlier request should be quoted without skill instructions: %+v, %v", pending, err)
	}
}
