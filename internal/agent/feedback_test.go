package agent

import (
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"clara-cloud/internal/db/query"
)

func TestMessageFeedbackKeepsFirstSnapshot(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at,attachments,reply_to,question_quote) VALUES
		('prompt',?1,'turn','user','原始问题',10,'[{"name":"输入.txt","path":"/private"},"legacy"]','','引用'),
		('file',?1,'turn','attachment','{"name":"结果.txt","path":"/private"}',12,'[]','',''),
		('queued',?1,'another','user','排队输入',12,'[]','',''),
		('steer',?1,'turn','user','插话',9,'[]','',''),
		('reply',?1,'turn','assistant','原始回复',13,'[]','prompt',''),
		('future',?1,'another','assistant','后续回复',14,'[]','','')`, chat.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO submissions(id,conversation_id,body,mode,status,created_at) VALUES('queued',?,'排队输入','queue','queued',12)`, chat.ID); err != nil {
		t.Fatal(err)
	}
	var call int64
	err := s.DB.QueryRowContext(ctx, `INSERT INTO events(conversation_id,turn_id,kind,body,created_at) VALUES
		(?,'turn','tool.call','{"name":"read","category":"read","label":"输入.txt","detail":"工具输入","clipped":true}',11)
		RETURNING sequence`, chat.ID).Scan(&call)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO events(conversation_id,turn_id,kind,body,created_at) VALUES
		(?1,'turn','tool.result',json_object('call',?2,'status','completed','detail','工具输出'),12),
		(?1,'turn','tool','after_target',14),
		(?1,'another','tool','another_turn',11)`, chat.ID, call); err != nil {
		t.Fatal(err)
	}

	id, err := s.SetMessageFeedback(ctx, "one", chat.ID, "reply", feedbackPositive)
	if err != nil || id <= 0 {
		t.Fatalf("first feedback = %d, %v", id, err)
	}
	first, err := s.DB.Q.GetMessageFeedback(ctx, id)
	if err != nil || first.AccountID != "one" || first.ConversationID != chat.ID || first.ConversationTitle != chat.Title ||
		first.MessageID != "reply" || first.Feedback != feedbackPositive || first.CreatedAt <= 0 || first.CreatedAt != first.UpdatedAt {
		t.Fatalf("first record = %+v, %v", first, err)
	}
	params := query.ListMessageFeedbackSnapshotParams{FeedbackID: id, PageSize: 2}
	latest, err := s.DB.Q.ListMessageFeedbackSnapshot(ctx, params)
	if err != nil || len(latest) != 2 || latest[0].Position != 5 || latest[0].Kind != "message" ||
		!strings.Contains(latest[0].Body, `"text":"原始回复"`) || !strings.Contains(latest[0].Body, `"reply_to":"prompt"`) ||
		latest[1].Kind != "tool" || latest[1].TurnID != "turn" {
		t.Fatalf("latest snapshot = %+v, %v", latest, err)
	}
	params.BeforePosition = latest[1].Position
	olderParams := params
	olderParams.PageSize = 10
	older, err := s.DB.Q.ListMessageFeedbackSnapshot(ctx, olderParams)
	if err != nil || len(older) != 3 || !strings.Contains(older[0].Body, `"id":"steer"`) ||
		!strings.Contains(older[1].Body, `"attachment_names":["结果.txt"]`) || strings.Contains(older[1].Body, "/private") ||
		older[2].CreatedAt != 10 || !strings.Contains(older[2].Body, `"attachment_names":["输入.txt"]`) ||
		!strings.Contains(older[2].Body, `"question_quote":"引用"`) || strings.Contains(older[2].Body, "/private") {
		t.Fatalf("older snapshot = %+v, %v", older, err)
	}
	var tool struct {
		Name, Category, Label, Status, Input, Output string
		InputTruncated                               bool `json:"input_truncated"`
		OutputTruncated                              bool `json:"output_truncated"`
	}
	if err := json.Unmarshal([]byte(latest[1].Body), &tool); err != nil || tool.Name != "read" || tool.Category != "read" ||
		tool.Label != "输入.txt" || tool.Status != "completed" || tool.Input != "工具输入" || tool.Output != "工具输出" ||
		!tool.InputTruncated || tool.OutputTruncated {
		t.Fatalf("tool snapshot = %+v, %v", tool, err)
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE messages SET body='改写后的回复' WHERE id='reply'`); err != nil {
		t.Fatal(err)
	}
	previous := id
	for _, state := range []int64{feedbackNegative, feedbackNone, feedbackPositive} {
		revision, err := s.SetMessageFeedback(ctx, "one", chat.ID, "reply", state)
		if err != nil || revision <= previous {
			t.Fatalf("feedback %d revision = %d, %v", state, revision, err)
		}
		previous = revision
		if again, err := s.SetMessageFeedback(ctx, "one", chat.ID, "reply", state); err != nil || again != revision {
			t.Fatalf("duplicate feedback %d = %d, %v", state, again, err)
		}
		var current, storedRevision, disliked int64
		if err := s.DB.QueryRowContext(ctx, `SELECT feedback,feedback_revision,disliked FROM messages WHERE id='reply'`).Scan(&current, &storedRevision, &disliked); err != nil ||
			current != state || storedRevision != revision || disliked != flag(state == feedbackNegative) {
			t.Fatalf("message feedback = %d/%d/%d, %v", current, storedRevision, disliked, err)
		}
		var raw string
		if err := s.DB.QueryRowContext(ctx, `SELECT body FROM events WHERE sequence=? AND kind='feedback'`, revision).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var event feedbackEvent
		if err := json.Unmarshal([]byte(raw), &event); err != nil || event != (feedbackEvent{ID: "reply", Feedback: state, Disliked: state == feedbackNegative}) {
			t.Fatalf("feedback event = %+v, %v", event, err)
		}
		entries, err := s.DB.Q.ListMessageFeedback(ctx, query.ListMessageFeedbackParams{Feedback: state, AccountID: "one", From: first.CreatedAt, PageSize: 2})
		if err != nil || len(entries) != 1 || entries[0].ID != id || entries[0].CreatedAt != first.CreatedAt || entries[0].UpdatedAt < first.UpdatedAt {
			t.Fatalf("filtered feedback %d = %+v, %v", state, entries, err)
		}
	}
	params.BeforePosition = 0
	unchanged, err := s.DB.Q.ListMessageFeedbackSnapshot(ctx, params)
	if err != nil || !reflect.DeepEqual(unchanged, latest) {
		t.Fatalf("snapshot changed = %+v, %v", unchanged, err)
	}
	countTest(t, s, 4, `SELECT count(*) FROM events WHERE kind='feedback'`)
}

