package deviceagent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"clara/internal/apperror"
	"clara/internal/audit"
	"clara/internal/auth"
	"clara/internal/config"
	"clara/internal/db/ent/session"
	"clara/internal/filelock"
	"clara/internal/relay"
	"clara/internal/server"
	"clara/internal/testutil"
	"clara/pkg/appwire"
)

const (
	fixtureModel        = "device-fixture"
	fixtureReply        = "Created the local marker."
	fixtureFilename     = "marker.txt"
	fixtureContents     = "written by the device agent"
	fixturePlanPrompt   = "plan the device marker"
	fixturePlanDocument = "# Verify the device marker\nInspect the working directory and confirm the marker can be written."
	fixturePlanProgress = "The plan still needs verification."
	fixturePlanSummary  = "Verified the device marker workflow."
)

type memoryCredentials struct {
	mu    sync.Mutex
	token string
}

func (c *memoryCredentials) Load(string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.token, nil
}

func (c *memoryCredentials) Save(_, token string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token = token
	return nil
}

func (c *memoryCredentials) Delete(instance string) error { return c.Save(instance, "") }

func TestDeviceAuthorizationAndReverseAgent(t *testing.T) {
	if testing.Short() {
		t.Skip("requires a real Clara Code subprocess")
	}
	binary := filepath.Join(t.TempDir(), "clara-code.exe")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "../../cmd/clara-code")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build real Clara Code: %v\n%s", err, output)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cfg := config.Env{DataRoot: t.TempDir()}
	database, err := testutil.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	const accountID = "device-fixture"
	if err := testutil.Account(ctx, database, accountID, "device-fixture@test.local"); err != nil {
		t.Fatal(err)
	}
	authentication := auth.Service{DB: database, Config: cfg}
	browserToken, err := authentication.Issue(ctx, accountID)
	if err != nil {
		t.Fatal(err)
	}
	models, err := relay.New(database, authentication, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer models.Close()
	startModel := make(chan struct{})
	releaseModel := sync.OnceFunc(func() { close(startModel) })
	continuing, resume := make(chan struct{}), make(chan struct{})
	var signalContinuation, releaseContinuation sync.Once
	releasePlan := func() { releaseContinuation.Do(func() { close(resume) }) }
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-startModel:
		case <-r.Context().Done():
			return
		}
		deviceTestModel(t, w, r, func() {
			signalContinuation.Do(func() { close(continuing) })
			select {
			case <-resume:
			case <-r.Context().Done():
			}
		})
	}))
	defer upstream.Close()
	defer releaseModel()
	defer releasePlan()
	channel, err := models.PutChannel(ctx, audit.Actor{}, relay.Channel{
		Name: "Device fixture", Endpoint: upstream.URL, Enabled: true, Protocols: []string{"responses"}, Models: []string{fixtureModel},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := models.PutModel(ctx, audit.Actor{}, relay.Model{
		ID: fixtureModel, InternalEnabled: true, ContextWindow: 128_000, MaxOutput: 8192,
		Candidates: []relay.Candidate{{ChannelID: channel.ID, Model: fixtureModel}},
	}); err != nil {
		t.Fatal(err)
	}
	handler := (&server.Server{Auth: authentication, Relay: models}).Handler(cfg)
	firstConnection := make(chan context.CancelFunc, 1)
	var first sync.Once
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/desktop/connect" {
			connectionCtx, disconnect := context.WithCancel(r.Context())
			defer disconnect()
			first.Do(func() { firstConnection <- disconnect })
			r = r.WithContext(connectionCtx)
		}
		handler.ServeHTTP(w, r)
	}))
	defer cloud.Close()

	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	options := Options{Home: t.TempDir(), Code: binary, Credentials: &memoryCredentials{}}
	openAgent := func() *Agent {
		t.Helper()
		agent, err := Open(options)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := agent.Close(); err != nil {
				t.Errorf("close device agent: %v", err)
			}
		})
		return agent
	}
	agent := openAgent()
	err = agent.Login(ctx, cloud.URL, func(target string) error {
		authorization, err := url.Parse(target)
		if err != nil || authorization.Path != "/desktop/authorize" || authorization.Host != strings.TrimPrefix(cloud.URL, "http://") {
			return errors.New("invalid browser authorization URL")
		}
		query := authorization.Query()
		if query.Get("state") == "" {
			return errors.New("missing authorization state")
		}
		var grant struct{ Code string }
		deviceTestRequest(t, ctx, cloud.Client(), http.MethodPost, cloud.URL+"/api/desktop/authorize", browserToken, map[string]string{
			"redirect_uri": query.Get("redirect_uri"), "code_challenge": query.Get("code_challenge"),
		}, &grant)
		callback := query.Get("redirect_uri") + "?" + url.Values{"code": {grant.Code}, "state": {query.Get("state")}}.Encode()
		deviceTestRequest(t, ctx, http.DefaultClient, http.MethodGet, callback, "", nil, nil)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	login, err := database.Session.Query().Where(session.AccountIDEQ(accountID), session.DesktopEQ(true)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	platform := map[string]string{"darwin": "macos", "linux": "linux", "windows": "windows"}[runtime.GOOS]
	if login.ClientID == "" || login.Platform != platform || login.DeviceName == "" || login.SignedInAt <= 0 {
		t.Fatal("device session has unexpected client metadata")
	}
	waitOnline := func(online bool) {
		t.Helper()
		deviceTestWait(t, ctx, fmt.Sprintf("device online=%t", online), func() bool {
			var list appwire.DesktopDevices
			deviceTestRequest(t, ctx, cloud.Client(), http.MethodPost, cloud.URL+"/api/desktop/devices", browserToken, struct{}{}, &list)
			return len(list.Devices) == 1 && list.Devices[0].ID == login.ClientID && list.Devices[0].Online == online
		})
	}
	serve := func(agent *Agent) func() {
		t.Helper()
		runCtx, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		var runErr error
		go func() {
			defer close(done)
			runErr = agent.Run(runCtx)
		}()
		return func() {
			t.Helper()
			stop()
			select {
			case <-done:
				if runErr != nil && !errors.Is(runErr, context.Canceled) {
					t.Errorf("device agent: %v", runErr)
				}
			case <-time.After(10 * time.Second):
				t.Error("device agent did not stop")
			}
		}
	}
	stop := serve(agent)
	defer stop()
	waitOnline(true)

	callURL := cloud.URL + "/api/desktop/call"
	request := func(id, method string, params any) map[string]any {
		return map[string]any{"device_id": login.ClientID, "request_id": id, "method": method, "params": params}
	}
	remote := func(id, method string, params, result any) {
		t.Helper()
		deviceTestRequest(t, ctx, cloud.Client(), http.MethodPost, callURL, browserToken, request(id, method, params), result)
	}
	denied := func(method string, params any, reason string) {
		t.Helper()
		headers, _ := deviceTestResponse(t, ctx, cloud.Client(), http.MethodPost, callURL, browserToken, request("reject-"+method, method, params), http.StatusUnprocessableEntity)
		if code := headers.Get(apperror.HTTPCodeHeader); code != reason {
			t.Fatalf("%s error = %q, want %q", method, code, reason)
		}
	}
	listFolders := func() []workspace {
		t.Helper()
		var result struct{ Workspaces []workspace }
		remote("folders", "workspaces", struct{}{}, &result)
		return result.Workspaces
	}
	if got := listFolders(); len(got) != 0 {
		t.Fatalf("initial shared folders = %+v", got)
	}
	denied("create", map[string]string{"workspace_id": "ungrouped"}, "workspace_unavailable")
	if err := agent.ShareFolder(folder, true); err != nil {
		t.Fatal(err)
	}
	folders := listFolders()
	if len(folders) != 1 || folders[0].ID == "" || folders[0].Name != filepath.Base(folder) || folders[0].Path != "" {
		t.Fatalf("shared folders = %+v", folders)
	}
	project := folders[0].ID
	projectParams := map[string]string{"workspace_id": project}
	var created struct{ Session sessionSnapshot }
	remote("new-session", "create", map[string]any{"workspace_id": project, "plan": false}, &created)
	sid := created.Session.ID
	if sid == "" || created.Session.WorkspaceID != project || created.Session.Cwd != "" || created.Session.Root != "" || created.Session.Selection.Model != fixtureModel {
		t.Fatalf("device session = %+v", created.Session)
	}
	readHistory := func(sessionID string) historySnapshot {
		t.Helper()
		var history historySnapshot
		remote("history", "history", map[string]string{"session_id": sessionID}, &history)
		return history
	}
	const prompt = "write the device marker"
	var source bytes.Buffer
	if err := png.Encode(&source, image.NewNRGBA(image.Rect(0, 0, 448, 224))); err != nil {
		t.Fatal(err)
	}
	send := map[string]any{"session_id": sid, "model": fixtureModel, "text": prompt, "runtime_mode": "persistent",
		"images": []map[string]string{{"mediaType": "image/png", "filename": "marker.png", "data": base64.StdEncoding.EncodeToString(source.Bytes())}}}
	beforeSend := time.Now().UnixMilli()
	remote("write-marker", "send", send, nil)
	live := readHistory(sid).Active
	if live == nil || live.RuntimeMode != "persistent" || live.StartedAt < beforeSend || live.StartedAt > time.Now().UnixMilli() {
		t.Fatalf("active persistent turn = %+v", live)
	}
	if next := readHistory(sid).Active; next == nil || next.StartedAt != live.StartedAt || next.RuntimeMode != live.RuntimeMode {
		t.Fatalf("active turn changed across snapshots: %+v, %+v", live, next)
	}
	var images *appwire.TurnImages
	deviceTestWait(t, ctx, "active input images", func() bool {
		snapshot := readHistory(sid)
		if !snapshot.AttachmentRead || snapshot.Active == nil {
			t.Fatalf("missing active image support: %+v", snapshot)
		}
		images = snapshot.Active.Images
		return images != nil
	})
	if len(images.Attachments) != 1 || images.Attachments[0].Filename != "marker.png" {
		t.Fatalf("active images: %+v", images)
	}
	imageReq := map[string]any{"session_id": sid, "turn_id": images.TurnID, "hash": images.Attachments[0].Hash}
	readImage := func(thumbnail bool, width int) {
		t.Helper()
		var chunk appwire.AttachmentChunk
		imageReq["thumbnail"] = thumbnail
		remote("image", "attachment_read", imageReq, &chunk)
		cfg, err := png.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(chunk.Data)))
		if err != nil || chunk.Next != -1 || chunk.MediaType != "image/png" || cfg.Width != width || cfg.Height != width/2 {
			t.Fatalf("image thumbnail=%t: %+v, %q, %d, %v", thumbnail, cfg, chunk.MediaType, chunk.Next, err)
		}
	}
	readImage(true, 224)
	releaseModel()
	deviceTestWait(t, ctx, "device model response", func() bool {
		history := readHistory(sid)
		if len(history.Turns) == 0 || history.Active != nil {
			return false
		}
		turn := history.Turns[0]
		if turn.Prompt != prompt || turn.RuntimeMode != "persistent" || turn.Status != "completed" ||
			!slices.Equal(turn.Attachments, images.Attachments) || !slices.ContainsFunc(turn.Cells, func(cell appwire.Cell) bool { return cell.Text == fixtureReply }) {
			t.Fatalf("device agent turn = %+v", turn)
		}
		return true
	})
	if marker, err := os.ReadFile(filepath.Join(folder, fixtureFilename)); err != nil || string(marker) != fixtureContents {
		t.Fatalf("workspace marker = %q, %v", marker, err)
	}

	var child struct{ ID, Kind, Text string }
	for _, cell := range readHistory(sid).Turns[0].Cells {
		if cell.Kind == "team" {
			if err := json.Unmarshal([]byte(cell.Text), &child); err != nil || child.Text != "" {
				t.Fatalf("team activity %v, %v", cell, err)
			}
		}
	}
	if child.ID == "" || child.Kind != "completed" {
		t.Fatalf("missing verifier: %+v", child)
	}
	childReq := map[string]string{"session_id": sid, "task_id": child.ID, "task_before": "0", "task_after": "0"}
	checkChild := func() {
		t.Helper()
		var page appwire.TaskPage
		remote("task-page", "task_history", childReq, &page)
		if len(page.Events) < 2 || !strings.Contains(page.Events[len(page.Events)-1].Text, "Verified device marker") {
			t.Fatalf("task history: %+v", page)
		}
	}
	checkChild()

	disconnect := <-firstConnection
	disconnect()
	waitOnline(false)
	waitOnline(true)
	if history := readHistory(sid); len(history.Turns) != 1 || history.Turns[0].Prompt != prompt {
		t.Fatalf("history after transport reconnect = %+v", history)
	}
	readImage(false, 448)
	denied("attachment_read", map[string]any{"session_id": sid, "turn_id": images.TurnID, "hash": "unknown"}, "attachment_unavailable")
	stop()
	waitOnline(false)
	if other, err := Open(options); !errors.Is(err, filelock.ErrBusy) {
		if other != nil {
			_ = other.Close()
		}
		t.Fatalf("open device home before Close: %v", err)
	}
	if err := agent.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := openAgent()
	stopReopened := serve(reopened)
	defer stopReopened()
	waitOnline(true)
	if folders := listFolders(); len(folders) != 1 || folders[0].ID != project {
		t.Fatalf("shared folders after restart = %+v", folders)
	}
	var sessions struct{ Sessions []sessionSnapshot }
	remote("sessions", "sessions", projectParams, &sessions)
	if len(sessions.Sessions) != 1 || sessions.Sessions[0].ID != sid || sessions.Sessions[0].Cwd != "" {
		t.Fatalf("restored sessions = %+v", sessions.Sessions)
	}
	remote("write-marker", "send", send, nil)
	history := readHistory(sid)
	if history.Session.ID != sid || history.Session.Cwd != "" || history.Session.Root != "" || len(history.Turns) != 1 || history.Active != nil {
		t.Fatalf("retried send after reconnect = %+v", history)
	}

	checkChild()
	remote("new-plan", "create", map[string]any{"workspace_id": project, "plan": true}, &created)
	planSession := created.Session.ID
	if planSession == "" || planSession == sid || created.Session.PlanMode == nil || !*created.Session.PlanMode {
		t.Fatalf("new plan session = %+v", created.Session)
	}
	remote("propose", "send", map[string]string{"session_id": planSession, "text": fixturePlanPrompt}, nil)
	var pendingID string
	deviceTestWait(t, ctx, "plan proposal", func() bool {
		current := readHistory(planSession)
		if current.Active != nil || current.PendingPlan == nil {
			return false
		}
		if len(current.Turns) != 1 || !current.Turns[0].Planning {
			t.Fatalf("planning history = %+v", current)
		}
		pendingID = current.PendingPlan.ProposalTurnID
		return pendingID != ""
	})
	approve := map[string]any{"session_id": planSession, "approve_plan": pendingID, "plan": false}
	remote("approve", "send", approve, nil)
	select {
	case <-continuing:
	case <-ctx.Done():
		t.Fatal("approved plan did not continue after the first model response")
	}
	current := readHistory(planSession)
	if current.Active == nil || current.Active.Prompt != "Please implement the plan." ||
		current.Session.PlanMode == nil || *current.Session.PlanMode || current.Plan == nil || current.Plan.Status != "active" {
		t.Fatalf("approved plan did not start with Plan Mode off: %+v", current)
	}
	remote("pause", "stop", map[string]string{"session_id": planSession}, nil)
	deviceTestWait(t, ctx, "plan pause", func() bool {
		current := readHistory(planSession)
		return current.Active == nil && current.Plan != nil && current.Plan.Status == "paused" &&
			current.Session.PlanMode != nil && !*current.Session.PlanMode
	})
	releasePlan()
	remote("resume", "send", map[string]string{"session_id": planSession, "resume_plan": pendingID}, nil)
	deviceTestWait(t, ctx, "approved plan completion", func() bool {
		current := readHistory(planSession)
		if current.Active != nil || current.Plan == nil || current.Plan.Status != "completed" || len(current.Turns) < 3 {
			return false
		}
		if len(current.Turns) != 3 || current.Turns[1].Prompt != "Please implement the plan." || current.Turns[2].Prompt != "" ||
			current.Turns[2].Planning || current.PendingPlan != nil || current.Session.PlanMode == nil ||
			*current.Session.PlanMode || current.Plan.Summary != fixturePlanSummary {
			t.Fatalf("approved plan history = %+v", current)
		}
		return true
	})
	remote("approve", "send", approve, nil)
	if current := readHistory(planSession); len(current.Turns) != 3 || current.Active != nil {
		t.Fatalf("retried plan approval = %+v", current)
	}
	remote("plan-mode", "plan_mode", map[string]any{"session_id": planSession, "plan": true}, nil)
	remote("another-proposal", "send", map[string]string{"session_id": planSession, "text": fixturePlanPrompt}, nil)
	var discardID string
	deviceTestWait(t, ctx, "new plan proposal", func() bool {
		current := readHistory(planSession)
		if current.Active != nil || current.PendingPlan == nil {
			return false
		}
		discardID = current.PendingPlan.ProposalTurnID
		return discardID != "" && discardID != pendingID
	})
	remote("discard", "discard_plan", map[string]string{"session_id": planSession, "plan_id": discardID}, nil)
	if current := readHistory(planSession); current.PendingPlan != nil || current.Plan == nil || current.Plan.Status != "completed" {
		t.Fatalf("discarding a new proposal changed the completed plan: %+v", current)
	}

	if err := reopened.ShareFolder(folder, false); err != nil {
		t.Fatal(err)
	}
	if got := listFolders(); len(got) != 0 {
		t.Fatalf("unshared folder still visible: %+v", got)
	}
	denied("create", projectParams, "workspace_unavailable")
	denied("sessions", projectParams, "workspace_unavailable")
	denied("history", map[string]string{"session_id": sid}, "session_not_found")
	denied("attachment_read", imageReq, "session_not_found")
	denied("send", send, "session_not_found")
	denied("task_history", childReq, "session_not_found")
	stopReopened()
	waitOnline(false)
	if err := reopened.Logout(ctx); err != nil {
		t.Fatal(err)
	}
	credentials, err := options.Credentials.Load(cloud.URL)
	if err != nil || credentials != "" {
		t.Fatalf("credentials after logout: present=%t, %v", credentials != "", err)
	}
	remaining, err := database.Session.Query().Where(session.IDEQ(login.ID)).Exist(ctx)
	if err != nil || remaining {
		t.Fatalf("revoked device session exists=%t, %v", remaining, err)
	}

	for name, count := range map[string]func(context.Context) (int, error){
		"conversations": database.Conversation.Query().Count,
		"messages":      database.Message.Query().Count,
		"files":         database.File.Query().Count,
	} {
		if total, err := count(ctx); err != nil || total != 0 {
			t.Fatalf("Cloud %s count = %d, %v", name, total, err)
		}
	}
}

