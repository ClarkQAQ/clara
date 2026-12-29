package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"clara/pkg/appwire"
	"clara/pkg/core/prompt"
	modelapi "clara/pkg/model"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"clara/internal/setting"
	session "clara/internal/store/code"
)

func TestMCPToolsFromHTTP(t *testing.T) {
	server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	type echo struct {
		Text string `json:"text"`
	}
	sdk.AddTool(server, &sdk.Tool{Name: "echo", Description: "Echo input", Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}},
		func(_ context.Context, _ *sdk.CallToolRequest, input echo) (*sdk.CallToolResult, echo, error) {
			return nil, input, nil
		})
	endpoint := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, nil))
	defer endpoint.Close()

	var catalog []modelapi.Tool
	model := fixtureModel{reply: func(call modelapi.Call) (*modelapi.Response, error) {
		if catalog == nil {
			catalog = call.Tools
		} else if !reflect.DeepEqual(catalog, call.Tools) {
			return nil, fmt.Errorf("MCP catalog changed between requests")
		}
		for _, message := range call.Prompt[prompt.ActiveTurn(call.Prompt):] {
			if message.Role == modelapi.MessageRoleTool {
				body, _ := json.Marshal(message)
				if !strings.Contains(string(body), "MCP probe") {
					return nil, fmt.Errorf("tool result %s", body)
				}
				return demoText("MCP worked."), nil
			}
		}
		return toolReply("mcp__fixture_server__echo", echo{Text: "MCP probe"}, 1), nil
	}}
	initial, host := testHost(t, t.TempDir(), model)
	host.Config.Tools.DefaultTimeoutSeconds = 7
	host.Config.Tools.Timeouts = map[string]int{"mcp__fixture_server__echo": 11, "mcp__fixture-server__list_resources": 13}
	host.Config.MCP = map[string]setting.MCP{
		"fixture-server": {URL: endpoint.URL, Required: true, ToolTimeoutSec: 17},
		"bad":            {URL: endpoint.URL, Command: "invalid-conflict"},
	}
	space := initial.Workspace
	store := session.New(host.Config.Home, session.Meta{Project: space.Root, Cwd: space.Cwd, Model: "fixture"})
	conversation, err := host.Open(t.Context(), space, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conversation.Close()
	remote := conversation.mcp.ServerTools("fixture-server")
	for _, item := range conversation.configureTools(remote, setting.Model{}) {
		if item.Info().Timeout != 17*time.Second {
			t.Fatalf("MCP deadline %s: %v", item.Info().Name, item.Info().Timeout)
		}
	}
	initial.Host.Config.Tools = host.Config.Tools
	for _, item := range initial.configureTools(remote, setting.Model{}) {
		want := 7 * time.Second
		if item.Info().Name == "mcp__fixture_server__echo" {
			want = 11 * time.Second
		}
		if item.Info().Timeout != want {
			t.Fatalf("MCP deadline without a server override for %s: %v, want %v", item.Info().Name, item.Info().Timeout, want)
		}
	}
	statuses := conversation.MCPStatuses()
	if len(statuses) != 2 || statuses[0].OK || !statuses[1].OK || statuses[1].ToolCount != 1 {
		t.Fatalf("MCP statuses %+v", statuses)
	}
	for _, mode := range []prompt.Mode{prompt.Execute, prompt.Plan} {
		if result := finish(t, conversation, mode, "Call MCP.").Response.Content.Text(); result != "MCP worked." {
			t.Fatalf("MCP response in %s: %q", mode, result)
		}
	}
}

func TestReviewChangesAreReadOnlyAndCoverWorktree(t *testing.T) {
	root := t.TempDir()
	repo := initTestGit(t, root)
	writeTestFile(t, root, "tracked.txt", "staged change\n")
	stageTestFiles(t, repo, "tracked.txt")
	writeTestFile(t, root, "tracked.txt", "unstaged change\n")
	writeTestFile(t, root, "untracked.txt", "new file\n")
	kinds := []string{"staged", "unstaged", "untracked"}
	expect := []string{"+staged change", "+unstaged change", "untracked.txt"}
	model := fixtureModel{reply: func(call modelapi.Call) (*modelapi.Response, error) {
		policy := contextText(call.Prompt)
		if !strings.Contains(policy, "Current mode: review") || strings.Contains(policy, "<proposed_plan>") {
			return nil, fmt.Errorf("review inherited planning instructions")
		}
		if !strings.Contains(policy, "tools.review_changes") || strings.Contains(policy, "# Command workflow") || strings.Contains(policy, "tools.clara__subagent__spawn") {
			return nil, fmt.Errorf("review policy disagrees with read-only script tools")
		}
		for _, tool := range call.Tools {
			switch tool.GetName() {
			case "shell", "edit", "write":
				return nil, fmt.Errorf("review exposed %s", tool.GetName())
			}
		}
		var results []modelapi.Message
		for _, message := range call.Prompt {
			if message.Role == modelapi.MessageRoleTool {
				results = append(results, message)
			}
		}
		i := len(results)
		if i > 0 {
			body, _ := json.Marshal(results[i-1])
			if !strings.Contains(string(body), expect[i-1]) {
				return nil, fmt.Errorf("%s result %s", kinds[i-1], body)
			}
		}
		if i == len(kinds) {
			return demoText("Review completed."), nil
		}
		return toolReply("review_changes", map[string]string{"kind": kinds[i]}, i), nil
	}}
	c, _ := testHost(t, root, model)
	run, err := c.Start(t.Context(), prompt.Execute, "/review", true)
	if err != nil {
		t.Fatal(err)
	}
	result, err := run.Wait(t.Context())
	if err != nil || result.Response.Content.Text() != "Review completed." {
		t.Fatalf("review %v, %v", result, err)
	}
}

