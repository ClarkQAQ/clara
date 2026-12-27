package agent

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/ent/cloud/submission"
	"clara/ent/cloud/turninput"
	"clara/internal/config"
	"clara/internal/relay"
	store "clara/internal/store/cloud"
	"clara/internal/testutil/postgresfixture"
	"clara/pkg/model"
)

func TestRunOrdinalAcrossContextFloorAndRegeneration(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var s *Service
			if backend == "postgres" {
				dsn := postgresfixture.DSN(t)
				cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}
				db, err := store.Initialize(ctx, store.Config{DataRoot: cfg.DataRoot, DatabaseURL: dsn})
				if err != nil {
					t.Fatal(err)
				}
				s = testServiceWithDatabase(t, db, cfg)
			} else {
				s = testService(t)
			}
			c := ordinaryTest(t, s)
			if err := s.DB.Conversation.UpdateOneID(c.ID).SetContextFloor(40).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			activity, stopActivity := s.DB.WatchAccountActivity("one")
			defer stopActivity()
			foreignActivity, stopForeign := s.DB.WatchAccountActivity("two")
			defer stopForeign()
			checkActivity := func(action string) {
				t.Helper()
				select {
				case <-activity:
				default:
					t.Fatalf("missing workspace notification after %s", action)
				}
				select {
				case <-foreignActivity:
					t.Fatalf("unexpected workspace notification for another account after %s", action)
				default:
				}
			}
			if err := s.SetPlanMode(ctx, "one", c.ID, true); err != nil {
				t.Fatal(err)
			}
			checkActivity("plan mode change")
			timeline, unwatch := s.DB.WatchTimeline(c.ID)
			defer unwatch()
			first := submitTest(t, s, c.ID, "ordinal 100%_literal", "steer")
			checkActivity("submission")
			select {
			case <-timeline:
			default:
				t.Fatal("committed submission did not wake the timeline")
			}
			current, err := s.DB.Client.Run.Get(ctx, first.TurnID)
			if err != nil || current.Sequence != 41 {
				t.Fatalf("first run above context floor: %v %v", current, err)
			}
			j := nextJob(t, s, c.ID)
			if state, err := s.begin(ctx, j); err != nil || state == nil {
				t.Fatalf("start run: %v %v", state, err)
			}
			checkActivity("run start")
			if err := s.run(ctx, j); err != nil {
				t.Fatal(err)
			}
			checkActivity("run completion")
			createDelivery := func(key, turn string, sequence int64) {
				t.Helper()
				if err := s.DB.ChannelDelivery.Create().SetID(key).SetTurnID(turn).SetBindingID("fixture").
					SetCredential([]byte{1}).SetBody("pending reply").SetReplyKey("").SetSequence(sequence).Exec(ctx); err != nil {
					t.Fatal(err)
				}
			}
			createDelivery("retired-delivery", first.TurnID, 1)
			createDelivery("unrelated-delivery", "different-run", 2)
			usage, err := readLatestContextUsage(ctx, s.DB.Client, c.ID)
			if err != nil || usage == nil || usage.RunID != first.TurnID {
				t.Fatalf("finished run was excluded by the context floor: %v %v", usage, err)
			}
			replacement, err := s.Regenerate(ctx, "one", c.ID, first.TurnID, "", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			checkActivity("regeneration")
			current, err = s.DB.Client.Run.Get(ctx, replacement)
			if err != nil || current.Sequence != 42 {
				t.Fatalf("regenerated run reused an ordinal: %v %v", current, err)
			}
			if _, err := s.DB.Client.Run.Get(ctx, first.TurnID); !ent.IsNotFound(err) {
				t.Fatalf("regenerated run retained the old run: %v", err)
			}
			if _, err := s.DB.ChannelDelivery.Get(ctx, "retired-delivery"); !ent.IsNotFound(err) {
				t.Fatalf("regenerated run retained its delivery: %v", err)
			}
			createDelivery("replacement-delivery", replacement, 3)
			if err := s.Stop(ctx, "one", c.ID, false); err != nil {
				t.Fatal(err)
			}
			checkActivity("run stop")
			if err := s.Delete(ctx, "one", c.ID, false); err != nil {
				t.Fatal(err)
			}
			checkActivity("conversation deletion")
			if _, err := s.DB.ChannelDelivery.Get(ctx, "replacement-delivery"); !ent.IsNotFound(err) {
				t.Fatalf("deleted conversation retained its delivery: %v", err)
			}
			if _, err := s.DB.ChannelDelivery.Get(ctx, "unrelated-delivery"); err != nil {
				t.Fatalf("unrelated delivery removed: %v", err)
			}
		})
	}
}

