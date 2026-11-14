package agent

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/db/query"
	"clara-code/pkg/model"
)

func testProject(t *testing.T, s *Service, project string, workspace int64) query.SidebarGroup {
	t.Helper()
	ctx := t.Context()
	err := s.DB.Q.InsertSidebarGroup(ctx, query.InsertSidebarGroupParams{
		ID: project, AccountID: "one", Title: project, Icon: "folder", WorkspaceAccess: workspace,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Blobs.Scope(blob.ProjectInstructions).Write(ctx, "one", blob.ProjectInstructionsFile(project), []byte("project-instruction-fixture"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	result, err := readProject(ctx, s.DB.Q, "one", project)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestProjectConversationCreationAndMemory(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	private := testProject(t, s, "private", 1)
	second := testProject(t, s, "another", 1)
	create := func(project, request string) query.Conversation {
		t.Helper()
		chat, err := s.CreateInProject(ctx, "one", "", false, project, request)
		if err != nil || chat.GroupID != project {
			t.Fatalf("create project chat: %+v, %v", chat, err)
		}
		return chat
	}
	inside := create(private.ID, "stable-draft")
	if retry := create(private.ID, "stable-draft"); retry.ID != inside.ID {
		t.Fatal("retried project draft created a duplicate conversation")
	}
	if _, err := s.CreateInProject(ctx, "one", "", false, second.ID, "stable-draft"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("reused request for a different project: %v", err)
	}
	if _, err := s.CreateInProject(ctx, "two", "", false, private.ID, "foreign"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("foreign project create: %v", err)
	}
	branch, err := s.Branch(ctx, "one", inside.ID, "", "")
	if err != nil || branch.GroupID != private.ID {
		t.Fatalf("branch lost project: %+v, %v", branch, err)
	}

	ordinary := create("", "")
	for _, message := range []struct{ id, chat string }{
		{"outside", ordinary.ID}, {"sibling", branch.ID}, {"other-project", create(second.ID, "").ID},
	} {
		_, err := s.DB.ExecContext(ctx, "INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at) VALUES(?,?,'','user',?,0)", message.id, message.chat, message.id)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct {
		origin query.Conversation
		input  MessageSearch
		want   string
	}{
		{inside, MessageSearch{Scope: "all", Query: "sibling"}, "sibling"},
		{inside, MessageSearch{Scope: "all", Message: "outside"}, "outside"},
		{inside, MessageSearch{Owner: ordinary.ID, Around: 1}, "outside"},
		{inside, MessageSearch{Owner: branch.ID, After: 1, Channel: "web"}, "sibling"},
		{ordinary, MessageSearch{Scope: "all", Query: "outside"}, "outside"},
		{ordinary, MessageSearch{Scope: "all", Message: "sibling"}, "sibling"},
	} {
		page, err := s.Recall(ctx, "one", test.origin.ID, test.input)
		if err != nil {
			t.Fatal(err)
		}
		if test.want == "" && len(page.Messages) != 0 ||
			test.want != "" && (len(page.Messages) != 1 || page.Messages[0].ID != test.want) {
			t.Fatalf("recall %+v: %+v, want %q", test.input, page, test.want)
		}
	}
	if err := requireSharedMemory(ctx, s.DB.Q, "one", inside.ID); err != nil {
		t.Fatalf("resident cannot manage a project conversation: %v", err)
	}
}

func TestProjectWorkspaceInModelRequest(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	project := testProject(t, s, "isolated", 0)
	chat, err := s.CreateInProject(ctx, "one", "", false, project.ID, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	root := agentfs.ProjectRoot(project.ID)
	if err := s.Blobs.Scope(blob.Instructions).Write(ctx, "one", "/AGENTS.md", []byte("account-rule-marker"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	if err := s.Blobs.Scope(blob.Skills).Write(ctx, "one", "/personal/SKILL.md", []byte("account-skill-marker"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"/uploads/private.txt":       "account-file-marker",
		root + "/AGENTS.md":          "project-rule-marker",
		root + "/uploads/public.txt": "project-file-marker",
	} {
		if err := s.Blobs.Write(ctx, "one", name, []byte(body), 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "outside", Paths: []string{"/uploads/private.txt"}, RequestID: "outside"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("restricted project accepted account attachment: %v", err)
	}
	submission, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "project request", Paths: []string{root + "/uploads/public.txt"}, RequestID: "inside"})
	if err != nil {
		t.Fatal(err)
	}
	capture := &capturedPromptModel{}
	s.Model = capture
	if err := s.run(ctx, job{turn: submission.TurnID, account: "one", conversation: chat.ID, kind: "ordinary", cwd: "local:///"}); err != nil {
		t.Fatal(err)
	}
	if len(capture.calls) == 0 {
		t.Fatal("model was not invoked")
	}
	request := capture.calls[0]
	user := promptLayerText(request, model.MessageRoleUser)
	requirePromptText(t, user, "project-rule-marker", "project-instruction-fixture", "local:///mnt/space/uploads/public.txt")
	if strings.Contains(user, "account-rule-marker") || strings.Contains(user, "account-skill-marker") || promptTool(request, "skill") {
		t.Fatalf("private account context entered restricted project: %s", user)
	}
}

func TestProjectBoundaryRebuildsWorkingContext(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	supervisor, _ := supervisorTest(t, s)
	chat := ordinaryTest(t, s)
	project := testProject(t, s, "private-boundary", 0)
	oldContext := `[{"role":"user","content":[{"type":"text","text":"old-tool-result"}]}]`
	for _, fixture := range []struct {
		statement string
		args      []any
	}{
		{"UPDATE conversations SET queue_paused=1, seed=? WHERE id=?", []any{oldContext, chat.ID}},
		{"UPDATE agent_contexts SET history=?,prompt_window='{}' WHERE owner_id=?", []any{oldContext, chat.ID}},
		{"INSERT INTO turns(id,conversation_id,state,started_at,checkpoint) VALUES('old-turn',?,'completed',0,?)", []any{chat.ID, `{"History":` + oldContext + `}`}},
		{"INSERT INTO turns(id,conversation_id,state,started_at,checkpoint) VALUES('unknown-turn',?,'interrupted',0,?)", []any{chat.ID, `{"History":` + oldContext + `}`}},
		{`INSERT INTO messages(id,conversation_id,turn_id,role,body,attachments,created_at) VALUES('visible-input',?,'old-turn','user','visible-user','[{"path":"/secret.txt","name":"secret.txt"}]',0)`, []any{chat.ID}},
		{"INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at) VALUES('visible-delegation',?,'old-turn','clara','visible-task',1)", []any{chat.ID}},
		{"INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at,channel_id,channel_label) VALUES('visible-channel',?,'old-turn','channel','visible-external',2,'telegram-binding','Telegram')", []any{chat.ID}},
		{"INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at) VALUES('visible-answer',?,'old-turn','assistant','visible-answer',0)", []any{chat.ID}},
		{"INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at) VALUES('pending-input',?,'old-turn','user','pending-message',0)", []any{chat.ID}},
		{"INSERT INTO submissions(id,conversation_id,body,draft,mode,status,created_at) VALUES('pending-input',?,'pending-message','pending-message','queue','queued',0)", []any{chat.ID}},
		{"INSERT INTO goals(id,conversation_id,objective,state,summary,turn_budget,token_budget) VALUES('old-goal',?,'visible-goal','paused','old-goal-summary',5,0)", []any{chat.ID}},
	} {
		if _, err := s.DB.ExecContext(ctx, fixture.statement, fixture.args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Emit(ctx, chat.ID, "", "plan", `{"steps":[{"text":"old-plan"}]}`); err != nil {
		t.Fatal(err)
	}
	// Queue the delegation first, then restore the unacknowledged interruption.
	if _, err := s.DB.ExecContext(ctx, "UPDATE turns SET acknowledged=1 WHERE id='unknown-turn'"); err != nil {
		t.Fatal(err)
	}
	receipt := dispatchTest(t, s, supervisor, manageInput{ID: chat.ID, Text: "outside delegate"})
	if receipt.Status != "queued" {
		t.Fatalf("delegation fixture not queued: %+v", receipt)
	}
	if _, err := s.DB.ExecContext(ctx, "UPDATE turns SET acknowledged=0 WHERE id='unknown-turn'"); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		if _, err := q.MoveSidebarConversation(ctx, query.MoveSidebarConversationParams{GroupID: project.ID, AccountID: "one", ID: chat.ID}); err != nil {
			return err
		}
		return RebaseProjectContext(ctx, tx, chat.ID, project)
	}); err != nil {
		t.Fatal(err)
	}
	working, err := s.DB.Q.AgentWorkingContext(ctx, chat.ID)
	if err != nil || len(working.PromptWindow) != 0 {
		t.Fatalf("old prompt window was retained: %+v, %v", working, err)
	}
	history := string(working.History)
	for _, forbidden := range []string{"old-tool-result", "pending-message", "secret.txt"} {
		if strings.Contains(history, forbidden) {
			t.Fatalf("working context retained %q: %s", forbidden, history)
		}
	}
	requirePromptText(t, history, "visible-user", "visible-answer")
	countTest(t, s, 2, "SELECT count(*) FROM turns WHERE conversation_id=? AND checkpoint IS NULL", chat.ID)
	countTest(t, s, 1, "SELECT count(*) FROM turns WHERE id='unknown-turn' AND state='interrupted' AND acknowledged=0")
	countTest(t, s, 1, "SELECT count(*) FROM messages WHERE id='visible-input' AND instr(attachments,'secret.txt')>0")
	countTest(t, s, 1, "SELECT count(*) FROM delegations WHERE id=? AND status='pending'", receipt.ID)
	plan, err := s.DB.Q.AgentPlan(ctx, chat.ID)
	if err != nil || plan != "{}" {
		t.Fatalf("old plan was retained: %q, %v", plan, err)
	}
	goal, err := s.Goal(ctx, "one", chat.ID)
	if err != nil || goal.Objective != "visible-goal" || goal.Summary != "" || goal.State != "paused" {
		t.Fatalf("goal summary not cleared independently: %+v, %v", goal, err)
	}
	branch, err := s.Branch(ctx, "one", chat.ID, "", "visible-answer")
	if err != nil {
		t.Fatal(err)
	}
	if seed := string(branch.Seed); strings.Contains(seed, "old-tool-result") || strings.Contains(seed, "secret.txt") || !strings.Contains(seed, "visible-answer") {
		t.Fatalf("historical branch leaked old working data: %s", seed)
	}
	countTest(t, s, 1, "SELECT count(*) FROM messages WHERE id=? AND channel_id='telegram-binding' AND channel_label='Telegram'", branch.ID+":visible-channel")
	for _, rebuilt := range []struct {
		history []byte
		prefix  string
	}{{working.History, ""}, {branch.Seed, branch.ID + ":"}} {
		var history []model.Message
		if err := json.Unmarshal(rebuilt.history, &history); err != nil || len(history) != 4 {
			t.Fatalf("rebuilt history: %s: %v", rebuilt.history, err)
		}
		expectedModelInput{
			channel: "web", id: rebuilt.prefix + "visible-input", event: "user", timestamp: "1970-01-01T00:00:00Z", body: "visible-user",
		}.check(t, history[0])
		expectedModelInput{
			channel: "internal", id: rebuilt.prefix + "visible-delegation", event: "clara", timestamp: "1970-01-01T00:00:00.001Z", body: "visible-task",
		}.check(t, history[1])
		expectedModelInput{
			channel: "telegram-binding", id: rebuilt.prefix + "visible-channel", event: "channel", timestamp: "1970-01-01T00:00:00.002Z", body: "visible-external",
		}.check(t, history[2])
	}
}