func TestSteeringFollowupAndQuestion(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	model := fixtureModel{reply: func(call modelapi.Call) (*modelapi.Response, error) {
		payload, _ := json.Marshal(call.Prompt)
		data := string(payload)
		if strings.Contains(data, "steer answer") && strings.Contains(data, "follow-up answer") {
			images := 0
			for _, message := range call.Prompt {
				for _, part := range message.Content {
					if _, ok := modelapi.AsMessagePart[modelapi.FilePart](part); ok {
						images++
					}
				}
			}
			if images != 2 {
				return nil, fmt.Errorf("queued image inputs missing: %d", images)
			}
			return demoText("Both inputs accepted."), nil
		}
		for _, message := range call.Prompt {
			if message.Role == modelapi.MessageRoleTool {
				if !strings.Contains(data, "steer answer") {
					close(entered)
					select {
					case <-release:
					case <-t.Context().Done():
						return nil, t.Context().Err()
					}
				} else if !strings.Contains(data, "send_user_message_question_reply") {
					return nil, fmt.Errorf("missing structured answer")
				}
				return demoText("Question answered."), nil
			}
		}
		return toolReply("request_user_input_async", map[string]any{"questions": []map[string]any{
			{"id": "first", "text": "Pick an option", "options": []string{"option 1", "option 2"}},
		}}, 1), nil
	}}
	c, _ := testHost(t, t.TempDir(), model)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	run, err := c.Start(ctx, prompt.Execute, "Ask me something.", false)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
		pending := c.Store.PendingQuestions()
		if len(pending) != 1 || pending[0].Sync {
			t.Fatalf("pending: %v", pending)
		}
		if counts := c.Store.Meta().Questions; counts == nil || counts.Async != 1 || counts.Blocking != 0 {
			t.Fatalf("pending summary: %+v", counts)
		}
		if err := run.Steer(pending[0].Answer(map[string]string{"first": "option 1"})); err != nil {
			t.Fatal(err)
		}
		for _, input := range []struct {
			name, text string
			follow     bool
		}{{"steer.png", "steer answer", false}, {"follow.png", "follow-up answer", true}} {
			item, err := AttachBytes(ctx, c.Host.Config.Home, input.name, imageFixture(t), c.Host.Config.Images)
			if err != nil {
				t.Fatal(err)
			}
			if accepted, err := c.QueueAttachments(ctx, run, input.text, input.follow, []session.Attachment{item}); err != nil || !accepted {
				t.Fatal(err)
			}
		}
		close(release)
	case <-ctx.Done():
		t.Fatal("expected a user question")
	}
	result, err := run.Wait(ctx)
	if err != nil || result.Response.Content.Text() != "Both inputs accepted." {
		t.Fatalf("follow-up %v, %v", result, err)
	}
	if counts := c.Store.Meta().Questions; counts == nil || counts.Async != 0 {
		t.Fatalf("stale summary: %+v", counts)
	}
	hits, err := c.Search(ctx, appwire.SearchQuery{Query: "Pick an option", Occurrences: true})
	if err != nil || len(hits.Matches) == 0 {
		t.Fatalf("missing question: %+v, %v", hits, err)
	}
	question, err := c.ReadMessages(ctx, appwire.MessageQuery{Anchor: hits.Matches[0].Position()})
	if err != nil || question.Message.Kind != "question" || len(question.Message.QuestionItemIDs) != 1 || question.Next == nil {
		t.Fatalf("question: %+v, %v", question, err)
	}
	reply, err := c.ReadMessages(ctx, appwire.MessageQuery{Anchor: *question.Next})
	if err != nil || reply.Message.Text != "Question answered." || reply.Next == nil {
		t.Fatalf("in-flight reply: %+v, %v", reply, err)
	}
	answer, err := c.ReadMessages(ctx, appwire.MessageQuery{Anchor: *reply.Next})
	if err != nil || answer.Message.Kind != "answer" || !reflect.DeepEqual(answer.Message.QuestionItemIDs, question.Message.QuestionItemIDs) ||
		!strings.Contains(answer.Message.Text, "option 1") || strings.Contains(answer.Message.Text, "send_user_message_question_reply") {
		t.Fatalf("answer: %+v, %v", answer, err)
	}
	for _, label := range []string{"steer answer", "follow-up answer"} {
		page, err := c.Search(ctx, appwire.SearchQuery{Query: label, Occurrences: true})
		if err != nil || len(page.Matches) != 1 || page.Matches[0].Role != "user" {
			t.Fatalf("queued input: %+v, %v", page, err)
		}
	}
}