func TestMessageFeedbackSurvivesRegenerationAndChatDeletion(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	turn := submitTest(t, s, chat.ID, "保留原回复", "steer")
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	reply := turn.TurnID + ":answer"
	id, err := s.SetMessageFeedback(ctx, "one", chat.ID, reply, feedbackNegative)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Regenerate(ctx, "one", chat.ID, turn.TurnID, "", nil); err != nil {
		t.Fatal(err)
	}
	countTest(t, s, 0, `SELECT count(*) FROM messages WHERE id=?`, reply)
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, "one", chat.ID, false); err != nil {
		t.Fatal(err)
	}
	entry, err := s.DB.Q.GetMessageFeedback(ctx, id)
	if err != nil || entry.Feedback != feedbackNegative {
		t.Fatalf("feedback after deletion = %+v, %v", entry, err)
	}
	items, err := s.DB.Q.ListMessageFeedbackSnapshot(ctx, query.ListMessageFeedbackSnapshotParams{FeedbackID: id, PageSize: 50})
	if err != nil || len(items) < 2 || !strings.Contains(items[0].Body, `"id":"`+reply+`"`) {
		t.Fatalf("snapshot after deletion = %+v, %v", items, err)
	}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM account_owners WHERE id='one'`); err != nil {
		t.Fatal(err)
	}
	countTest(t, s, 0, `SELECT count(*) FROM message_feedback WHERE id=?`, id)
	countTest(t, s, 0, `SELECT count(*) FROM message_feedback_snapshot_items WHERE feedback_id=?`, id)
}

func TestConcurrentMessageFeedbackKeepsLatestRevision(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at)
		VALUES('reply',?,'','assistant','原始回复',1)`, chat.ID); err != nil {
		t.Fatal(err)
	}
	type result struct {
		feedback int64
		revision int64
		err      error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for _, feedback := range []int64{feedbackPositive, feedbackNegative} {
		go func() {
			<-start
			revision, err := s.SetMessageFeedback(ctx, "one", chat.ID, "reply", feedback)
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
	target, err := s.DB.Q.AgentFeedbackTarget(ctx, query.AgentFeedbackTargetParams{MessageID: "reply", ConversationID: chat.ID})
	if err != nil || target.Feedback != last.feedback || target.FeedbackRevision != last.revision {
		t.Fatalf("committed feedback = %+v, %v, want %+v", target, err, last)
	}
	entries, err := s.DB.Q.ListMessageFeedback(ctx, query.ListMessageFeedbackParams{Feedback: -1, PageSize: 2})
	if err != nil || len(entries) != 1 || entries[0].ID != first.revision || entries[0].Feedback != last.feedback {
		t.Fatalf("concurrent feedback entries = %+v, %v", entries, err)
	}
	countTest(t, s, 1, `SELECT count(*) FROM message_feedback_snapshot_items WHERE feedback_id=?`, first.revision)
}

func TestMessageFeedbackAuthorizationAndRollback(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	temporary, err := s.CreateTemporaryConversation(ctx, "one", "临时对话", "")
	if err != nil {
		t.Fatal(err)
	}
	resident, err := s.Create(ctx, "one", "Clara", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at) VALUES
		('reply',?1,'','assistant','回复',1),('user',?1,'','user','提问',1),
		('temporary',?2,'','assistant','临时回复',1),('resident',?3,'','assistant','常驻回复',1)`, chat.ID, temporary.ID, resident.ID); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		account, conversation, message string
		feedback                       int64
		want                           error
	}{
		{"two", chat.ID, "reply", feedbackPositive, sql.ErrNoRows},
		{"one", chat.ID, "user", feedbackPositive, sql.ErrNoRows},
		{"one", resident.ID, "resident", feedbackPositive, sql.ErrNoRows},
		{"one", temporary.ID, "temporary", feedbackPositive, ErrTemporaryConversation},
		{"one", chat.ID, "reply", 99, ErrInvalid},
	} {
		if revision, err := s.SetMessageFeedback(ctx, test.account, test.conversation, test.message, test.feedback); revision != 0 || !errors.Is(err, test.want) {
			t.Fatalf("feedback for %s/%s = %d, %v, want %v", test.account, test.message, revision, err, test.want)
		}
	}
	if _, err := s.SetLocked(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetMessageFeedback(ctx, "one", chat.ID, "reply", feedbackPositive); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked feedback = %v", err)
	}
	if _, err := s.SetLocked(ctx, "one", chat.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `CREATE TRIGGER block_snapshot BEFORE INSERT ON message_feedback_snapshot_items
		BEGIN SELECT RAISE(ABORT, 'snapshot test failure'); END`); err != nil {
		t.Fatal(err)
	}
	if revision, err := s.SetMessageFeedback(ctx, "one", chat.ID, "reply", feedbackNegative); revision != 0 || err == nil || !strings.Contains(err.Error(), "snapshot test failure") {
		t.Fatalf("failed snapshot = %d, %v", revision, err)
	}
	countTest(t, s, 1, `SELECT count(*) FROM messages WHERE id='reply' AND feedback=0 AND feedback_revision=0 AND disliked=0`)
	countTest(t, s, 0, `SELECT count(*) FROM message_feedback`)
	countTest(t, s, 0, `SELECT count(*) FROM events WHERE kind='feedback'`)
}