func deviceTestModel(t *testing.T, w http.ResponseWriter, r *http.Request, onContinuation func()) {
	var request struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
		Input []struct {
			Role    string          `json:"role"`
			Type    string          `json:"type"`
			CallID  string          `json:"call_id"`
			Content json.RawMessage `json:"content"`
		} `json:"input"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, "Invalid fixture model request", http.StatusBadRequest)
		return
	}
	const callID = "call_fixture_write"
	item := map[string]any{"id": "fc_fixture_write", "type": "function_call", "call_id": callID, "name": "write", "status": "completed"}
	arguments, _ := json.Marshal(map[string]string{"path": fixtureFilename, "content": fixtureContents})
	item["arguments"] = string(arguments)
	var plan, continued, marked, wrote, planning, persistent bool
	var approvals, documents int
	document, _ := json.Marshal(fixturePlanDocument)
	for _, input := range request.Input {
		if input.Role == "user" {
			approvals += bytes.Count(input.Content, []byte("Please implement the plan."))
			documents += bytes.Count(input.Content, document)
		}
		if input.Role == "developer" && bytes.Contains(input.Content, []byte("Current mode:")) {
			planning = bytes.Contains(input.Content, []byte("Current mode: plan"))
			persistent = bytes.Contains(input.Content, []byte("Active workflows: ultra, persistent"))
		}
		plan = plan || bytes.Contains(input.Content, []byte(fixturePlanPrompt))
		continued = continued || bytes.Contains(input.Content, []byte(fixturePlanProgress))
		marked = marked || input.Type == "function_call_output" && input.CallID == "call_fixture_plan"
		wrote = wrote || input.Type == "function_call_output" && input.CallID == callID
	}
	var reply string
	verification := false
	for _, tool := range request.Tools {
		if tool.Name == "report_verification" {
			verification = true
		}
	}
	if persistent != (!plan && !verification) {
		t.Errorf("unexpected runtime workflows for device request: persistent=%t plan=%t verifier=%t", persistent, plan, verification)
	}
	if verification {
		reply = `{"status":"passed","evidence":"Verified device marker."}`
	} else if plan {
		if !planning && (approvals != 1 || documents != 1) {
			t.Errorf("approved plan requests contained %d user instructions and %d plan documents", approvals, documents)
		}
		switch {
		case planning:
			reply = "<proposed_plan>\n" + fixturePlanDocument + "\n</proposed_plan>"
		case marked:
			reply = fixturePlanSummary
		case !continued:
			reply = fixturePlanProgress
		default:
			onContinuation()
			item = map[string]any{"id": "fc_fixture_plan", "type": "function_call", "call_id": "call_fixture_plan", "name": "update_plan", "status": "completed",
				"arguments": `{"plan":[{"step":"Verify the device marker workflow","status":"completed"}],"status":"completed","summary":"` + fixturePlanSummary + `"}`}
		}
	} else if wrote {
		reply = fixtureReply
	}
	started := map[string]any{"id": item["id"], "type": item["type"], "call_id": item["call_id"], "status": "in_progress", "arguments": ""}
	var delta map[string]any
	if reply != "" {
		item = map[string]any{"id": "msg_fixture", "type": "message", "role": "assistant", "status": "completed",
			"content": []any{map[string]any{"type": "output_text", "text": reply, "annotations": []any{}}}}
		started = map[string]any{"id": item["id"], "type": item["type"], "role": "assistant", "status": "in_progress", "content": []any{}}
		delta = map[string]any{"type": "response.output_text.delta", "item_id": item["id"], "output_index": 0, "content_index": 0, "delta": reply}
	}
	resource := map[string]any{"id": "resp_fixture", "object": "response", "created_at": 1, "completed_at": 2, "status": "completed",
		"model": fixtureModel, "output": []any{item}, "usage": map[string]int{"input_tokens": 2, "output_tokens": 2, "total_tokens": 4}}
	w.Header().Set("Content-Type", "text/event-stream")
	for _, event := range []map[string]any{
		{"type": "response.created", "response": resource},
		{"type": "response.output_item.added", "output_index": 0, "item": started},
		delta,
		{"type": "response.output_item.done", "output_index": 0, "item": item},
		{"type": "response.completed", "response": resource},
	} {
		if event != nil {
			raw, _ := json.Marshal(event)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
		}
	}
}

func deviceTestRequest(t *testing.T, ctx context.Context, client *http.Client, method, target, token string, input, output any) {
	t.Helper()
	_, data := deviceTestResponse(t, ctx, client, method, target, token, input, http.StatusOK)
	if output != nil {
		if err := json.Unmarshal(data, output); err != nil {
			t.Fatalf("decode %s: %v", target, err)
		}
	}
}

func deviceTestResponse(t *testing.T, ctx context.Context, client *http.Client, method, target, token string, input any, status int) (http.Header, []byte) {
	t.Helper()
	var body []byte
	if input != nil {
		var err error
		body, err = json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
	}
	request, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if input != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != status {
		t.Fatalf("%s %s: %d %s, %v", method, request.URL.Path, response.StatusCode, data, err)
	}
	return response.Header, data
}

func deviceTestWait(t *testing.T, ctx context.Context, description string, check func() bool) {
	t.Helper()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if check() {
			return
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	t.Fatalf("timed out waiting for %s", description)
}
