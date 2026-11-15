package agent

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"clara-cloud/internal/db/query"
	"clara-cloud/internal/relay"
	"clara-code/pkg/model"
)

func TestRegenerateReplacesLatestRunAndModelContext(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	c, err := s.Create(ctx, "one", "测试", false)
	if err != nil {
		t.Fatal(err)
	}
	first := submitTest(t, s, c.ID, "prior prompt", "steer")
	if err := s.run(ctx, nextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	second, err := s.Submit(ctx, "one", c.ID, SubmitInput{Text: "latest prompt", ReplyTo: first.TurnID + ":answer"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.run(ctx, nextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Q.InsertAgentFileMessage(ctx, query.InsertAgentFileMessageParams{
		ID: "old-file", ConversationID: c.ID, TurnID: second.TurnID, Role: "attachment",
		Body: `{"name":"old.txt","path":"/file.txt"}`, CreatedAt: now(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Q.PauseAgentQueue(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	queued, err := s.Submit(ctx, "one", c.ID, SubmitInput{Text: "queued prompt", Mode: "queue", ReplyTo: second.TurnID + ":answer"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Regenerate(ctx, "one", c.ID, first.TurnID, "", nil); !errors.Is(err, ErrStaleRetry) {
		t.Fatalf("regenerated a historical turn: %v", err)
	}
	if _, err := s.Regenerate(ctx, "two", c.ID, second.TurnID, "", nil); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("regenerated another account's turn: %v", err)
	}
	s.SelectModel = func(_ context.Context, _ *sql.Tx, alias, effort string) (string, error) {
		if alias != "selected-model" || effort != "high" {
			return "", relay.ErrModel
		}
		return alias, nil
	}
	if _, err := s.Regenerate(ctx, "one", c.ID, second.TurnID, "", &ModelSelection{Alias: "invalid"}); !errors.Is(err, relay.ErrModel) {
		t.Fatalf("expected model selection error: %v", err)
	}
	countTest(t, s, 1, "SELECT count(*) FROM messages WHERE id=?", second.TurnID+":answer")
	if err := s.SetPlanMode(ctx, "one", c.ID, true); err != nil {
		t.Fatal(err)
	}

	replacement, err := s.Regenerate(ctx, "one", c.ID, second.TurnID, "", &ModelSelection{Alias: "selected-model", Effort: "high"})
	if err != nil || replacement == second.TurnID {
		t.Fatalf("regeneration returned %q: %v", replacement, err)
	}
	if got := nextJob(t, s, c.ID); got.turn != replacement || got.modelAlias != "selected-model" || got.effort != "high" || !got.plan {
		t.Fatalf("replacement settings: %+v", got)
	}
	countTest(t, s, 1, "SELECT count(*) FROM messages WHERE id=? AND turn_id=? AND reply_to=?", second.MessageID, replacement, first.TurnID+":answer")
	countTest(t, s, 1, "SELECT count(*) FROM submissions WHERE id=? AND status='queued' AND reply_to=''", queued.MessageID)
	countTest(t, s, 0, "SELECT count(*) FROM messages WHERE id IN (?,?)", second.TurnID+":answer", "old-file")
	countTest(t, s, 0, "SELECT count(*) FROM events WHERE turn_id=?", second.TurnID)
	countTest(t, s, 1, "SELECT count(*) FROM events WHERE conversation_id=? AND kind=?", c.ID, TimelineRegeneratedEvent)

	language := &capturedPromptModel{}
	s.Model = language
	if err := s.run(ctx, nextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	call := language.calls[0]
	text := promptLayerText(call, model.MessageRoleUser)
	if strings.Count(text, "\nlatest prompt\n") != 1 || !strings.Contains(text, "prior prompt") {
		t.Fatalf("replacement prompt lost or duplicated input: %q", text)
	}
	if text := promptLayerText(call, model.MessageRoleAssistant); !strings.Contains(text, "prior prompt") || strings.Contains(text, "latest prompt") {
		t.Fatalf("replacement retained incorrect answer history: %q", text)
	}
	if _, err := s.Regenerate(ctx, "one", c.ID, second.TurnID, "", nil); !errors.Is(err, ErrStaleRetry) {
		t.Fatalf("stale request replaced a new reply: %v", err)
	}
}

func TestRegenerateStoppedAndFailedRunPreservesQueue(t *testing.T) {
	for _, terminal := range []string{"queued-stop", "running-stop", "failed"} {
		t.Run(terminal, func(t *testing.T) {
			ctx := t.Context()
			s := testService(t)
			c, err := s.Create(ctx, "one", "测试", false)
			if err != nil {
				t.Fatal(err)
			}
			first := submitTest(t, s, c.ID, "latest prompt", "steer")
			var j job
			var state *checkpoint
			if terminal != "queued-stop" {
				j = nextJob(t, s, c.ID)
				state, err = s.begin(ctx, j)
				if err != nil {
					t.Fatal(err)
				}
				if input, err := s.receive(ctx, j, state); err != nil || len(input) != 1 {
					t.Fatalf("receiving original message: %d, %v", len(input), err)
				}
			}
			queued := submitTest(t, s, c.ID, "queued prompt", "queue")
			if terminal == "failed" {
				err = s.finish(ctx, j, state, "failed", "测试失败")
			} else {
				err = s.Stop(ctx, "one", c.ID, false)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
				current, err := query.New(tx).Conversation(ctx, query.ConversationParams{AccountID: "one", ID: c.ID})
				if err != nil {
					return err
				}
				turn, reply, err := RetryTarget(ctx, tx, current)
				if err == nil && (turn != first.TurnID || reply != "") {
					t.Errorf("target is %q %q", turn, reply)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			replacement, err := s.Regenerate(ctx, "one", c.ID, first.TurnID, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			queue := queueTest(t, s, c.ID)
			if !queue.Paused || len(queue.Messages) != 1 || queue.Messages[0].ID != queued.MessageID {
				t.Fatalf("independent queue changed: %+v", queue)
			}
			countTest(t, s, 1, "SELECT count(*) FROM turn_inputs WHERE turn_id=? AND message_id=? AND delivered=0", replacement, first.MessageID)
			if err := s.run(ctx, nextJob(t, s, c.ID)); err != nil {
				t.Fatal(err)
			}
			got := transcript(t, s, c.ID)
			want := []string{"user:latest prompt", "assistant:Clara 演示回复：latest prompt"}
			if !slices.Equal(got, want) {
				t.Fatalf("transcript = %v, want %v", got, want)
			}
		})
	}
}

func TestRegenerateInheritedReplyUsesLocalBranchHistory(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	source, err := s.Create(ctx, "one", "原聊天", false)
	if err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, source.ID, "prior prompt", "steer")
	if err := s.run(ctx, nextJob(t, s, source.ID)); err != nil {
		t.Fatal(err)
	}
	inherited := submitTest(t, s, source.ID, "branch prompt", "steer")
	if err := s.run(ctx, nextJob(t, s, source.ID)); err != nil {
		t.Fatal(err)
	}
	branch, err := s.Branch(ctx, "one", source.ID, "", inherited.TurnID+":answer")
	if err != nil {
		t.Fatal(err)
	}
	reply := branch.ID + ":" + inherited.TurnID + ":answer"
	input := branch.ID + ":" + inherited.MessageID
	replacement, err := s.Regenerate(ctx, "one", branch.ID, "", reply, nil)
	if err != nil {
		t.Fatal(err)
	}
	countTest(t, s, 1, "SELECT count(*) FROM messages WHERE id=?", inherited.TurnID+":answer")
	countTest(t, s, 1, "SELECT count(*) FROM messages WHERE turn_id=? AND id=?", replacement, input)
	countTest(t, s, 0, "SELECT count(*) FROM messages WHERE id=?", reply)
	countTest(t, s, 1, "SELECT count(*) FROM conversations c JOIN messages m ON m.sequence=c.branch_after_message_sequence WHERE c.id=? AND m.id=?", branch.ID, input)
	if err := s.Delete(ctx, "one", source.ID, false); err != nil {
		t.Fatal(err)
	}
	language := &capturedPromptModel{}
	s.Model = language
	if err := s.run(ctx, nextJob(t, s, branch.ID)); err != nil {
		t.Fatal(err)
	}
	text := promptLayerText(language.calls[0], model.MessageRoleUser)
	if !strings.Contains(text, "prior prompt") || !strings.Contains(text, strconv.Quote(input)) || strings.Count(text, "\nbranch prompt\n") != 1 {
		t.Fatalf("replacement did not use branch messages: %q", text)
	}
}

func TestRegenerateConcurrentFileOnlyReply(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	c, err := s.Create(ctx, "one", "仅文件回复", false)
	if err != nil {
		t.Fatal(err)
	}
	first := submitTest(t, s, c.ID, "生成文件", "steer")
	j := nextJob(t, s, c.ID)
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Q.InsertAgentFileMessage(ctx, query.InsertAgentFileMessageParams{
		ID: "file-only", ConversationID: c.ID, TurnID: j.turn, Role: "attachment",
		Body: `{"name":"file.txt","path":"/file.txt"}`, CreatedAt: now(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.finish(ctx, j, state, "completed", ""); err != nil {
		t.Fatal(err)
	}
	countTest(t, s, 0, "SELECT count(*) FROM messages WHERE turn_id=? AND role='assistant'", j.turn)
	// Upgraded copies and imported data may retain a delivered receipt as the
	// only record of delivery. It still identifies the same input message.
	if err := s.DB.Q.DeleteAgentRunInput(ctx, query.DeleteAgentRunInputParams{TurnID: j.turn, MessageID: first.MessageID}); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	finished := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			_, err := s.Regenerate(ctx, "one", c.ID, j.turn, "", nil)
			finished <- err
		}()
	}
	close(start)
	successes := 0
	for range 2 {
		err := <-finished
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrBusy), errors.Is(err, ErrStaleRetry):
		default:
			t.Errorf("unexpected concurrent error: %v", err)
		}
	}
	if successes != 1 {
		t.Fatalf("got %d successful regeneration requests", successes)
	}
	replacement := nextJob(t, s, c.ID)
	countTest(t, s, 1, "SELECT count(*) FROM messages WHERE id=? AND turn_id=?", first.MessageID, replacement.turn)
	countTest(t, s, 0, "SELECT count(*) FROM messages WHERE id='file-only'")
	countTest(t, s, 1, "SELECT count(*) FROM events WHERE conversation_id=? AND kind=?", c.ID, TimelineRegeneratedEvent)
}

func TestRegenerateReplaysSteeringAfterRetryStoppedBeforeStart(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	c, err := s.Create(ctx, "one", "追补消息", false)
	if err != nil {
		t.Fatal(err)
	}
	first := submitTest(t, s, c.ID, "original input", "steer")
	j := nextJob(t, s, c.ID)
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	steering := submitTest(t, s, c.ID, "steering input", "steer")
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	unread := submitTest(t, s, c.ID, "unread input", "steer")
	state.Final = "old reply"
	if err := s.finish(ctx, j, state, "completed", ""); err != nil {
		t.Fatal(err)
	}

	replacement, err := s.Regenerate(ctx, "one", c.ID, first.TurnID, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Stop(ctx, "one", c.ID, false, replacement); err != nil {
		t.Fatal(err)
	}
	replacement, err = s.Regenerate(ctx, "one", c.ID, replacement, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	countTest(t, s, 2, "SELECT count(*) FROM turn_inputs WHERE turn_id=? AND message_id IN (?,?)", replacement, first.MessageID, steering.MessageID)
	queue := queueTest(t, s, c.ID)
	if len(queue.Messages) != 1 || queue.Messages[0].ID != unread.MessageID {
		t.Fatalf("unread steering did not remain queued: %+v", queue)
	}
	language := &capturedPromptModel{}
	s.Model = language
	if err := s.run(ctx, nextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	text := promptLayerText(language.calls[0], model.MessageRoleUser)
	if !strings.Contains(text, "\noriginal input\n") || !strings.Contains(text, "\nsteering input\n") || strings.Contains(text, "unread input") {
		t.Fatalf("replacement prompt delivered wrong inputs: %q", text)
	}
}
