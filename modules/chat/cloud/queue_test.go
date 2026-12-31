package conversation_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/internal/config"
	sessiontools "clara/internal/selected/agent/agent/session"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/composer"
	runevents "clara/internal/selected/chat/cloud/events"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/model"
)

type gatedModel struct {
	demo.Fixture
	mu      sync.Mutex
	calls   int
	entered chan struct{}
	release chan struct{}
}

func (g *gatedModel) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	g.mu.Lock()
	g.calls++
	first := g.calls == 1
	g.mu.Unlock()
	stream, err := g.Fixture.Stream(ctx, call)
	if err != nil || !first {
		return stream, err
	}
	return func(yield func(model.StreamPart) bool) {
		waiting := true
		stream(func(part model.StreamPart) bool {
			if !yield(part) {
				return false
			}
			if waiting && part.Type == model.StreamPartTypeTextDelta {
				waiting = false
				close(g.entered)
				select {
				case <-g.release:
				case <-ctx.Done():
					return false
				}
			}
			return true
		})
	}, nil
}

func gatedRun(t *testing.T, s *agent.Service, c string) (*gatedModel, <-chan error) {
	t.Helper()
	gate := &gatedModel{entered: make(chan struct{}), release: make(chan struct{})}
	s.Model = gate
	done := make(chan error, 1)
	j := agenttest.NextJob(t, s, c)
	go func() { done <- s.Execution.Run(context.Background(), j) }()
	select {
	case <-gate.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("model did not enter stream")
	}
	return gate, done
}

func TestSteeringMessageEvents(t *testing.T) {
	for _, kind := range []string{"ordinary", "clara"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			s := agenttest.New(t)
			chat, err := s.Conversations.Create(ctx, "one", "", kind == "clara")
			if err != nil {
				t.Fatal(err)
			}
			first := agenttest.SubmitTest(t, s, chat.ID, "first", "steer")
			j := agenttest.NextJob(t, s, chat.ID)
			state, err := s.Execution.Begin(ctx, j)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Execution.Receive(ctx, j, state); err != nil {
				t.Fatal(err)
			}
			queued := agenttest.SubmitTest(t, s, chat.ID, "queued", "queue")
			direct := agenttest.SubmitTest(t, s, chat.ID, "direct", "steer")
			agenttest.SubmitTest(t, s, chat.ID, "direct", "steer")
			if _, err := s.Conversations.ChangeQueue(ctx, "one", chat.ID, queued.MessageID, "steer", agenttest.QueueTest(t, s, chat.ID).Version); err != nil {
				t.Fatal(err)
			}
			if len(agenttest.Transcript(t, s, chat.ID)) != 1 {
				t.Fatal("steering appeared before delivery")
			}
			if _, err := s.Execution.Receive(ctx, j, state); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Conversations.Send(ctx, "one", chat.ID, "legacy", "", "legacy", "user"); err != nil {
				t.Fatal(err)
			}
			legacy := chatlog.InputMessageKey(chat.ID, "user", "legacy", "", false)
			want := []string{"", queued.MessageID, direct.MessageID, legacy}
			if kind == "clara" {
				want = []string{"", first.MessageID, "", "", queued.MessageID, direct.MessageID, ""}
			}
			got, err := s.DB.Event.Query().Where(event.TurnIDEQ(first.TurnID), event.KindEQ("message")).
				Order(event.ByID()).Unique(false).Select(event.FieldBody).Strings(ctx)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("message events = %q, %v, want %q", got, err, want)
			}
		})
	}
}