func TestQueuedInputDisplayRecordedOnce(t *testing.T) {
	c, _ := testHost(t, t.TempDir(), DemoModel{})
	run, err := c.Start(t.Context(), prompt.Execute, "initial", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	accepted, err := c.QueueInput(t.Context(), run, "late input", false)
	if err == nil || accepted {
		t.Fatal("finished run accepted new input")
	}
	turns, err := c.Store.Turns()
	if err != nil || len(turns) != 1 {
		t.Fatalf("turns %d %v", len(turns), err)
	}
	for _, cell := range turns[0].Cells {
		if cell.Kind == "user" && cell.Text == "late input" {
			t.Fatal("unaccepted input entered the transcript")
		}
	}
}

func TestACPInputQueueWithdrawalAndFinalBatch(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	waiting, release := make(chan struct{}), make(chan struct{})
	var requests [][]modelapi.Message
	c, _ := testHost(t, t.TempDir(), fixtureModel{reply: func(call modelapi.Call) (*modelapi.Response, error) {
		requests = append(requests, call.Prompt)
		if len(requests) == 1 {
			close(waiting)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
			}
		}
		return demoText("Finished."), nil
	}})
	run, err := c.Start(ctx, prompt.Execute, "first prompt", false)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-waiting:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for _, item := range []struct {
		text   string
		follow bool
	}{
		{"queue alpha", true}, {"queue beta", false}, {"queue gamma", false}, {"queue delta", true},
	} {
		if ok, err := c.QueueInput(ctx, run, item.text, item.follow); !ok || err != nil {
			t.Fatal(err)
		}
	}
	file, err := AttachBytes(ctx, c.Host.Config.Home, "withdraw.png", imageFixture(t), c.Host.Config.Images)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := c.QueueAttachments(ctx, run, "", false, []session.Attachment{file}); !ok || err != nil {
		t.Fatal(err)
	}
	q, err := c.acpQueue()
	if err != nil || len(q.Pending) != 5 || q.Pending[0].Mode != "followup" || q.Pending[1].Mode != "steer" || q.Pending[0].ID == q.Pending[1].ID {
		t.Fatalf("queue: %+v %v", q, err)
	}
	if turn := c.Store.ActiveTurn(); turn == nil || len(turn.Cells) > 0 {
		t.Fatalf("pending input leaked to active history: %+v", turn)
	}
	req := appwire.Request{SubmissionID: q.Pending[4].ID, QueueVersion: q.Version}
	claim, err := c.acpWithdraw(ctx, req)
	if err != nil || claim.Withdrawn == nil || len(claim.Withdrawn.Attachments) != 1 || claim.Withdrawn.Attachments[0].Hash != file.Hash {
		t.Fatalf("claim: %+v %v", claim, err)
	}
	if _, err = c.acpWithdraw(ctx, req); err == nil {
		t.Fatal("second claim succeeded")
	}
	close(release)
	if _, err = run.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if len(requests) != 2 {
		t.Fatalf("model requests: %d", len(requests))
	}
	var body strings.Builder
	for _, m := range requests[1] {
		body.WriteString(session.Text(m))
	}
	rest := body.String()
	for _, item := range q.Pending[:4] {
		var found bool
		_, rest, found = strings.Cut(rest, item.Text)
		if !found || strings.Count(body.String(), item.Text) != 1 {
			t.Fatalf("out-of-order input %s", item.ID)
		}
	}
	turn, err := c.Store.ReadTurn(0)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	turnID := ""
	for _, cell := range turn.Cells {
		if cell.Kind != "user" {
			continue
		}
		if n == 0 {
			turnID = cell.InputTurnID
		}
		if n >= 4 || cell.SubmissionID != q.Pending[n].ID || cell.InputTurnID == "" || cell.InputTurnID != turnID {
			t.Fatalf("delivered input %d: %+v", n, cell)
		}
		n++
	}
	if n != 4 {
		t.Fatalf("delivered %d", n)
	}
}
