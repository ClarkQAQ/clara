package conversation_test

import (
	"errors"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/agentcontext"
	"clara/ent/cloud/contextoperation"
	"clara/ent/cloud/event"
	"clara/ent/cloud/residentevent"
	"clara/ent/cloud/run"
	"clara/ent/cloud/submission"
	"clara/internal/config"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	chatsearch "clara/internal/selected/chat/cloud/search"
	"clara/internal/selected/storage/cloud"
)

func TestClearClaraMessages(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			store := agenttest.OpenAgentFeatureTestStore(t, backend)
			cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}
			checkClearClaraMessages(t, agenttest.TestServiceWithDatabase(t, store, cfg))
		})
	}
}

func checkClearClaraMessages(t *testing.T, s *agent.Service) {
	t.Helper()
	ctx := t.Context()
	chat, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	const inputFile = "/notes.txt"
	space := s.Blobs.Scope(blob.Space)
	if err := space.Write(ctx, "one", inputFile, []byte("attachment contents"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	input := chats.SubmitInput{Text: "old conversation needle", RequestID: "web-input", Paths: []string{inputFile}}
	web, err := s.Conversations.Submit(ctx, "one", chat.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.ControlClara(ctx, "one", chat.ID, "clear_messages"); !errors.Is(err, host.ErrBusy) {
		t.Fatalf("clearing a queued run = %v, want ErrBusy", err)
	}
	const binding = "clear-binding"
	credential := []byte{1}
	if err := s.DB.ChannelBinding.Create().SetID(binding).SetAccountID("one").SetPlatform("telegram").SetPeer("peer").
		SetCredential(credential).SetCredentialHash(binding).SetEnabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	sendChannel := func(request string) (string, error) {
		return s.Conversations.SendChannel(ctx, "one", chat.ID, "old channel input", request, binding, "reply-key", credential, nil, nil, nil)
	}
	if _, err := sendChannel("channel-input"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Enqueue(ctx, "one", chat.ID, "automation", "automation input", "automation-input"); err != nil {
		t.Fatal(err)
	}
	j := agenttest.NextJob(t, s, chat.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	row, err := chatlog.ReplyMessage(ctx, s.DB.Client, chat.ID, web.MessageID)
	if err != nil {
		t.Fatal(err)
	}
	files, err := chatlog.MessageBatchFiles(ctx, s.DB.Client, chat.ID, row)
	if err != nil || len(files[web.MessageID]) != 1 {
		t.Fatalf("captured files = %v, %v", files, err)
	}
	file := files[web.MessageID][0].Path
	if _, err := s.Messages.React(ctx, "one", chat.ID, web.MessageID, "👍"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Messages.SendOutput(ctx, "one", chat.ID, j.Turn, "channel-output", chatlog.SendOutput{Channel: binding, Text: "pending output"}); err != nil {
		t.Fatal(err)
	}
	queued, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{
		Text: "withdrawn draft", ReplyTo: web.MessageID, RequestID: "draft-input", Mode: "queue", Paths: []string{inputFile},
	})
	if err != nil {
		t.Fatal(err)
	}
	queuedVersion := agenttest.QueueTest(t, s, chat.ID).Version
	withdrawn, err := s.Conversations.ChangeQueue(ctx, "one", chat.ID, queued.MessageID, "withdraw", queuedVersion, "withdraw-draft")
	if err != nil || withdrawn.Withdrawn == nil || len(withdrawn.Withdrawn.Attachments) != 1 {
		t.Fatalf("withdrawn draft = %v, %v", withdrawn, err)
	}
	draftFile := withdrawn.Withdrawn.Attachments[0].Path
	if err := s.Execution.Finish(ctx, j, state, "completed", ""); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 1, s.DB.ChannelDelivery.Query())
	secondKey := chatlog.InputMessageKey(chat.ID, "channel", "second-channel-input", "", false)
	if err := s.DB.Message.Create().SetKey(secondKey).SetConversationID(chat.ID).SetTurnID(j.Turn).
		SetRole("channel").SetBody("second channel input").SetCreatedAt(host.Now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.ContextOperation.Create().SetKey("old-operation").SetConversationID(chat.ID).SetTurnID(j.Turn).
		SetAction(contextoperation.ActionFold).SetState(contextoperation.StateCompleted).SetAfterMessageSequence(row.ID).SetStartedAt(host.Now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Run.UpdateOneID(j.Turn).SetCheckpoint([]byte(`{"history":["old input"]}`)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.AgentContext.Update().Where(agentcontext.ConversationIDEQ(chat.ID)).SetPromptWindow([]byte("{}")).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	before, err := chatlog.WorkingContext(ctx, s.DB.Client, chat.ID)
	if err != nil || string(before.History) == "[]" {
		t.Fatalf("initial context = %v, %v", before, err)
	}
	queueVersion := agenttest.QueueTest(t, s, chat.ID).Version
	lastEvent, err := s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID)).Order(ent.Desc(event.FieldID)).FirstID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := s.Conversations.ControlClara(ctx, "one", chat.ID, "clear_messages")
	if err != nil || updated.ID != chat.ID || updated.Title != chat.Title || updated.QueueVersion <= queueVersion {
		t.Fatalf("clear result = %v, %v", updated, err)
	}
	if rows := agenttest.Transcript(t, s, chat.ID); len(rows) != 0 {
		t.Fatalf("messages after clear = %v", rows)
	}
	draft, err := s.DB.Submission.Query().Only(ctx)
	if err != nil || draft.Key != queued.MessageID || draft.Status != submission.StatusRemoved || draft.Body != "" ||
		draft.Draft != "" || draft.ReplyTo != "" || string(draft.Attachments) != "[]" {
		t.Fatalf("cleared draft record = %v, %v", draft, err)
	}
	if _, err := s.Conversations.ChangeQueue(ctx, "one", chat.ID, queued.MessageID, "withdraw", queuedVersion, "withdraw-draft"); !errors.Is(err, chats.ErrQueueChanged) {
		t.Fatalf("old withdrawal returned a cleared draft: %v", err)
	}
	agenttest.CountTest(t, 0, s.DB.ChannelDelivery.Query())
	agenttest.CountTest(t, 0, s.DB.ClaraMessageReaction.Query())
	agenttest.CountTest(t, 0, s.DB.ContextOperation.Query())
	agenttest.CountTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("automation"), residentevent.DeliveredEQ(true)))
	marker, err := s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID)).Only(ctx)
	if err != nil || marker.Kind != chats.TimelineClearedEvent || marker.ID <= lastEvent {
		t.Fatalf("clear event = %v, %v", marker, err)
	}
	working, err := chatlog.WorkingContext(ctx, s.DB.Client, chat.ID)
	if err != nil || working.Version != before.Version+1 || string(working.History) != "[]" || len(working.PromptWindow) != 0 {
		t.Fatalf("context after clear = %v, %v", working, err)
	}
	finished, err := s.DB.Run.Get(ctx, j.Turn)
	if err != nil || finished.State != run.StateCompleted || len(finished.Checkpoint) != 0 || updated.ContextFloor != finished.Sequence {
		t.Fatalf("run after clear = %v, %v", finished, err)
	}
	if content, err := s.Workspace.WorkspaceNamespace(j).Read(ctx, file); err != nil || string(content) != "attachment contents" {
		t.Fatalf("attachment after clear = %q, %v", content, err)
	}
	remaining, err := s.Blobs.ChatFileConversations(ctx, "one", blob.ChatFileID(file))
	if err != nil || len(remaining) != 0 {
		t.Fatalf("references after clear = %v, %v", remaining, err)
	}
	if hits, _, err := s.Search.Messages(ctx, "one", chatsearch.ConversationSearch{Query: "old conversation needle"}); err != nil || len(hits) != 0 {
		t.Fatalf("search after clear = %v, %v", hits, err)
	}
	if result, err := s.Conversations.Submit(ctx, "one", chat.ID, input); err != nil || result.MessageID != web.MessageID || result.Status != string(submission.StatusRemoved) {
		t.Fatalf("old web request = %v, %v", result, err)
	}
	for _, request := range []string{"channel-input", "second-channel-input"} {
		if turn, err := sendChannel(request); err != nil || turn != "" {
			t.Fatalf("old channel request = %q, %v", turn, err)
		}
	}
	if rows := agenttest.Transcript(t, s, chat.ID); len(rows) != 0 {
		t.Fatalf("retried messages returned: %v", rows)
	}
	next, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "new context with restored draft attachment", Paths: []string{draftFile}})
	if err != nil {
		t.Fatalf("resend cleared draft attachment: %v", err)
	}
	nextJob := agenttest.NextJob(t, s, chat.ID)
	newState, err := s.Execution.Begin(ctx, nextJob)
	if err != nil || nextJob.Turn != next.TurnID || newState == nil || len(newState.History) != 0 {
		t.Fatalf("next run context = %v, %v", newState, err)
	}
}