func TestSteeringAtSafeBoundaryAndFinalBoundary(t *testing.T) {
	for _, toolStep := range []bool{true, false} {
		t.Run(map[bool]string{true: "next model step", false: "final answer race"}[toolStep], func(t *testing.T) {
			s := agenttest.New(t)
			ctx := context.Background()
			c, err := s.Conversations.Create(ctx, "one", "", false)
			if err != nil {
				t.Fatal(err)
			}
			text := "first"
			if toolStep {
				text = "TOOL_TEST"
			}
			first := agenttest.SubmitTest(t, s, c.ID, text, "steer")
			gate, done := gatedRun(t, s, c.ID)
			guide := agenttest.SubmitTest(t, s, c.ID, "new instruction", "steer")
			if guide.TurnID != first.TurnID || len(agenttest.Transcript(t, s, c.ID)) != 1 || len(agenttest.QueueTest(t, s, c.ID).Messages) != 1 {
				t.Fatal("guide missing from queue or added to transcript too early")
			}
			close(gate.release)
			agenttest.FinishedRun(t, done)
			q := agenttest.QueueTest(t, s, c.ID)
			if toolStep {
				if len(q.Messages) != 0 {
					t.Fatal("safe-boundary guide was not consumed")
				}
				got := agenttest.Transcript(t, s, c.ID)
				if len(got) != 3 || got[2] != "assistant:Demo reply: new instruction" {
					t.Fatalf("unexpected steered transcript: %v", got)
				}
				current, err := s.DB.Run.Get(ctx, first.TurnID)
				if err != nil {
					t.Fatal(err)
				}
				raw := current.Checkpoint
				if !strings.Contains(string(raw), `"kind":"steering"`) {
					t.Fatalf("steering metadata missing: %s", raw)
				}
			} else {
				if len(q.Messages) != 1 || q.Messages[0].ID != guide.MessageID {
					t.Fatalf("late input lost: %+v", q)
				}
				got := agenttest.Transcript(t, s, c.ID)
				if len(got) != 2 || got[1] != "assistant:Demo reply: first" {
					t.Fatalf("first answer overwritten: %v", got)
				}
				if err := s.Conversations.PromoteQueues(ctx); err != nil {
					t.Fatal(err)
				}
				if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, c.ID)); err != nil {
					t.Fatal(err)
				}
				got = agenttest.Transcript(t, s, c.ID)
				if len(got) != 4 || got[3] != "assistant:Demo reply: new instruction" {
					t.Fatalf("follow-up lost or duplicated: %v", got)
				}
			}
		})
	}
}