func TestRegenerateReplacesLatestRunAndModelContext(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	c, err := s.Create(ctx, "one", "\u6d4b\u8bd5", false)
	if err != nil {
		t.Fatal(err)
	}
	first := submitTest(t, s, c.ID, "prior prompt", "steer")
	if err := s.run(ctx, nextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	second, err := s.Submit(ctx, "one", c.ID, SubmitInput{Text: "latest prompt", ReplyTo: answerMessageKey(first.TurnID)})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.run(ctx, nextJob(t, s, c.ID)); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Message.Create().SetKey("old-file").SetConversationID(c.ID).SetTurnID(second.TurnID).
		SetRole("attachment").SetBody(`{"name":"old.txt","path":"/file.txt"}`).SetCreatedAt(now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Conversation.UpdateOneID(c.ID).SetQueuePaused(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	queued, err := s.Submit(ctx, "one", c.ID, SubmitInput{Text: "queued prompt", Mode: "queue", ReplyTo: answerMessageKey(second.TurnID)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Regenerate(ctx, "one", c.ID, first.TurnID, "", nil, nil); !errors.Is(err, ErrStaleRetry) {
		t.Fatalf("regenerated a historical turn: %v", err)
	}
	if _, err := s.Regenerate(ctx, "two", c.ID, second.TurnID, "", nil, nil); !ent.IsNotFound(err) {
		t.Fatalf("regenerated another account's turn: %v", err)
	}
	if _, err := s.Regenerate(ctx, "one", c.ID, second.TurnID, "", nil, nil); !errors.Is(err, ErrStaleRetry) {
		t.Fatalf("regenerated with a later queued message: %v", err)
	}
	if _, err := s.ChangeQueue(ctx, "one", c.ID, queued.MessageID, "remove", queueTest(t, s, c.ID).Version); err != nil {
		t.Fatal(err)
	}
	s.SelectModel = func(_ context.Context, _ *ent.Tx, _ string, alias, effort string) (string, error) {
		if alias != "selected-model" || effort != "high" {
			return "", relay.ErrModel
		}
		return alias, nil
	}
	if _, err := s.Regenerate(ctx, "one", c.ID, second.TurnID, "", &ModelSelection{Alias: "invalid"}, nil); !errors.Is(err, relay.ErrModel) {
		t.Fatalf("expected model selection error: %v", err)
	}
	countTest(t, 1, s.DB.Message.Query().Where(message.KeyEQ(answerMessageKey(second.TurnID))))
	if err := s.SetPlanMode(ctx, "one", c.ID, true); err != nil {
		t.Fatal(err)
	}

	replacement, err := s.Regenerate(ctx, "one", c.ID, second.TurnID, "", &ModelSelection{Alias: "selected-model", Effort: "high"}, nil)
	if err != nil || replacement == second.TurnID {
		t.Fatalf("regeneration returned %q: %v", replacement, err)
	}
	if got := nextJob(t, s, c.ID); got.turn != replacement || got.modelAlias != "selected-model" || got.effort != "high" || !got.plan {
		t.Fatalf("replacement settings: %+v", got)
	}
	countTest(t, 1, s.DB.Message.Query().Where(message.KeyEQ(second.MessageID), message.TurnIDEQ(replacement), message.ReplyToEQ(answerMessageKey(first.TurnID))))
	countTest(t, 1, s.DB.Submission.Query().Where(submission.KeyEQ(queued.MessageID), submission.StatusEQ(submission.StatusRemoved)))
	countTest(t, 0, s.DB.Message.Query().Where(message.KeyIn(answerMessageKey(second.TurnID), "old-file")))
	countTest(t, 0, s.DB.Event.Query().Where(event.TurnIDEQ(second.TurnID)))
	countTest(t, 1, s.DB.Event.Query().Where(event.ConversationIDEQ(c.ID), event.KindEQ(TimelineRegeneratedEvent)))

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
	if _, err := s.Regenerate(ctx, "one", c.ID, second.TurnID, "", nil, nil); !errors.Is(err, ErrStaleRetry) {
		t.Fatalf("stale request replaced a new reply: %v", err)
	}
}

func TestRegenerateStoppedAndFailedRunRejectsLaterQueue(t *testing.T) {
	for _, terminal := range []string{"queued-stop", "running-stop", "failed"} {
		t.Run(terminal, func(t *testing.T) {
			ctx := t.Context()
			s := testService(t)
			c, err := s.Create(ctx, "one", "\u6d4b\u8bd5", false)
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
				err = s.finish(ctx, j, state, "failed", "\u6d4b\u8bd5\u5931\u8d25")
			} else {
				err = s.Stop(ctx, "one", c.ID, false)
			}
			if err != nil {
				t.Fatal(err)
			}
			assertTarget := func(want string) {
				t.Helper()
				if err := s.DB.Read(ctx, func(tx *ent.Tx) error {
					current, err := ownedConversation(ctx, tx.Client(), "one", c.ID)
					if err != nil {
						return err
					}
					turn, reply, edit, err := RetryTarget(ctx, tx, current)
					if err == nil && (turn != want || reply != "" || (edit != nil) != (want != "")) {
						t.Errorf("target is %q %q, edit = %+v", turn, reply, edit)
					}
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
			assertTarget("")
			if _, err := s.Regenerate(ctx, "one", c.ID, first.TurnID, "", nil, nil); !errors.Is(err, ErrStaleRetry) {
				t.Fatalf("regenerated with a later queued message: %v", err)
			}
			if _, err := s.ChangeQueue(ctx, "one", c.ID, queued.MessageID, "withdraw", queueTest(t, s, c.ID).Version); err != nil {
				t.Fatal(err)
			}
			assertTarget(first.TurnID)
			replacement, err := s.Regenerate(ctx, "one", c.ID, first.TurnID, "", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			queue := queueTest(t, s, c.ID)
			if len(queue.Messages) != 0 {
				t.Fatalf("withdrawn message was queued again: %+v", queue)
			}
			countTest(t, 1, s.DB.TurnInput.Query().Where(turninput.TurnIDEQ(replacement), turninput.DeliveredEQ(false), turninput.HasMessageWith(message.KeyEQ(first.MessageID))))
			if err := s.run(ctx, nextJob(t, s, c.ID)); err != nil {
				t.Fatal(err)
			}
			got := transcript(t, s, c.ID)
			want := []string{"user:latest prompt", "assistant:Demo reply: latest prompt"}
			if !slices.Equal(got, want) {
				t.Fatalf("transcript = %v, want %v", got, want)
			}
		})
	}
}

func TestRegenerateStoppedRunPreservesInputAttachments(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	paths := []string{"/video.mp4", "/notes.txt"}
	for _, path := range paths {
		if err := s.Blobs.Write(ctx, "one", path, []byte(path), 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}
	const prompt = "\u67e5\u770b\u89c6\u9891\u548c\u6587\u4ef6"
	first, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: prompt, Paths: paths, Mode: "steer"})
	if err != nil {
		t.Fatal(err)
	}
	readMessages := func() []*ent.Message {
		t.Helper()
		rows, err := s.DB.Message.Query().Where(message.ConversationIDEQ(chat.ID)).Order(message.ByID()).All(ctx)
		if err != nil || len(rows) != 3 {
			t.Fatalf("messages = %+v, %v", rows, err)
		}
		return rows
	}
	original := readMessages()
	if original[0].Key != first.MessageID || original[0].Body != prompt {
		t.Fatalf("unexpected input message: %+v", original[0])
	}
	for index, row := range original[1:] {
		file, err := MessageFile(row)
		if err != nil || file == nil || file.SourcePath != paths[index] || row.SendKey != first.MessageID {
			t.Fatalf("unexpected attachment %d: %+v, %+v, %v", index, row, file, err)
		}
	}
	checkBatch := func(turnID string) {
		t.Helper()
		for index, row := range readMessages() {
			before := original[index]
			if row.TurnID != turnID || row.ID != before.ID || row.Key != before.Key || row.SendKey != before.SendKey ||
				row.Body != before.Body || !slices.Equal(row.Attachment, before.Attachment) {
				t.Fatalf("message %d after turn change = %+v, want turn %q and original message %+v", index, row, turnID, before)
			}
		}
	}
	stopRunningTurn := func(turnID string) {
		t.Helper()
		j := nextJob(t, s, chat.ID)
		state, err := s.begin(ctx, j)
		if err != nil {
			t.Fatal(err)
		}
		if input, err := s.receive(ctx, j, state); err != nil || len(input) != 1 {
			t.Fatalf("receiving input for %q: %d, %v", turnID, len(input), err)
		}
		if err := s.emitRunning(ctx, j, "text.delta", "\u6b63\u5728\u67e5\u770b"); err != nil {
			t.Fatal(err)
		}
		if err := s.Stop(ctx, "one", chat.ID, false, turnID); err != nil {
			t.Fatal(err)
		}
		if stopped, err := s.DB.Run.Get(ctx, turnID); err != nil || stopped.State != run.StateStopped {
			t.Fatalf("stopped run = %+v, %v", stopped, err)
		}
	}

	stopRunningTurn(first.TurnID)
	checkBatch(first.TurnID)
	replacement, err := s.Regenerate(ctx, "one", chat.ID, first.TurnID, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkBatch(replacement)
	stopRunningTurn(replacement)
	checkBatch(replacement)
}

func TestRegenerateWithEditKeepsAttachmentOnlyMessage(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	const path = "/notes.txt"
	if err := s.Blobs.Write(ctx, "one", path, []byte("attached notes"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	first, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Paths: []string{path}})
	if err != nil {
		t.Fatal(err)
	}
	original, err := s.DB.Message.Query().Where(message.KeyEQ(first.MessageID)).Only(ctx)
	if err != nil || len(original.Attachment) == 0 {
		t.Fatalf("attachment anchor: %v, %v", original, err)
	}
	if err := s.Stop(ctx, "one", chat.ID, false, first.TurnID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Regenerate(ctx, "one", chat.ID, first.TurnID, "", nil, &TurnInputEdit{MessageID: "other-input", Text: "edited"}); !errors.Is(err, ErrStaleRetry) {
		t.Fatalf("unrelated input accepted: %v", err)
	}
	replacement, err := s.Regenerate(ctx, "one", chat.ID, first.TurnID, "", nil, &TurnInputEdit{MessageID: first.MessageID, Text: "Explain the notes"})
	if err != nil {
		t.Fatal(err)
	}
	edited, err := s.DB.Message.Get(ctx, original.ID)
	if err != nil || edited.Key != original.Key || edited.TurnID != replacement || edited.Body != "Explain the notes" || !slices.Equal(edited.Attachment, original.Attachment) {
		t.Fatalf("edited input = %v, %v", edited, err)
	}
	language := &capturedPromptModel{}
	s.Model = language
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	text := promptLayerText(language.calls[0], model.MessageRoleUser)
	if strings.Count(text, "Explain the notes") != 1 || !strings.Contains(text, "notes.txt") {
		t.Fatalf("model received %q", text)
	}
}

func TestEditRegenerateRacesLaterQueue(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	first := submitTest(t, s, chat.ID, "Original input", "steer")
	if err := s.Stop(ctx, "one", chat.ID, false, first.TurnID); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	type retryResult struct {
		turn string
		err  error
	}
	edited := make(chan retryResult, 1)
	queued := make(chan error, 1)
	go func() {
		<-start
		turn, err := s.Regenerate(ctx, "one", chat.ID, first.TurnID, "", nil, &TurnInputEdit{MessageID: first.MessageID, Text: "Edited input"})
		edited <- retryResult{turn, err}
	}()
	go func() {
		<-start
		_, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "Later input", Mode: "queue"})
		queued <- err
	}()
	close(start)
	result := <-edited
	if err := <-queued; err != nil {
		t.Fatal(err)
	}
	wantTurn, wantBody := first.TurnID, "Original input"
	if result.err == nil {
		wantTurn, wantBody = result.turn, "Edited input"
	} else if !errors.Is(result.err, ErrStaleRetry) {
		t.Fatal(result.err)
	}
	root, err := s.DB.Message.Query().Where(message.KeyEQ(first.MessageID)).Only(ctx)
	if err != nil || root.TurnID != wantTurn || root.Body != wantBody {
		t.Fatalf("input for result %+v: %v, %v", result, root, err)
	}
	countTest(t, 1, s.DB.Submission.Query().Where(submission.ConversationIDEQ(chat.ID), submission.BodyEQ("Later input"), submission.StatusEQ(submission.StatusQueued)))
}

func TestRegenerateInheritedReplyUsesLocalBranchHistory(t *testing.T) {
	forEachBranchDatabase(t, checkRegenerateInheritedReplyUsesLocalBranchHistory)
}

func checkRegenerateInheritedReplyUsesLocalBranchHistory(t *testing.T, s *Service) {
	ctx := t.Context()
	source, err := s.Create(ctx, "one", "\u539f\u804a\u5929", false)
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
	branch, err := s.Branch(ctx, "one", source.ID, "", answerMessageKey(inherited.TurnID))
	if err != nil {
		t.Fatal(err)
	}
	reply := branchMessageKey(branch.ID, answerMessageKey(inherited.TurnID))
	input := branchMessageKey(branch.ID, inherited.MessageID)
	replacement, err := s.Regenerate(ctx, "one", branch.ID, "", reply, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	countTest(t, 1, s.DB.Message.Query().Where(message.KeyEQ(answerMessageKey(inherited.TurnID))))
	countTest(t, 1, s.DB.Message.Query().Where(message.TurnIDEQ(replacement), message.KeyEQ(input), message.DisplayGroupIDIsNil()))
	countTest(t, 0, s.DB.Message.Query().Where(message.KeyEQ(reply)))
	current, err := s.Get(ctx, "one", branch.ID)
	if err != nil {
		t.Fatal(err)
	}
	countTest(t, 1, s.DB.Message.Query().Where(message.IDEQ(current.BranchAfterMessageSequence), message.KeyEQ(input)))
	if err := s.Delete(ctx, "one", source.ID, false); err != nil {
		t.Fatal(err)
	}
	language := &capturedPromptModel{}
	s.Model = language
	if err := s.run(ctx, nextJob(t, s, branch.ID)); err != nil {
		t.Fatal(err)
	}
	text := promptLayerText(language.calls[0], model.MessageRoleUser)
	if !strings.Contains(text, "prior prompt") || !strings.Contains(text, strconv.Quote("#"+strconv.FormatInt(current.BranchAfterMessageSequence, 10))) || strings.Count(text, "\nbranch prompt\n") != 1 {
		t.Fatalf("replacement did not use branch messages: %q", text)
	}
}

func TestRegenerateInheritedReplyKeepsPriorFileOnlyTurn(t *testing.T) {
	forEachBranchDatabase(t, func(t *testing.T, s *Service) {
		ctx := t.Context()
		source := ordinaryTest(t, s)
		create := func(key, role, turn string) *ent.MessageCreate {
			return s.DB.Message.Create().SetConversationID(source.ID).SetKey(key).SetTurnID(turn).
				SetRole(role).SetBody(key).SetCreatedAt(1)
		}
		file := []byte(`{"name":"a.txt","path":"/a.txt"}`)
		create("prior", "user", "one").ExecX(ctx)
		create("keep", "assistant", "one").SetBody("").SetAttachment(file).ExecX(ctx)
		create("current", "user", "two").ExecX(ctx)
		create("input-file", "user", "two").SetSendKey("current").SetBody("").SetAttachment(file).ExecX(ctx)
		create("remove", "assistant", "two").SetBody("").SetAttachment(file).ExecX(ctx)
		create("reply", "assistant", "two").ExecX(ctx)
		branch, err := s.Branch(ctx, "one", source.ID, "", "")
		if err != nil {
			t.Fatal(err)
		}
		key := func(k string) string { return branchMessageKey(branch.ID, k) }
		turn, err := s.Regenerate(ctx, "one", branch.ID, "", key("reply"), nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		countTest(t, 2, s.DB.Message.Query().Where(message.KeyIn(key("prior"), key("keep")), message.TurnIDEQ(""), message.DisplayGroupIDNotNil()))
		countTest(t, 2, s.DB.Message.Query().Where(message.KeyIn(key("current"), key("input-file")), message.TurnIDEQ(turn), message.DisplayGroupIDIsNil()))
		countTest(t, 0, s.DB.Message.Query().Where(message.KeyIn(key("remove"), key("reply"))))
	})
}

func TestRegenerateConcurrentFileOnlyReply(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	c, err := s.Create(ctx, "one", "\u4ec5\u6587\u4ef6\u56de\u590d", false)
	if err != nil {
		t.Fatal(err)
	}
	first := submitTest(t, s, c.ID, "\u751f\u6210\u6587\u4ef6", "steer")
	j := nextJob(t, s, c.ID)
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Message.Create().SetKey("file-only").SetConversationID(c.ID).SetTurnID(j.turn).
		SetRole("attachment").SetBody(`{"name":"file.txt","path":"/file.txt"}`).SetCreatedAt(now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.finish(ctx, j, state, "completed", ""); err != nil {
		t.Fatal(err)
	}
	countTest(t, 0, s.DB.Message.Query().Where(message.TurnIDEQ(j.turn), message.RoleEQ("assistant")))
	// Upgraded copies and imported data may retain a delivered receipt as the
	// only record of delivery. It still identifies the same input message.
	if _, err := s.DB.TurnInput.Delete().Where(turninput.TurnIDEQ(j.turn), turninput.HasMessageWith(message.KeyEQ(first.MessageID))).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	finished := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			_, err := s.Regenerate(ctx, "one", c.ID, j.turn, "", nil, nil)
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
	countTest(t, 1, s.DB.Message.Query().Where(message.KeyEQ(first.MessageID), message.TurnIDEQ(replacement.turn)))
	countTest(t, 0, s.DB.Message.Query().Where(message.KeyEQ("file-only")))
	countTest(t, 1, s.DB.Event.Query().Where(event.ConversationIDEQ(c.ID), event.KindEQ(TimelineRegeneratedEvent)))
}

func TestRegenerateRejectsDeliveredSteeringAfterCompletion(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	c, err := s.Create(ctx, "one", "\u8ffd\u8865\u6d88\u606f", false)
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
	state.Final = "old reply"
	if err := s.finish(ctx, j, state, "completed", ""); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Regenerate(ctx, "one", c.ID, first.TurnID, "", nil, nil); !errors.Is(err, ErrStaleRetry) {
		t.Fatalf("regenerated an answer after steering was delivered: %v", err)
	}
	countTest(t, 2, s.DB.TurnInput.Query().Where(turninput.TurnIDEQ(first.TurnID), turninput.HasMessageWith(message.KeyIn(first.MessageID, steering.MessageID))))
}
