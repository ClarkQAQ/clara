package conversation_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/messagefeedback"
	snapshot "clara/ent/cloud/messagefeedbacksnapshotitem"
	"clara/ent/cloud/run"
	"clara/ent/cloud/submission"
	"clara/internal/config"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	chats "clara/internal/selected/chat/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	chatsearch "clara/internal/selected/chat/cloud/search"
	"clara/pkg/model"
	entsql "entgo.io/ent/dialect/sql"
)

func forEachFeedbackService(t *testing.T, check func(*testing.T, *agent.Service)) {
	t.Helper()
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			store := agenttest.OpenAgentFeatureTestStore(t, backend)
			cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}
			check(t, agenttest.TestServiceWithDatabase(t, store, cfg))
		})
	}
}

func readFeedbackMessage(t *testing.T, item *ent.MessageFeedbackSnapshotItem) chats.FeedbackSnapshotMessage {
	t.Helper()
	var body chats.FeedbackSnapshotMessage
	if err := json.Unmarshal(item.Body, &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func TestMessageFeedbackKeepsFirstSnapshot(t *testing.T) {
	forEachFeedbackService(t, checkMessageFeedbackKeepsFirstSnapshot)
}

func checkMessageFeedbackKeepsFirstSnapshot(t *testing.T, s *agent.Service) {
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	fixtures := []struct {
		key, turn, role, body, attachments, replyTo, quote string
		at                                                 int64
	}{
		{"prompt", "turn", "user", "\u539f\u59cb\u95ee\u9898", "[{\"name\":\"\u8f93\u5165.txt\",\"path\":\"/private\"},\"legacy\"]", "", "\u5f15\u7528", 10},
		{"file", "turn", "attachment", "{\"name\":\"\u7ed3\u679c.txt\",\"path\":\"/private\"}", "[]", "", "", 12},
		{"queued", "another", "user", "\u6392\u961f\u8f93\u5165", "[]", "", "", 12},
		{"steer", "turn", "user", "\u63d2\u8bdd", "[]", "", "", 9},
		{"reply", "turn", "assistant", "\u539f\u59cb\u56de\u590d", "[]", "prompt", "", 13},
		{"future", "another", "assistant", "\u540e\u7eed\u56de\u590d", "[]", "", "", 14},
	}
	for _, fixture := range fixtures {
		if err := s.DB.Message.Create().SetKey(fixture.key).SetConversationID(chat.ID).SetTurnID(fixture.turn).
			SetRole(fixture.role).SetBody(fixture.body).SetCreatedAt(fixture.at).SetAttachments(json.RawMessage(fixture.attachments)).
			SetReplyTo(fixture.replyTo).SetQuestionQuote(fixture.quote).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DB.Submission.Create().SetKey("queued").SetConversationID(chat.ID).SetBody("\u6392\u961f\u8f93\u5165").
		SetMode(submission.ModeQueue).SetStatus(submission.StatusQueued).SetCreatedAt(12).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	call, err := s.DB.Event.Create().SetConversationID(chat.ID).SetTurnID("turn").SetKind("tool.call").SetCreatedAt(11).
		SetBody("{\"name\":\"read\",\"category\":\"read\",\"label\":\"\u8f93\u5165.txt\",\"detail\":\"\u5de5\u5177\u8f93\u5165\",\"clipped\":true}").Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Event.CreateBulk(
		s.DB.Event.Create().SetConversationID(chat.ID).SetTurnID("turn").SetKind("tool.result").SetCreatedAt(12).
			SetBody(fmt.Sprintf("{\"call\":%d,\"status\":\"completed\",\"detail\":\"\u5de5\u5177\u8f93\u51fa\"}", call.ID)),
		s.DB.Event.Create().SetConversationID(chat.ID).SetTurnID("turn").SetKind("tool").SetCreatedAt(14).SetBody("after_target"),
		s.DB.Event.Create().SetConversationID(chat.ID).SetTurnID("another").SetKind("tool").SetCreatedAt(11).SetBody("another_turn"),
	).Exec(ctx); err != nil {
		t.Fatal(err)
	}

	id, err := s.Conversations.SetMessageFeedback(ctx, "one", chat.ID, "reply", chats.FeedbackPositive)
	if err != nil || id <= 0 {
		t.Fatalf("first feedback = %d, %v", id, err)
	}
	first, err := s.DB.MessageFeedback.Get(ctx, id)
	if err != nil || first.AccountID != "one" || first.ConversationID != chat.ID || first.ConversationTitle != chat.Title ||
		first.MessageID == nil || *first.MessageID != "reply" || first.TurnID != nil ||
		first.Feedback != chats.FeedbackPositive || first.CreatedAt <= 0 || first.CreatedAt != first.UpdatedAt {
		t.Fatalf("first record = %+v, %v", first, err)
	}
	itemsByPosition := s.DB.MessageFeedbackSnapshotItem.Query().Where(snapshot.FeedbackIDEQ(id)).Order(snapshot.ByPosition(entsql.OrderDesc()))
	latest, err := itemsByPosition.Clone().Limit(2).All(ctx)
	if err != nil || len(latest) != 2 || latest[0].Position != 5 || latest[0].Kind != "message" || latest[1].Kind != "tool" || latest[1].TurnID != "turn" {
		t.Fatalf("latest snapshot = %+v, %v", latest, err)
	}
	if body := readFeedbackMessage(t, latest[0]); body.Text != "\u539f\u59cb\u56de\u590d" || body.ReplyTo != "prompt" {
		t.Fatalf("reply snapshot = %+v", body)
	}
	older, err := itemsByPosition.Clone().Where(snapshot.PositionLT(latest[1].Position)).Limit(10).All(ctx)
	if err != nil || len(older) != 3 || older[2].CreatedAt != 10 {
		t.Fatalf("older snapshot = %+v, %v", older, err)
	}
	if body := readFeedbackMessage(t, older[0]); body.ID != "steer" {
		t.Fatalf("steering snapshot = %+v", body)
	}
	if body := readFeedbackMessage(t, older[1]); !slices.Equal(body.AttachmentNames, []string{"\u7ed3\u679c.txt"}) || strings.Contains(string(older[1].Body), "/private") {
		t.Fatalf("output attachment snapshot = %s", older[1].Body)
	}
	if body := readFeedbackMessage(t, older[2]); !slices.Equal(body.AttachmentNames, []string{"\u8f93\u5165.txt"}) || body.QuestionQuote != "\u5f15\u7528" || strings.Contains(string(older[2].Body), "/private") {
		t.Fatalf("input attachment snapshot = %s", older[2].Body)
	}
	var tool struct {
		Name, Category, Label, Status, Input, Output string
		InputTruncated                               bool `json:"input_truncated"`
		OutputTruncated                              bool `json:"output_truncated"`
	}
	if err := json.Unmarshal([]byte(latest[1].Body), &tool); err != nil || tool.Name != "read" || tool.Category != "read" ||
		tool.Label != "\u8f93\u5165.txt" || tool.Status != "completed" || tool.Input != "\u5de5\u5177\u8f93\u5165" || tool.Output != "\u5de5\u5177\u8f93\u51fa" ||
		!tool.InputTruncated || tool.OutputTruncated {
		t.Fatalf("tool snapshot = %+v, %v", tool, err)
	}
	if err := s.DB.Message.Update().Where(message.KeyEQ("reply")).SetBody("\u6539\u5199\u540e\u7684\u56de\u590d").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	previous := id
	for _, state := range []int64{chats.FeedbackNegative, chats.FeedbackNone, chats.FeedbackPositive} {
		revision, err := s.Conversations.SetMessageFeedback(ctx, "one", chat.ID, "reply", state)
		if err != nil || revision <= previous {
			t.Fatalf("feedback %d revision = %d, %v", state, revision, err)
		}
		previous = revision
		if again, err := s.Conversations.SetMessageFeedback(ctx, "one", chat.ID, "reply", state); err != nil || again != revision {
			t.Fatalf("duplicate feedback %d = %d, %v", state, again, err)
		}
		current, err := s.DB.Message.Query().Where(message.KeyEQ("reply")).Only(ctx)
		if err != nil || current.Feedback != state || current.FeedbackRevision != revision {
			t.Fatalf("message feedback = %+v, %v", current, err)
		}
		change, err := s.DB.Event.Query().Where(event.IDEQ(revision), event.KindEQ("feedback")).Only(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var event chats.FeedbackEvent
		if err := json.Unmarshal([]byte(change.Body), &event); err != nil || event != (chats.FeedbackEvent{ID: "reply", Feedback: state}) {
			t.Fatalf("feedback event = %+v, %v", event, err)
		}
		entries, err := s.DB.MessageFeedback.Query().Where(messagefeedback.FeedbackEQ(state), messagefeedback.AccountIDEQ("one"),
			messagefeedback.UpdatedAtGTE(first.CreatedAt)).Limit(2).All(ctx)
		if err != nil || len(entries) != 1 || entries[0].ID != id || entries[0].CreatedAt != first.CreatedAt || entries[0].UpdatedAt < first.UpdatedAt {
			t.Fatalf("filtered feedback %d = %+v, %v", state, entries, err)
		}
	}
	unchanged, err := itemsByPosition.Clone().Limit(2).All(ctx)
	if err != nil || len(unchanged) != len(latest) {
		t.Fatalf("snapshot changed = %+v, %v", unchanged, err)
	}
	for i, item := range unchanged {
		previous := latest[i]
		if item.ID != previous.ID || item.Position != previous.Position || string(item.Body) != string(previous.Body) {
			t.Fatalf("snapshot item changed: %+v, previously %+v", item, previous)
		}
	}
	agenttest.CountTest(t, 4, s.DB.Event.Query().Where(event.KindEQ("feedback")))
}

func TestMessageFeedbackSurvivesRegenerationAndChatDeletion(t *testing.T) {
	forEachFeedbackService(t, checkMessageFeedbackSurvivesRegenerationAndChatDeletion)
}

func TestAutomaticExecutionFeedback(t *testing.T) {
	forEachFeedbackService(t, checkAutomaticExecutionFeedback)
}

func checkAutomaticExecutionFeedback(t *testing.T, s *agent.Service) {
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	first := agenttest.SubmitTest(t, s, chat.ID, "\u751f\u6210\u56de\u590d", "steer")
	firstJob := agenttest.NextJob(t, s, chat.ID)
	state := agenttest.StartedContinueFixture(t, s, firstJob)
	language := &continueModel{}
	if err := s.Execution.Stream(ctx, firstJob, state, language); err == nil || language.calls != 2 {
		t.Fatalf("expected interruption after a completed tool: %v (%d calls)", err, language.calls)
	}
	s.Model = nil
	for range 2 {
		if err := s.Execution.Run(ctx, firstJob); err != nil {
			t.Fatal(err)
		}
	}
	firstRun, err := s.DB.Run.Get(ctx, first.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	if firstRun.State != run.StateFailed || !strings.Contains(firstRun.Error, "model_not_configured") ||
		!strings.Contains(firstRun.Error, first.TurnID) {
		t.Fatalf("failed run: state=%s, error=%q", firstRun.State, firstRun.Error)
	}
	entry, err := s.DB.MessageFeedback.Query().Only(ctx)
	if err != nil || entry.TurnID == nil || *entry.TurnID != first.TurnID || entry.MessageID != nil ||
		entry.Feedback != chats.FeedbackExecutionError || entry.ExecutionError != firstRun.Error ||
		entry.AccountID != chat.AccountID || entry.ConversationID != chat.ID || entry.ConversationTitle != "" {
		t.Fatalf("execution feedback = %+v, %v", entry, err)
	}
	agenttest.CountTest(t, 1, s.DB.Event.Query().Where(event.IDEQ(entry.ID), event.TurnIDEQ(first.TurnID), event.KindEQ("state"), event.BodyEQ("failed")))
	agenttest.CountTest(t, 0, s.DB.Message.Query().Where(message.TurnIDEQ(first.TurnID), message.RoleEQ("assistant")))
	agenttest.CountTest(t, 0, s.DB.MessageFeedbackSnapshotItem.Query())

	turn, sequence := agenttest.ContinueTestTarget(t, s, chat)
	if turn != first.TurnID || sequence != entry.ID {
		t.Fatalf("first continuation target = %q/%d", turn, sequence)
	}
	if err := s.Conversations.ContinueTurn(ctx, "one", chat.ID, turn, sequence, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	turn, sequence = agenttest.ContinueTestTarget(t, s, chat)
	if turn != first.TurnID || sequence <= entry.ID {
		t.Fatalf("second continuation target = %q/%d", turn, sequence)
	}
	agenttest.CountTest(t, 1, s.DB.MessageFeedback.Query().Where(messagefeedback.IDEQ(entry.ID), messagefeedback.TurnIDEQ(turn)))
	agenttest.CountTest(t, 1, s.DB.MessageFeedback.Query())
	if err := s.Conversations.ContinueTurn(ctx, "one", chat.ID, turn, sequence, nil); err != nil {
		t.Fatal(err)
	}
	s.Model = demo.Fixture{}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 1, s.DB.Run.Query().Where(run.IDEQ(turn), run.StateEQ(run.StateCompleted)))
	agenttest.CountTest(t, 1, s.DB.MessageFeedback.Query())

	if err := s.Conversations.Delete(ctx, "one", chat.ID, false); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 1, s.DB.MessageFeedback.Query().Where(messagefeedback.IDEQ(entry.ID), messagefeedback.TurnIDEQ(first.TurnID)))
	if err := s.DB.Account.DeleteOneID("one").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 0, s.DB.MessageFeedback.Query())
}

func TestAutomaticExecutionFeedbackSkipsTemporaryAndStoppedRuns(t *testing.T) {
	forEachFeedbackService(t, func(t *testing.T, s *agent.Service) {
		ctx := t.Context()
		temporary, err := s.Conversations.CreateTemporaryConversation(ctx, "one", "\u4e34\u65f6\u5bf9\u8bdd", "")
		if err != nil {
			t.Fatal(err)
		}
		failed := agenttest.SubmitTest(t, s, temporary.ID, "\u4e34\u65f6\u63d0\u95ee", "steer")
		s.Model = nil
		if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, temporary.ID)); err != nil {
			t.Fatal(err)
		}
		agenttest.CountTest(t, 1, s.DB.Run.Query().Where(run.IDEQ(failed.TurnID), run.StateEQ(run.StateFailed)))

		chat := agenttest.OrdinaryTest(t, s)
		stopped := agenttest.SubmitTest(t, s, chat.ID, "\u5f85\u53d6\u6d88\u63d0\u95ee", "steer")
		if err := s.Conversations.Stop(ctx, "one", chat.ID, false, stopped.TurnID); err != nil {
			t.Fatal(err)
		}
		agenttest.CountTest(t, 1, s.DB.Run.Query().Where(run.IDEQ(stopped.TurnID), run.StateEQ(run.StateStopped)))
		agenttest.CountTest(t, 0, s.DB.MessageFeedback.Query())
	})
}

func checkMessageFeedbackSurvivesRegenerationAndChatDeletion(t *testing.T, s *agent.Service) {
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	turn := agenttest.SubmitTest(t, s, chat.ID, "\u4fdd\u7559\u539f\u56de\u590d", "steer")
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	reply := chatlog.AnswerMessageKey(turn.TurnID)
	id, err := s.Conversations.SetMessageFeedback(ctx, "one", chat.ID, reply, chats.FeedbackNegative)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Regenerate(ctx, "one", chat.ID, turn.TurnID, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 0, s.DB.Message.Query().Where(message.KeyEQ(reply)))
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.Delete(ctx, "one", chat.ID, false); err != nil {
		t.Fatal(err)
	}
	entry, err := s.DB.MessageFeedback.Get(ctx, id)
	if err != nil || entry.Feedback != chats.FeedbackNegative {
		t.Fatalf("feedback after deletion = %+v, %v", entry, err)
	}
	items, err := s.DB.MessageFeedbackSnapshotItem.Query().Where(snapshot.FeedbackIDEQ(id)).
		Order(snapshot.ByPosition(entsql.OrderDesc())).Limit(50).All(ctx)
	if err != nil || len(items) < 2 || readFeedbackMessage(t, items[0]).ID != reply {
		t.Fatalf("snapshot after deletion = %+v, %v", items, err)
	}
	if err := s.DB.Account.DeleteOneID("one").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 0, s.DB.MessageFeedback.Query().Where(messagefeedback.IDEQ(id)))
	agenttest.CountTest(t, 0, s.DB.MessageFeedbackSnapshotItem.Query().Where(snapshot.FeedbackIDEQ(id)))
}

