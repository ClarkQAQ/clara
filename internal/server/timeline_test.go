package server

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/auth"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"connectrpc.com/connect"
)

func TestTimelineScopesProcessToMessagePage(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	accounts := auth.Service{DB: database, Config: config.Env{Registration: true, SessionTTL: time.Hour}}
	owner, err := accounts.Register(ctx, "owner@example.test", "timeline-owner-password")
	if err != nil {
		t.Fatal(err)
	}
	member, err := accounts.Register(ctx, "member@example.test", "timeline-member-password")
	if err != nil {
		t.Fatal(err)
	}
	ownerToken, err := accounts.Issue(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	memberToken, err := accounts.Issue(ctx, member.ID)
	if err != nil {
		t.Fatal(err)
	}
	agents := agent.New(database, nil, nil, nil, 1, slog.Default())
	app := Server{Auth: accounts, Agents: agents, Log: slog.Default()}
	chat, err := agents.Create(ctx, owner.ID, "时间线", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agents.DB.ExecContext(ctx, `INSERT INTO runs(id,conversation_id,state,started_at,finished_at,plan_mode)
	VALUES('legacy',?,'completed',10,40,NULL),('current',?,'running',100,0,1)`, chat.ID, chat.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := agents.DB.ExecContext(ctx, `INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at)
	VALUES('legacy-answer',?,'legacy','assistant','旧回复',40)`, chat.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := agents.DB.ExecContext(ctx, `WITH RECURSIVE numbers(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM numbers WHERE n<500)
	INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at)
	SELECT 'copy-'||n,?,'','user','分支历史',n+40 FROM numbers`, chat.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := agents.DB.ExecContext(ctx, `INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at)
	VALUES('current-input',?,'current','user','当前请求',541)`, chat.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := agents.DB.ExecContext(ctx, `INSERT INTO events(conversation_id,turn_id,kind,body,created_at)
	VALUES(?,'legacy','state','running',20),(?,'legacy','tool','legacy_tool',30),
	(?,'legacy','reasoning.summary','历史摘要',35),(?,'current','state','running',110)`, chat.ID, chat.ID, chat.ID, chat.ID); err != nil {
		t.Fatal(err)
	}
	call, err := agents.DB.ExecContext(ctx, `INSERT INTO events(conversation_id,turn_id,kind,body,created_at)
	VALUES(?,'current','tool.call','{"name":"read","category":"read","detail":"完整工具参数","status":"running"}',120)`, chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	sequence, err := call.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agents.DB.ExecContext(ctx, `INSERT INTO events(conversation_id,turn_id,kind,body,created_at)
	VALUES(?,'current','tool.result',json_object('call',?,'detail','完整工具结果','status','completed'),130)`, chat.ID, sequence); err != nil {
		t.Fatal(err)
	}
	if _, err := agents.DB.ExecContext(ctx, `INSERT INTO events(conversation_id,turn_id,kind,body,created_at)
 VALUES(?,'current','reasoning.text','当前思考',140)`, chat.ID); err != nil {
		t.Fatal(err)
	}
	getPage := func(before int64) *v1.GetTimelineResponse {
		t.Helper()
		req := connect.NewRequest(&v1.GetTimelineRequest{Id: chat.ID, Before: before})
		req.Header().Set("Authorization", "Bearer "+ownerToken)
		res, err := app.GetTimeline(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg
	}
	latest := getPage(0)
	if !latest.HasOlder || len(latest.Messages) != 500 || len(latest.Turns) != 1 || len(latest.Process) != 3 {
		t.Fatalf("unexpected recent page: messages=%d turns=%d events=%d", len(latest.Messages), len(latest.Turns), len(latest.Process))
	}
	if turn := latest.Turns[0]; turn.Mode != v1.TurnMode_TURN_MODE_PLAN || turn.StartedAt != 110 || turn.FinishedAt != 0 {
		t.Fatalf("invalid timing or mode: %v", turn)
	}
	if summary := latest.Process[0]; summary.Text != "" || summary.Tool.GetCallSequence() != sequence {
		t.Fatalf("tool details leaked or summary absent: %v", summary)
	}
	if event := latest.Process[2]; event.Kind != "reasoning.text" || event.Text != "当前思考" {
		t.Fatalf("missing reasoning: %v", event)
	}
	old := getPage(latest.Messages[0].Sequence)
	if old.HasOlder || len(old.Turns) != 1 || old.Turns[0].Mode != v1.TurnMode_TURN_MODE_UNSPECIFIED ||
		old.Turns[0].StartedAt != 20 || old.Turns[0].FinishedAt != 40 || len(old.Process) != 2 ||
		old.Process[0].Text != "legacy_tool" || old.Process[1].Kind != "reasoning.summary" || old.Process[1].Text != "历史摘要" {
		t.Fatalf("legacy page lost process data: %v", old)
	}
	details := func(token string) (*connect.Response[v1.GetToolCallDetailsResponse], error) {
		req := connect.NewRequest(&v1.GetToolCallDetailsRequest{Id: chat.ID, CallSequence: sequence})
		req.Header().Set("Authorization", "Bearer "+token)
		return app.GetToolCallDetails(ctx, req)
	}
	detail, err := details(ownerToken)
	if err != nil || detail.Msg.Output != "完整工具结果" || detail.Msg.Input != "完整工具参数" || detail.Msg.Status != "completed" {
		t.Fatalf("tool details: %v %v", detail, err)
	}
	if _, err := details(memberToken); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("cross-account tool lookup returned %v", err)
	}
}

func TestPendingQuestionSurvivesTimelinePagination(t *testing.T) {
	ctx := t.Context()
	database, err := db.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	accounts := auth.Service{DB: database, Config: config.Env{Registration: true, SessionTTL: time.Hour}}
	register := func(email string) (string, string) {
		t.Helper()
		account, err := accounts.Register(ctx, email, "timeline-question-password")
		if err != nil {
			t.Fatal(err)
		}
		token, err := accounts.Issue(ctx, account.ID)
		if err != nil {
			t.Fatal(err)
		}
		return account.ID, token
	}
	owner, token := register("owner@question.test")
	_, foreign := register("foreign@question.test")
	agents := agent.New(database, nil, nil, nil, 1, slog.Default())
	app := Server{Auth: accounts, Agents: agents, Log: slog.Default()}
	chat, err := agents.Create(ctx, owner, "旧问题", false)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := agents.DB.ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO turns(id,conversation_id,state,started_at,finished_at,plan_mode) VALUES('ask',?,'completed',1,2,0)`, chat.ID)
	exec(`INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at) VALUES('ask-input',?,'ask','user','请提问',1)`, chat.ID)
	exec(`INSERT INTO events(conversation_id,turn_id,kind,body,created_at)
		VALUES(?,'ask','question.async','[{"id":"color","text":"选什么颜色？"}]',1)`, chat.ID)
	exec(`INSERT INTO question_waits(sequence,turn_id,conversation_id,call_id,deadline_ms)
		SELECT sequence,turn_id,conversation_id,'tool-call',2 FROM events WHERE conversation_id=? AND kind='question.async'`, chat.ID)
	exec(`WITH RECURSIVE history(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM history WHERE n<500)
		INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at) SELECT 'later-'||n,?,'','user','后来的消息',2+n FROM history`, chat.ID)
	page := func(before int64) *v1.GetTimelineResponse {
		t.Helper()
		value, err := app.GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: chat.ID, Before: before}, token))
		if err != nil {
			t.Fatal(err)
		}
		return value.Msg
	}
	latest := page(0)
	if len(latest.Messages) != 500 || len(latest.Process) != 0 || len(latest.PendingQuestions) != 1 {
		t.Fatalf("latest page did not include the pending question independently: %v", latest.PendingQuestions)
	}
	question := latest.PendingQuestions[0]
	if question.Kind != "question.async" || question.TurnId != "ask" || question.Sequence > latest.Cursor {
		t.Fatalf("unexpected pending question: %v", question)
	}
	older := page(latest.Messages[0].Sequence)
	if len(older.PendingQuestions) != 0 || len(older.Process) != 1 || older.Process[0].Sequence != question.Sequence {
		t.Fatalf("older page scoped the question incorrectly: process=%v pending=%v", older.Process, older.PendingQuestions)
	}
	answer := &v1.AnswerQuestionRequest{Id: chat.ID, TurnId: question.TurnId, QuestionSequence: question.Sequence, Answers: map[string]string{"color": "  蓝色\n和绿色  "}}
	if _, err := app.AnswerQuestion(ctx, preferenceRequest(answer, foreign)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("foreign answer returned %v", err)
	}
	for range 2 {
		if _, err := app.AnswerQuestion(ctx, preferenceRequest(answer, token)); err != nil {
			t.Fatal(err)
		}
	}
	latest = page(0)
	if len(latest.PendingQuestions) != 0 {
		t.Fatalf("answered question is still pending: %v", latest.PendingQuestions)
	}
	var matches int
	for _, message := range latest.Messages {
		if message.QuestionQuote == "选什么颜色？" && message.Text == answer.Answers["color"] && message.Role == "user" {
			matches++
		}
	}
	if matches != 1 {
		t.Fatalf("found %d quoted answer messages, want one", matches)
	}
}