func TestQueueFIFOAndSingleFollowUpTurn(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	c, _ := s.Conversations.Create(ctx, "one", "", false)
	agenttest.SubmitTest(t, s, c.ID, "one", "steer")
	agenttest.SubmitTest(t, s, c.ID, "two", "queue")
	agenttest.SubmitTest(t, s, c.ID, "three", "queue")
	if len(agenttest.Transcript(t, s, c.ID)) != 1 {
		t.Fatal("queued content leaked into transcript")
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	// A send during the idle handoff must not overtake the earlier queue.
	agenttest.SubmitTest(t, s, c.ID, "four", "queue")
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	want := []string{"user:one", "assistant:Demo reply: one", "user:two", "user:three", "user:four", "assistant:Demo reply: four"}
	if got := agenttest.Transcript(t, s, c.ID); !reflect.DeepEqual(got, want) {
		t.Fatalf("transcript %v", got)
	}
	if len(agenttest.QueueTest(t, s, c.ID).Messages) != 0 {
		t.Fatal("queue not drained")
	}
}

func TestQueueManagerStopConfirmAndIdempotency(t *testing.T) {
	for _, action := range []string{"keep", "clear"} {
		t.Run(action, func(t *testing.T) {
			s := agenttest.New(t)
			ctx := context.Background()
			c, _ := s.Conversations.Create(ctx, "one", "", false)
			first := agenttest.SubmitTest(t, s, c.ID, "first", "steer")
			j := agenttest.NextJob(t, s, c.ID)
			state, err := s.Execution.Begin(ctx, j)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.Execution.Receive(ctx, j, state); err != nil {
				t.Fatal(err)
			}
			agenttest.SubmitTest(t, s, c.ID, "queued", "queue")
			agenttest.SubmitTest(t, s, c.ID, "unread guide", "steer")
			if err := s.Conversations.Stop(ctx, "one", c.ID, true, first.TurnID); err != nil {
				t.Fatal(err)
			}
			q := agenttest.QueueTest(t, s, c.ID)
			if !q.Paused || len(q.Messages) != 2 {
				t.Fatalf("pending inputs lost on stop: %+v", q)
			}
			if err := s.Conversations.PromoteQueues(ctx); err != nil {
				t.Fatal(err)
			}
			active, err := s.DB.Client.Run.Query().Where(run.ConversationIDEQ(c.ID), runevents.ActiveRunState()).Count(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if active != 0 {
				t.Fatal("stopped queue restarted")
			}
			in := chats.SubmitInput{Text: "replacement", RequestID: "stable", Mode: "steer"}
			if _, err := s.Conversations.Submit(ctx, "one", c.ID, in); !errors.Is(err, chats.ErrQueuePaused) {
				t.Fatalf("missing confirmation accepted: %v", err)
			}
			in.QueueAction = action
			in.QueueVersion = q.Version - 1
			if _, err := s.Conversations.Submit(ctx, "one", c.ID, in); !errors.Is(err, chats.ErrQueueChanged) {
				t.Fatalf("stale confirmation accepted: %v", err)
			}
			in.QueueVersion = q.Version
			result, err := s.Conversations.Submit(ctx, "one", c.ID, in)
			if err != nil {
				t.Fatal(err)
			}
			again, err := s.Conversations.Submit(ctx, "one", c.ID, in)
			if err != nil || result != again {
				t.Fatalf("retry not idempotent: %+v %v", again, err)
			}
			in.Mode = "queue"
			in.QueueAction = ""
			if _, err := s.Conversations.Submit(ctx, "one", c.ID, in); !errors.Is(err, host.ErrInvalid) {
				t.Fatalf("changed retry accepted: %v", err)
			}
			q = agenttest.QueueTest(t, s, c.ID)
			if q.Paused || (action == "clear" && len(q.Messages) != 0) || (action == "keep" && len(q.Messages) != 2) {
				t.Fatalf("confirmation result: %+v", q)
			}
			if err := s.Conversations.Stop(ctx, "one", c.ID, false, first.TurnID); err != nil {
				t.Fatal(err)
			}
			if agenttest.NextJob(t, s, c.ID).Turn != result.TurnID {
				t.Fatal("stale stop killed next turn")
			}
		})
	}
}

func TestQueueWithdrawPayloadAndMutationRace(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	c, _ := s.Conversations.Create(ctx, "one", "", false)
	first := agenttest.SubmitTest(t, s, c.ID, "first", "steer")
	draft := "edit me"
	paths := make([]string, 12)
	for index := range paths {
		name := fmt.Sprintf("/queued-%02d.txt", index)
		if err := s.Blobs.Write(ctx, "one", name, []byte(name), 0600, true, false); err != nil {
			t.Fatal(err)
		}
		paths[index] = name
	}
	folder, err := s.Blobs.CreateLibraryNode(ctx, "one", "folder", "queued-folder", "root")
	if err != nil {
		t.Fatal(err)
	}
	folderPath := blob.LibraryFileRoot + "/" + folder.ID + "/" + folder.Name
	paths = append(paths, folderPath)
	in := chats.SubmitInput{Text: "skill instruction\n\nedit me", Draft: &draft, Skills: []chatlog.ComposerSkill{{Name: "Testing", Path: "/mnt/examples/testing/SKILL.md"}}, Mode: "queue", RequestID: "edit", ReplyTo: first.MessageID, Paths: paths}
	queued, err := s.Conversations.Submit(ctx, "one", c.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	q := agenttest.QueueTest(t, s, c.ID)
	if len(q.Messages) != 1 || q.Messages[0].ID != queued.MessageID || len(q.Messages[0].Attachments) != len(paths) {
		t.Fatalf("attachments not queued: %+v", q)
	}
	if _, err := s.Conversations.ChangeQueue(ctx, "two", c.ID, queued.MessageID, "withdraw", q.Version); err == nil {
		t.Fatal("foreign withdrawal accepted")
	}
	result, err := s.Conversations.ChangeQueue(ctx, "one", c.ID, queued.MessageID, "withdraw", q.Version, "withdraw-once")
	if err != nil {
		t.Fatal(err)
	}
	if result.Withdrawn == nil || result.Withdrawn.Draft != draft || !reflect.DeepEqual(result.Withdrawn.Skills, in.Skills) || result.Withdrawn.ReplyTo != first.MessageID || !reflect.DeepEqual(result.Withdrawn.Attachments, q.Messages[0].Attachments) {
		t.Fatalf("payload not restored: %+v", result.Withdrawn)
	}
	retried, err := s.Conversations.ChangeQueue(ctx, "one", c.ID, queued.MessageID, "withdraw", q.Version, "withdraw-once")
	if err != nil || !reflect.DeepEqual(retried.Withdrawn, result.Withdrawn) {
		t.Fatalf("withdraw retry lost draft: %+v %v", retried, err)
	}
	restoredPaths := make([]string, len(paths))
	for index, file := range result.Withdrawn.Attachments {
		if file.SourcePath != paths[index] || !blob.IsConversationFilePath(file.Path) || file.Directory != (paths[index] == folderPath) {
			t.Fatalf("withdrawn attachment %d = %+v", index, file)
		}
		restoredPaths[index] = file.Path
	}
	in.Paths, in.Mode, in.RequestID = restoredPaths, "steer", "resend"
	resent, err := s.Conversations.Submit(ctx, "one", c.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	j := agenttest.NextJob(t, s, c.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	rows, err := s.DB.Message.Query().Where(message.SendKeyEQ(resent.MessageID)).Order(message.ByID()).All(ctx)
	if err != nil || len(rows) != len(restoredPaths) {
		t.Fatalf("resent attachment rows = %+v, %v", rows, err)
	}
	for index, row := range rows {
		file, err := chatlog.MessageFile(row)
		if err != nil || file == nil || file.Path != restoredPaths[index] || file.Directory != (restoredPaths[index] == folderPath) {
			t.Fatalf("resent attachment %d = %+v, %v", index, file, err)
		}
	}
	// Two concurrent mutations may not both claim the same pending input.
	queued = agenttest.SubmitTest(t, s, c.ID, "race", "queue")
	q = agenttest.QueueTest(t, s, c.ID)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, action := range []string{"steer", "remove"} {
		wg.Go(func() {
			_, err := s.Conversations.ChangeQueue(ctx, "one", c.ID, queued.MessageID, action, q.Version)
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	success, conflict := 0, 0
	for err := range errs {
		if err == nil {
			success++
		} else if errors.Is(err, chats.ErrQueueChanged) {
			conflict++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatalf("mutation race: %d/%d", success, conflict)
	}
}

func TestQuestionAnswerUsesOrdinaryQueueAndPreservesQuote(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	c := agenttest.OrdinaryTest(t, s)
	first := agenttest.SubmitTest(t, s, c.ID, "\u6700\u521d\u7684\u95ee\u9898", "steer")
	queued := agenttest.SubmitTest(t, s, c.ID, "\u5df2\u7ecf\u5728\u961f\u5217\u4e2d\u7684\u6d88\u606f", "queue")
	if err := s.Conversations.Stop(ctx, "one", c.ID, true, first.TurnID); err != nil {
		t.Fatal(err)
	}
	const quote = "\u4f60\u9009\u4ec0\u4e48\u989c\u8272\uff1f"
	const answer = "  \u84dd\u8272\n\u6d45\u4e00\u70b9  "
	writeAnswer := func(tx *ent.Tx) error {
		_, err := s.Conversations.EnqueueSubmission(ctx, "one", c.ID, chats.SubmitInput{Text: answer, QuestionQuote: quote}, nil, tx)
		return err
	}
	rollback := errors.New("test rollback")
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if err := writeAnswer(tx); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatalf("could not roll back answer: %v", err)
	}
	if got := agenttest.QueueTest(t, s, c.ID); !got.Paused || len(got.Messages) != 2 {
		t.Fatalf("rolled-back answer changed queue: %+v", got)
	}
	if err := s.DB.Write(ctx, writeAnswer); err != nil {
		t.Fatal(err)
	}
	q := agenttest.QueueTest(t, s, c.ID)
	if !q.Paused || len(q.Messages) != 3 || q.Messages[1].ID != queued.MessageID {
		t.Fatalf("answer modified paused queue: %+v", q)
	}
	item := q.Messages[2]
	if item.Role != "user" || item.Text != answer || item.QuestionQuote != quote {
		t.Fatalf("queued answer lost text or quote: %+v", item)
	}
	withdrawn, err := s.Conversations.ChangeQueue(ctx, "one", c.ID, item.ID, "withdraw", q.Version)
	if err != nil || withdrawn.Withdrawn == nil || withdrawn.Withdrawn.QuestionQuote != quote {
		t.Fatalf("withdrawn answer lost quote: %+v %v", withdrawn, err)
	}
	other := agenttest.OrdinaryTest(t, s)
	resend := chats.SubmitInput{Text: "\u6539\u6210\u7eff\u8272", Mode: "queue", WithdrawnMessageID: item.ID}
	if _, err := s.Conversations.Submit(ctx, "one", other.ID, resend); !ent.IsNotFound(err) {
		t.Fatalf("withdrawn reference escaped its conversation: %v", err)
	}
	replacement, err := s.Conversations.Submit(ctx, "one", c.ID, resend)
	if err != nil {
		t.Fatal(err)
	}
	q = agenttest.QueueTest(t, s, c.ID)
	if _, err := s.Conversations.ChangeQueue(ctx, "one", c.ID, replacement.MessageID, "steer", q.Version); err != nil {
		t.Fatal(err)
	}
	j := agenttest.NextJob(t, s, c.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	input, err := s.Execution.Receive(ctx, j, state)
	if err != nil || len(input) != 1 || input[0].Role != model.MessageRoleUser {
		t.Fatalf("answer did not arrive as a user message: %+v %v", input, err)
	}
	part, ok := model.AsMessagePart[model.TextPart](input[0].Content[0])
	if !ok || !strings.HasSuffix(part.Text, "Answering the following question(s):\n"+quote+"\n\n"+resend.Text) {
		t.Fatalf("ordinary user message lost question context: %+v", part)
	}
	if err := s.Execution.Finish(ctx, j, state, "completed", ""); err != nil {
		t.Fatal(err)
	}
	branch, err := s.Conversations.Branch(ctx, "one", c.ID, "\u7b54\u590d\u5206\u652f", "")
	if err != nil {
		t.Fatal(err)
	}
	copied, err := chatlog.ReplyMessage(ctx, s.DB.Client, branch.ID, chatlog.BranchMessageKey(branch.ID, replacement.MessageID))
	if err != nil || copied.QuestionQuote != quote {
		t.Fatalf("branched message lost question quote: %v %v", copied, err)
	}
}

func TestQueueReopensFromDatabase(t *testing.T) {
	root := t.TempDir()
	s := agenttest.TestServiceAt(t, root)
	ctx := context.Background()
	c, _ := s.Conversations.Create(ctx, "one", "", false)
	agenttest.SubmitTest(t, s, c.ID, "first", "steer")
	j := agenttest.NextJob(t, s, c.ID)
	state, _ := s.Execution.Begin(ctx, j)
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, c.ID, "survives restart", "queue")
	if err := s.Conversations.Stop(ctx, "one", c.ID, false); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(ctx, store.Config{DataRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	store, err := blob.New(ctx, reopened, config.Env{DataRoot: root, BlobBackend: "localfs", MaxFileBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	recovered := agent.New(reopened, store, nil, demo.Fixture{}, 2, s.Log)
	q := agenttest.QueueTest(t, recovered, c.ID)
	if !q.Paused || len(q.Messages) != 0 || len(q.Returned) != 1 {
		t.Fatalf("restart lost returned input: %+v", q)
	}
	claimed, err := recovered.Conversations.ChangeQueue(ctx, "one", c.ID, q.Returned[0], "take", q.Version, "claim")
	if err != nil || claimed.Withdrawn == nil || claimed.Withdrawn.Text != "survives restart" || len(claimed.Queue.Returned) != 0 {
		t.Fatalf("claim: %+v, %v", claimed, err)
	}
	if _, err := recovered.Conversations.ChangeQueue(ctx, "one", c.ID, q.Returned[0], "take", claimed.Queue.Version, "other"); !errors.Is(err, chats.ErrQueueChanged) {
		t.Fatalf("second claim accepted: %v", err)
	}
}

func TestStopClaimsReturnedInputsAtomically(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	manager, _ := agenttest.SupervisorTest(t, s)
	chat := agenttest.OrdinaryTest(t, s).ID
	agenttest.SubmitTest(t, s, chat, "delivered", "steer")
	j := agenttest.NextJob(t, s, chat)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	first := agenttest.SubmitTest(t, s, chat, "follow up", "queue")
	delegated := agenttest.DispatchTest(t, s, manager, sessiontools.Request{ID: chat, Text: "delegated"})
	second := agenttest.SubmitTest(t, s, chat, "steer", "steer")
	if err := s.Conversations.Stop(ctx, "one", chat, false, j.Turn); err != nil {
		t.Fatal(err)
	}
	later := agenttest.SubmitTest(t, s, chat, "after stop", "queue")
	q := agenttest.QueueTest(t, s, chat)
	if !reflect.DeepEqual(q.Returned, []string{first.MessageID, second.MessageID}) {
		t.Fatalf("wrong returned inputs: %+v", q)
	}
	type claim struct {
		request string
		result  chats.QueueChange
		err     error
	}
	done := make(chan claim, 2)
	for _, request := range []string{"tab-1", "tab-2"} {
		go func() {
			change, err := s.Conversations.ChangeQueue(ctx, "one", chat, "", "take_all", q.Version, request)
			done <- claim{request, change, err}
		}()
	}
	a, b := <-done, <-done
	if a.err != nil {
		a, b = b, a
	}
	if a.err != nil || !errors.Is(b.err, chats.ErrQueueChanged) || len(b.result.Returned) != 0 {
		t.Fatalf("concurrent claims: %+v, %+v", a, b)
	}
	got := a.result
	if len(got.Returned) != 2 || got.Returned[0].ID != first.MessageID || got.Returned[1].ID != second.MessageID ||
		len(got.Queue.Returned) != 0 || len(got.Queue.Messages) != 2 || got.Queue.Messages[0].ID != delegated.MessageID || got.Queue.Messages[1].ID != later.MessageID {
		t.Fatalf("split or misplaced claim: %+v", got)
	}
	retry, err := s.Conversations.ChangeQueue(ctx, "one", chat, "", "take_all", q.Version, a.request)
	if err != nil || !reflect.DeepEqual(got, retry) {
		t.Fatalf("claim replay: %+v, %v", retry, err)
	}
}

func TestFinishAndStopCannotCompleteTwice(t *testing.T) {
	for range 10 {
		s := agenttest.New(t)
		ctx := context.Background()
		c, _ := s.Conversations.Create(ctx, "one", "", false)
		agenttest.SubmitTest(t, s, c.ID, "first", "steer")
		j := agenttest.NextJob(t, s, c.ID)
		state, err := s.Execution.Begin(ctx, j)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Execution.Receive(ctx, j, state); err != nil {
			t.Fatal(err)
		}
		state.Final = "answer"
		state.Complete = true
		agenttest.SubmitTest(t, s, c.ID, "queued", "queue")
		var wg sync.WaitGroup
		wg.Go(func() {
			_, err := s.Execution.Complete(ctx, j, state)
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		})
		wg.Go(func() {
			if err := s.Conversations.Stop(ctx, "one", c.ID, false, j.Turn); err != nil {
				t.Error(err)
			}
		})
		wg.Wait()
		count, err := s.DB.Message.Query().Where(message.KeyEQ(chatlog.AnswerMessageKey(j.Turn))).Count(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if count > 1 {
			t.Fatal("duplicate answer")
		}
		q := agenttest.QueueTest(t, s, c.ID)
		if len(q.Messages)+len(q.Returned) != 1 || len(q.Messages) != count {
			t.Fatalf("finish/stop did not settle pending input exactly once: %+v", q)
		}
	}
}

func TestPausedQueueSteerResumesRemainingMessages(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	c, _ := s.Conversations.Create(ctx, "one", "", false)
	agenttest.SubmitTest(t, s, c.ID, "first", "steer")
	j := agenttest.NextJob(t, s, c.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, c.ID, "queued one", "queue")
	second := agenttest.SubmitTest(t, s, c.ID, "queued two", "queue")
	if err := s.Conversations.Stop(ctx, "one", c.ID, true); err != nil {
		t.Fatal(err)
	}
	q := agenttest.QueueTest(t, s, c.ID)
	result, err := s.Conversations.ChangeQueue(ctx, "one", c.ID, second.MessageID, "steer", q.Version)
	if err != nil {
		t.Fatal(err)
	}
	if result.Queue.Paused || len(result.Queue.Messages) != 1 {
		t.Fatalf("steer did not resume queue: %+v", result)
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.PromoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	got := agenttest.Transcript(t, s, c.ID)
	if got[len(got)-3] != "assistant:Demo reply: queued two" || got[len(got)-1] != "assistant:Demo reply: queued one" {
		t.Fatalf("steer did not go first: %v", got)
	}
}

func TestClearQueueAndSendRollsBackOnQuotaFailure(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	c, _ := s.Conversations.Create(ctx, "one", "", false)
	agenttest.SubmitTest(t, s, c.ID, "first", "steer")
	agenttest.SubmitTest(t, s, c.ID, "queued", "queue")
	if err := s.Conversations.Stop(ctx, "one", c.ID, true); err != nil {
		t.Fatal(err)
	}
	q := agenttest.QueueTest(t, s, c.ID)
	another, _ := s.Conversations.Create(ctx, "one", "", false)
	agenttest.SubmitTest(t, s, another.ID, "occupy slot", "steer")
	s.QuotaConcurrentTurns = 1
	_, err := s.Conversations.Submit(ctx, "one", c.ID, chats.SubmitInput{Text: "replacement", Mode: "steer", QueueAction: "clear", QueueVersion: q.Version})
	if !errors.Is(err, host.ErrBusy) {
		t.Fatalf("quota not enforced: %v", err)
	}
	after := agenttest.QueueTest(t, s, c.ID)
	if !reflect.DeepEqual(q, after) {
		t.Fatalf("failed send cleared queue: %+v", after)
	}
}

func TestUnknownToolOutcomePreventsQueueResume(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	c, _ := s.Conversations.Create(ctx, "one", "", false)
	agenttest.SubmitTest(t, s, c.ID, "first", "steer")
	j := agenttest.NextJob(t, s, c.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: "unknown", ToolName: "exec_command", Input: `{"cmd":"unknown"}`}}}}
	state.Effects = map[string]bool{"unknown": true}
	if err := s.Checkpoint.Save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	queued := agenttest.SubmitTest(t, s, c.ID, "next", "queue")
	if err := s.Conversations.Stop(ctx, "one", c.ID, true); err != nil {
		t.Fatal(err)
	}
	q := agenttest.QueueTest(t, s, c.ID)
	for _, action := range []string{"resume", "steer"} {
		if _, err := s.Conversations.ChangeQueue(ctx, "one", c.ID, queued.MessageID, action, q.Version); !errors.Is(err, host.ErrConfirmation) {
			t.Fatalf("unknown effect bypassed by %s: %v", action, err)
		}
	}
	if err := s.Conversations.ConfirmInterrupted(ctx, "one", c.ID, j.Turn); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.ChangeQueue(ctx, "one", c.ID, "", "resume", q.Version); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyMessageRetryDoesNotStartAnotherTurn(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	c, _ := s.Conversations.Create(ctx, "one", "", false)
	turn, err := s.Conversations.Send(ctx, "one", c.ID, "old request", "", "stable", "user")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	result, err := s.Conversations.Submit(ctx, "one", c.ID, chats.SubmitInput{Text: "old request", RequestID: "stable"})
	if err != nil || result.TurnID != turn || result.Status != "delivered" {
		t.Fatalf("legacy retry was not recognized: %+v %v", result, err)
	}
	count, err := s.DB.Client.Run.Query().Where(run.ConversationIDEQ(c.ID)).Count(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatal("legacy retry created an additional turn")
	}
	if _, err := s.Conversations.Submit(ctx, "one", c.ID, chats.SubmitInput{Text: "different", RequestID: "stable"}); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("legacy retry accepted different content: %v", err)
	}
}

func TestSubmissionByteLimitPreservesDraft(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	resident, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	for _, chat := range []string{agenttest.OrdinaryTest(t, s).ID, resident.ID} {
		agenttest.SubmitTest(t, s, chat, "first", "steer")
		limit := s.Blobs.Limits().MessageBytes
		for _, size := range []int{limit - 1, limit, limit + 1} {
			body := strings.Repeat("中", size/3) + strings.Repeat(" ", size%3)
			queued, err := s.Conversations.Submit(ctx, "one", chat, chats.SubmitInput{Text: body, Mode: "queue"})
			if size > limit {
				if !errors.Is(err, host.ErrInvalid) {
					t.Fatalf("over limit: %v", err)
				}
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			q := agenttest.QueueTest(t, s, chat)
			result, err := s.Conversations.ChangeQueue(ctx, "one", chat, queued.MessageID, "withdraw", q.Version)
			if err != nil || result.Withdrawn == nil || result.Withdrawn.Draft != body {
				t.Fatalf("draft did not round-trip at %d bytes: %v", size, err)
			}
		}
	}
}

func TestQueueReplayRestoresStoredComposerContent(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	c, err := s.Conversations.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	old := chats.Submission{
		ID: "withdrawn", Draft: "edit", Text: "instructions\nedit", ReplyTo: "first",
		Skills:              []chatlog.ComposerSkill{{Name: "Testing", Path: "/testing/SKILL.md"}},
		KnowledgeReferences: []chatlog.KnowledgeReference{{PageID: "wiki"}},
		Attachments:         []chatlog.MessageAttachment{{Name: "two"}, {Name: "one"}},
	}
	current := old
	current.ID = "current"
	current.ComposerContent = &composer.Content{Parts: []composer.Part{{Text: "before"}, {Wiki: &composer.Wiki{PageID: "wiki"}}, {Text: "after"}}}
	queued := old
	queued.ID = "queued"
	want := chats.QueueChange{Queue: chats.Queue{Version: 9, Paused: true, Messages: []chats.Submission{queued, {ID: "plain", Draft: "plain"}, current}}, Withdrawn: &old}
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	op := s.DB.QueueOperation.Create().SetConversationID(c.ID).SetRequestID("once").
		SetFingerprint("withdraw:withdrawn:8").SetResult(string(raw)).SaveX(ctx)
	content := &composer.Content{Parts: []composer.Part{
		{Skill: &composer.Skill{Name: "Testing", Path: "/testing/SKILL.md"}},
		{Wiki: &composer.Wiki{PageID: "wiki"}}, {Text: "edit"},
	}}
	want.Queue.Messages[0].ComposerContent = content
	want.Withdrawn.ComposerContent = content
	for range 2 {
		got, err := s.Conversations.ChangeQueue(ctx, "one", c.ID, old.ID, "withdraw", 8, "once")
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("replayed withdrawal = %+v, %v", got, err)
		}
	}
	if s.DB.QueueOperation.GetX(ctx, op.ID).Result != string(raw) || agenttest.QueueTest(t, s, c.ID).Version != 0 {
		t.Fatal("replay mutated stored results or the live queue")
	}
}

func TestMixedPendingInputsUseOneNextTurn(t *testing.T) {
	for _, afterTool := range []bool{false, true} {
		t.Run(fmt.Sprintf("afterTool=%t", afterTool), func(t *testing.T) {
			ctx := t.Context()
			s := agenttest.New(t)
			c := agenttest.OrdinaryTest(t, s)
			agenttest.SubmitTest(t, s, c.ID, "initial", "steer")
			j := agenttest.NextJob(t, s, c.ID)
			state, err := s.Execution.Begin(ctx, j)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.Execution.Receive(ctx, j, state); err != nil {
				t.Fatal(err)
			}
			for i, mode := range []string{"queue", "steer", "steer", "queue"} {
				agenttest.SubmitTest(t, s, c.ID, fmt.Sprintf("input-%d", i), mode)
			}
			q := agenttest.QueueTest(t, s, c.ID)
			if len(q.Messages) != 4 || q.Messages[1].Mode != "steer" || q.Messages[1].Sequence <= q.Messages[0].Sequence {
				t.Fatalf("queue: %+v", q)
			}
			if afterTool {
				in, err := s.Execution.Receive(ctx, j, state)
				if err != nil || len(in) != 2 || len(agenttest.QueueTest(t, s, c.ID).Messages) != 2 {
					t.Fatalf("steer: %d %v", len(in), err)
				}
				if _, err = s.Conversations.ChangeQueue(ctx, "one", c.ID, q.Messages[1].ID, "withdraw", q.Version); !errors.Is(err, chats.ErrQueueChanged) {
					t.Fatal("withdraw after delivery", err)
				}
			}
			if err = s.Execution.Finish(ctx, j, state, "completed", ""); err != nil {
				t.Fatal(err)
			}
			if err = s.Conversations.PromoteQueues(ctx); err != nil {
				t.Fatal(err)
			}
			next := agenttest.NextJob(t, s, c.ID)
			state, err = s.Execution.Begin(ctx, next)
			if err != nil {
				t.Fatal(err)
			}
			in, err := s.Execution.Receive(ctx, next, state)
			if err != nil || len(in) == 0 || len(agenttest.QueueTest(t, s, c.ID).Messages) != 0 {
				t.Fatalf("remaining inputs: %d %v", len(in), err)
			}
			rows := s.DB.Message.Query().Where(message.ConversationIDEQ(c.ID)).Order(ent.Asc(message.FieldID)).AllX(ctx)
			want := []int{0, 1, 2, 3}
			if afterTool {
				want = []int{1, 2, 0, 3}
			}
			if len(rows) != 5 {
				t.Fatalf("message count: %d", len(rows))
			}
			for i, n := range want {
				turn := next.Turn
				if afterTool && i < 2 {
					turn = j.Turn
				}
				if rows[i+1].Key != q.Messages[n].ID || rows[i+1].TurnID != turn {
					t.Fatalf("message %d: %v", i, rows[i+1])
				}
			}
		})
	}
}