func TestConcurrentMessageFeedbackKeepsLatestRevision(t *testing.T) {
	forEachFeedbackService(t, checkConcurrentMessageFeedbackKeepsLatestRevision)
}

func checkConcurrentMessageFeedbackKeepsLatestRevision(t *testing.T, s *agent.Service) {
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	if err := s.DB.Message.Create().SetKey("reply").SetConversationID(chat.ID).SetTurnID("").SetRole("assistant").
		SetBody("\u539f\u59cb\u56de\u590d").SetCreatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	type result struct {
		feedback int64
		revision int64
		err      error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for _, feedback := range []int64{chats.FeedbackPositive, chats.FeedbackNegative} {
		go func() {
			<-start
			revision, err := s.Conversations.SetMessageFeedback(ctx, "one", chat.ID, "reply", feedback)
			results <- result{feedback: feedback, revision: revision, err: err}
		}()
	}
	close(start)
	first, last := <-results, <-results
	if first.revision > last.revision {
		first, last = last, first
	}
	if first.err != nil || last.err != nil || first.revision <= 0 || last.revision <= first.revision {
		t.Fatalf("concurrent feedback results = %+v, %+v", first, last)
	}
	target, err := s.DB.Message.Query().Where(message.KeyEQ("reply"), message.ConversationIDEQ(chat.ID)).Only(ctx)
	if err != nil || target.Feedback != last.feedback || target.FeedbackRevision != last.revision {
		t.Fatalf("committed feedback = %+v, %v, want %+v", target, err, last)
	}
	entries, err := s.DB.MessageFeedback.Query().Limit(2).All(ctx)
	if err != nil || len(entries) != 1 || entries[0].ID != first.revision || entries[0].Feedback != last.feedback {
		t.Fatalf("concurrent feedback entries = %+v, %v", entries, err)
	}
	agenttest.CountTest(t, 1, s.DB.MessageFeedbackSnapshotItem.Query().Where(snapshot.FeedbackIDEQ(first.revision)))
}

func TestMessageFeedbackAuthorizationAndRollback(t *testing.T) {
	forEachFeedbackService(t, checkMessageFeedbackAuthorizationAndRollback)
}

func TestPersonalAgentFeedbackInMessageSearch(t *testing.T) {
	forEachFeedbackService(t, func(t *testing.T, s *agent.Service) {
		ctx := t.Context()
		personal, err := s.Conversations.Ensure(ctx, "one")
		if err != nil {
			t.Fatal(err)
		}
		agenttest.SubmitTest(t, s, personal.ID, "Please keep replies short", "steer")
		job := agenttest.NextJob(t, s, personal.ID)
		state, err := s.Execution.Begin(ctx, job)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Execution.Receive(ctx, job, state); err != nil {
			t.Fatal(err)
		}
		reply, err := s.Messages.SendOutput(ctx, "one", personal.ID, job.Turn, "reply", chatlog.SendOutput{Channel: "web", Text: "Understood."})
		if err != nil {
			t.Fatal(err)
		}

		ordinary := agenttest.OrdinaryTest(t, s)
		other, err := s.Conversations.Create(ctx, "two", "Other account", false)
		if err != nil {
			t.Fatal(err)
		}
		for _, chat := range []*ent.Conversation{ordinary, other} {
			if err := s.DB.Message.Create().SetKey(chat.ID).SetConversationID(chat.ID).SetTurnID("").
				SetRole("assistant").SetBody("Ordinary reply").SetCreatedAt(host.Now()).Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}
		rate := func(account, conversation, key string, rating int64) int64 {
			t.Helper()
			revision, err := s.Conversations.SetMessageFeedback(ctx, account, conversation, key, rating)
			if err != nil || revision <= 0 {
				t.Fatalf("rating %s = %d, %v", key, revision, err)
			}
			return revision
		}
		rate("two", other.ID, other.ID, chats.FeedbackPositive)
		first := rate("one", personal.ID, reply.ID, chats.FeedbackPositive)
		second := rate("one", ordinary.ID, ordinary.ID, chats.FeedbackNegative)
		third := rate("one", personal.ID, reply.ID, chats.FeedbackNone)
		if again := rate("one", personal.ID, reply.ID, chats.FeedbackNone); again != third || first >= second || second >= third {
			t.Fatalf("feedback revisions = %d, %d, %d, %d", first, second, third, again)
		}
		agenttest.CountTest(t, 0, s.DB.MessageFeedback.Query().Where(messagefeedback.MessageIDEQ(reply.ID)))
		change, err := s.DB.Event.Get(ctx, third)
		if err != nil || change.Kind != "feedback" || change.ConversationID != personal.ID {
			t.Fatalf("feedback event = %+v, %v", change, err)
		}
		if _, err := s.Conversations.SetMessageFeedback(ctx, "two", personal.ID, reply.ID, chats.FeedbackPositive); !ent.IsNotFound(err) {
			t.Fatalf("cross-account feedback = %v", err)
		}

		search := func(params string) chatsearch.SearchPage {
			t.Helper()
			out, err := s.ContextTools.List("one", personal.ID).Run(ctx, model.ToolCall{Input: params})
			if err != nil || out.IsError {
				t.Fatalf("search %s = %s, %v", params, out.Content, err)
			}
			var page chatsearch.SearchPage
			if err := json.Unmarshal([]byte(out.Content), &page); err != nil {
				t.Fatal(err)
			}
			return page
		}
		latest := search(`{"scope":"all","feedback":"changed","limit":1}`)
		if !latest.HasMore || len(latest.Messages) != 1 || latest.Messages[0].Owner != personal.ID ||
			latest.Messages[0].Feedback != "cleared" || latest.Messages[0].FeedbackRevision != third ||
			latest.Messages[0].FeedbackUpdatedAt != change.CreatedAt {
			t.Fatalf("latest search feedback = %+v", latest)
		}
		older := search(fmt.Sprintf(`{"scope":"all","feedback_before_revision":%d}`, third))
		if older.HasMore || len(older.Messages) != 1 || older.Messages[0].Owner != ordinary.ID || older.Messages[0].Feedback != "negative" {
			t.Fatalf("older search feedback = %+v", older)
		}
		changes := search(fmt.Sprintf(`{"scope":"all","feedback_after_revision":%d}`, first))
		if changes.HasMore || len(changes.Messages) != 2 || changes.Messages[0].FeedbackRevision != second || changes.Messages[1].FeedbackRevision != third {
			t.Fatalf("incremental search feedback = %+v", changes)
		}
		nearby := search(fmt.Sprintf(`{"scope":"all","owner_id":%q,"around_seq":%d}`, personal.ID, latest.Messages[0].Sequence))
		if len(nearby.Messages) != 2 || nearby.Messages[0].Text != "Please keep replies short" || nearby.Messages[1].Feedback != "cleared" {
			t.Fatalf("surrounding messages = %+v", nearby)
		}
	})
}

func checkMessageFeedbackAuthorizationAndRollback(t *testing.T, s *agent.Service) {
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	temporary, err := s.Conversations.CreateTemporaryConversation(ctx, "one", "\u4e34\u65f6\u5bf9\u8bdd", "")
	if err != nil {
		t.Fatal(err)
	}
	resident, err := s.Conversations.Create(ctx, "one", "Clara", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Message.CreateBulk(
		s.DB.Message.Create().SetKey("reply").SetConversationID(chat.ID).SetTurnID("").SetRole("assistant").SetBody("\u56de\u590d").SetCreatedAt(1),
		s.DB.Message.Create().SetKey("user").SetConversationID(chat.ID).SetTurnID("").SetRole("user").SetBody("\u63d0\u95ee").SetCreatedAt(1),
		s.DB.Message.Create().SetKey("temporary").SetConversationID(temporary.ID).SetTurnID("").SetRole("assistant").SetBody("\u4e34\u65f6\u56de\u590d").SetCreatedAt(1),
		s.DB.Message.Create().SetKey("resident").SetConversationID(resident.ID).SetTurnID("").SetRole("assistant").SetBody("\u5e38\u9a7b\u56de\u590d").SetCreatedAt(1),
	).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		account, conversation, message string
		feedback                       int64
		want                           error
	}{
		{"two", chat.ID, "reply", chats.FeedbackPositive, &ent.NotFoundError{}},
		{"one", chat.ID, "user", chats.FeedbackPositive, &ent.NotFoundError{}},
		{"one", resident.ID, "resident", chats.FeedbackPositive, &ent.NotFoundError{}},
		{"one", temporary.ID, "temporary", chats.FeedbackPositive, chats.ErrTemporaryConversation},
		{"one", chat.ID, "reply", chats.FeedbackExecutionError, host.ErrInvalid},
		{"one", chat.ID, "reply", 99, host.ErrInvalid},
	} {
		revision, err := s.Conversations.SetMessageFeedback(ctx, test.account, test.conversation, test.message, test.feedback)
		matched := errors.Is(err, test.want) || ent.IsNotFound(test.want) && ent.IsNotFound(err)
		if revision != 0 || !matched {
			t.Fatalf("feedback for %s/%s = %d, %v, want %v", test.account, test.message, revision, err, test.want)
		}
	}
	if _, err := s.Conversations.SetLocked(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.SetMessageFeedback(ctx, "one", chat.ID, "reply", chats.FeedbackPositive); !errors.Is(err, host.ErrLocked) {
		t.Fatalf("locked feedback = %v", err)
	}
	if _, err := s.Conversations.SetLocked(ctx, "one", chat.ID, false); err != nil {
		t.Fatal(err)
	}
	s.DB.MessageFeedbackSnapshotItem.Use(func(ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(context.Context, ent.Mutation) (ent.Value, error) {
			return nil, errors.New("snapshot test failure")
		})
	})
	if revision, err := s.Conversations.SetMessageFeedback(ctx, "one", chat.ID, "reply", chats.FeedbackNegative); revision != 0 || err == nil || !strings.Contains(err.Error(), "snapshot test failure") {
		t.Fatalf("failed snapshot = %d, %v", revision, err)
	}
	agenttest.CountTest(t, 1, s.DB.Message.Query().Where(message.KeyEQ("reply"), message.FeedbackEQ(0),
		message.FeedbackRevisionEQ(0)))
	agenttest.CountTest(t, 0, s.DB.MessageFeedback.Query())
	agenttest.CountTest(t, 0, s.DB.Event.Query().Where(event.KindEQ("feedback")))
}
