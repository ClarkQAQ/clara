package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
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
	"clara/internal/relay"
	"clara/internal/server"
	"clara/internal/testutil"
	"clara/pkg/appwire"
)

const (
	fixtureModel        = "desktop-fixture"
	fixtureReply        = "Created the local marker."
	fixtureFilename     = "marker.txt"
	fixtureContents     = "written by Clara Desktop"
	fixturePlanPrompt   = "plan the desktop marker"
	fixturePlanProgress = "The plan still needs verification."
	fixturePlanSummary  = "Verified the desktop marker workflow."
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

func TestDesktopCloudLoginAndLocalAgent(t *testing.T) {
	if testing.Short() {
		t.Skip("requires a packaged Clara Code subprocess")
	}
	binary := filepath.Join(t.TempDir(), "clara-code.exe")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "../../cmd/clara-code")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build packaged Clara Code: %v\n%s", err, output)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cfg := config.Env{DataRoot: t.TempDir(), SessionTTL: time.Hour}
	database, err := testutil.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	const accountID = "desktop-fixture"
	if err := testutil.Account(ctx, database, accountID, "desktop-fixture@test.local"); err != nil {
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
	continuing, resume := make(chan struct{}), make(chan struct{})
	var signalContinuation, releaseContinuation sync.Once
	releasePlan := func() { releaseContinuation.Do(func() { close(resume) }) }
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		desktopTestModel(w, r, func() {
			signalContinuation.Do(func() { close(continuing) })
			select {
			case <-resume:
			case <-r.Context().Done():
			}
		})
	}))
	defer upstream.Close()
	defer releasePlan()
	channel, err := models.PutChannel(ctx, audit.Actor{}, relay.Channel{
		Name: "Desktop fixture", Endpoint: upstream.URL, Enabled: true, Protocols: []string{"responses"}, Models: []string{fixtureModel},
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
	cloud := httptest.NewServer((&server.Server{Auth: authentication, Relay: models}).Handler(cfg))
	defer cloud.Close()

	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	checkout, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(checkout, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	browser := make(chan string, 1)
	options := Options{
		Home: filepath.Join(checkout, "desktop"), Cloud: cloud.URL, Code: binary, Credentials: &memoryCredentials{},
		ChooseFolder: func() (string, error) { return folder, nil },
		OpenBrowser:  func(target string) error { browser <- target; return nil },
	}
	app, launch, err := Start(options)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	native := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	bootstrap := func(launch string) string {
		t.Helper()
		header, _ := desktopTestResponse(t, ctx, native, http.MethodGet, launch, "", nil, http.StatusSeeOther)
		if header.Get("Location") != "/" {
			t.Fatalf("desktop launch redirected to %q", header.Get("Location"))
		}
		origin, _, _ := strings.Cut(launch, "/?")
		return origin
	}
	localOrigin := bootstrap(launch)
	checkHealth := func() {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, localOrigin+"/api/health", nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := native.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusNoContent || response.Header.Get("X-Clara-Status") != "ok" {
			t.Fatalf("desktop health = %s, %q", response.Status, response.Header.Get("X-Clara-Status"))
		}
	}
	checkHealth()
	desktopTestRequest(t, ctx, native, http.MethodPost, localOrigin+"/desktop/login", "", map[string]string{"instance": cloud.URL}, nil)
	var authorizeURL *url.URL
	select {
	case target := <-browser:
		authorizeURL, err = url.Parse(target)
		if err != nil || authorizeURL.Path != "/desktop/authorize" || authorizeURL.Host != strings.TrimPrefix(cloud.URL, "http://") {
			t.Fatalf("browser authorization URL = %q, %v", target, err)
		}
	case <-ctx.Done():
		t.Fatal("Desktop did not open the system browser")
	}
	query := authorizeURL.Query()
	var grant struct{ Code string }
	desktopTestRequest(t, ctx, cloud.Client(), http.MethodPost, cloud.URL+"/api/desktop/authorize", browserToken, map[string]string{
		"redirect_uri": query.Get("redirect_uri"), "code_challenge": query.Get("code_challenge"),
	}, &grant)
	callback := query.Get("redirect_uri") + "?" + url.Values{"code": {grant.Code}, "state": {query.Get("state")}}.Encode()
	desktopTestRequest(t, ctx, http.DefaultClient, http.MethodGet, callback, "", nil, nil)
	desktopTestWait(t, ctx, "Desktop browser sign-in", func() bool {
		var observed status
		desktopTestRequest(t, ctx, native, http.MethodGet, localOrigin+"/desktop/status", "", nil, &observed)
		if observed.LoginError != "" {
			t.Fatalf("Desktop sign-in returned %s", observed.LoginError)
		}
		return observed.Authenticated
	})
	checkHealth()

	var persisted configuration
	if err := readJSON(app.configFile(), &persisted); err != nil {
		t.Fatal(err)
	}
	login, err := database.Session.Query().Where(session.AccountIDEQ(accountID), session.DesktopEQ(true)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	platform := map[string]string{"darwin": "macos", "linux": "linux", "windows": "windows"}[runtime.GOOS]
	if persisted.Device == "" || login.ClientID != persisted.Device || login.Platform != platform || login.DeviceName == "" || login.SignedInAt <= 0 {
		t.Fatalf("Desktop session has unexpected client metadata: %v", login)
	}

	var device appwire.DesktopDevice
	desktopTestWait(t, ctx, "Desktop reverse connection", func() bool {
		var list appwire.DesktopDevices
		desktopTestRequest(t, ctx, cloud.Client(), http.MethodPost, cloud.URL+"/api/desktop/devices", browserToken, struct{}{}, &list)
		if len(list.Devices) != 1 || !list.Devices[0].Online {
			return false
		}
		device = list.Devices[0]
		return true
	})
	local := func(method string, params any, result any) {
		t.Helper()
		desktopTestRequest(t, ctx, native, http.MethodPost, localOrigin+"/desktop/call", "", map[string]any{
			"request_id": "local-" + method, "method": method, "params": params,
		}, result)
	}
	remote := func(method string, params any, result any) {
		t.Helper()
		desktopTestRequest(t, ctx, cloud.Client(), http.MethodPost, cloud.URL+"/api/desktop/call", browserToken, map[string]any{
			"device_id": device.ID, "request_id": "remote-" + method, "method": method, "params": params,
		}, result)
	}
	var selected workspace
	desktopTestRequest(t, ctx, native, http.MethodPost, localOrigin+"/desktop/folder", "", struct{}{}, &selected)
	if selected.Path != folder || selected.ID == "" {
		t.Fatalf("selected folder = %+v", selected)
	}
	var workspaces struct{ Workspaces []workspace }
	local("workspaces", map[string]string{}, &workspaces)
	if len(workspaces.Workspaces) != 1 || workspaces.Workspaces[0].ID != selected.ID {
		t.Fatalf("native workspaces = %+v", workspaces.Workspaces)
	}
	remote("workspaces", map[string]string{}, &workspaces)
	if len(workspaces.Workspaces) != 0 {
		t.Fatalf("Cloud received unshared workspaces: %+v", workspaces.Workspaces)
	}
	desktopTestRequest(t, ctx, native, http.MethodPost, localOrigin+"/desktop/share", "", map[string]any{"path": folder, "enabled": true}, nil)
	remote("workspaces", map[string]string{}, &workspaces)
	if len(workspaces.Workspaces) != 1 || workspaces.Workspaces[0].ID != selected.ID || workspaces.Workspaces[0].Path != "" {
		t.Fatalf("Cloud workspaces = %+v", workspaces.Workspaces)
	}

	var created struct{ Session sessionSnapshot }
	local("create", map[string]any{"workspace_id": selected.ID, "plan": false}, &created)
	if created.Session.ID == "" || created.Session.Cwd != folder || created.Session.Selection.Model != fixtureModel {
		t.Fatalf("local session = %+v", created.Session)
	}
	const prompt = "native agent integration"
	send := map[string]string{"session_id": created.Session.ID, "model": fixtureModel, "text": prompt}
	remote("send", send, nil)
	querySession := map[string]string{"session_id": created.Session.ID}
	desktopTestWait(t, ctx, "local agent model response", func() bool {
		var history historySnapshot
		local("history", querySession, &history)
		if len(history.Turns) == 0 || history.Active != nil {
			return false
		}
		turn := history.Turns[len(history.Turns)-1]
		if turn.Prompt != prompt || turn.Status != "completed" || !slices.ContainsFunc(turn.Cells, func(cell appwire.Cell) bool {
			return cell.Text == fixtureReply
		}) {
			t.Fatalf("local agent turn = %+v", turn)
		}
		return true
	})
	var history historySnapshot
	remote("send", send, nil)
	remote("history", querySession, &history)
	if history.Session.ID != created.Session.ID || history.Session.Cwd != "" || history.Session.Root != "" || len(history.Turns) != 1 || history.Active != nil {
		t.Fatalf("Cloud local-session history = %+v", history)
	}
	if marker, err := os.ReadFile(filepath.Join(folder, fixtureFilename)); err != nil || string(marker) != fixtureContents {
		t.Fatalf("local workspace file = %q, %v", marker, err)
	}

	const ungrouped = "ungrouped"
	local("create", map[string]any{"workspace_id": ungrouped, "plan": false}, &created)
	ungroupedID, ungroupedPath := created.Session.ID, created.Session.Cwd
	profile, _ := app.cloudSession()
	wantPath := filepath.Join(profile.home, "ungrouped-workspace")
	if ungroupedID == "" || created.Session.WorkspaceID != ungrouped || ungroupedPath != wantPath {
		t.Fatalf("ungrouped session = %+v, want cwd %s", created.Session, wantPath)
	}
	active, err := profile.worker(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	var resolved appwire.Workspace
	if err := active.extension(ctx, "project/resolve", appwire.Request{Cwd: ungroupedPath}, &resolved); err != nil {
		t.Fatal(err)
	}
	if resolved.Git || resolved.Cwd != ungroupedPath || resolved.Root != ungroupedPath {
		t.Fatalf("ungrouped workspace = %+v", resolved)
	}
	ungroupedParams := map[string]string{"workspace_id": ungrouped}
	ungroupedQuery := map[string]string{"session_id": ungroupedID}
	ungroupedSend := map[string]string{"session_id": ungroupedID, "model": fixtureModel, "text": "without a project"}
	for _, rejected := range []struct {
		method, code string
		params       map[string]string
	}{
		{"create", "workspace_unavailable", ungroupedParams},
		{"sessions", "workspace_unavailable", ungroupedParams},
		{"history", "session_not_found", ungroupedQuery},
		{"send", "session_not_found", ungroupedSend},
	} {
		header, _ := desktopTestResponse(t, ctx, cloud.Client(), http.MethodPost, cloud.URL+"/api/desktop/call", browserToken, map[string]any{
			"device_id": device.ID, "request_id": "reject-ungrouped-" + rejected.method, "method": rejected.method, "params": rejected.params,
		}, http.StatusUnprocessableEntity)
		if code := header.Get(apperror.HTTPCodeHeader); code != rejected.code {
			t.Fatalf("Cloud ungrouped %s error = %q, want %q", rejected.method, code, rejected.code)
		}
	}
	local("send", ungroupedSend, nil)
	waitForUngroupedTurns := func(count int) {
		t.Helper()
		desktopTestWait(t, ctx, "ungrouped agent response", func() bool {
			var current historySnapshot
			local("history", ungroupedQuery, &current)
			if len(current.Turns) < count || current.Active != nil {
				return false
			}
			turn := current.Turns[count-1]
			if current.Session.WorkspaceID != ungrouped || current.Session.Cwd != ungroupedPath || current.Session.Root != ungroupedPath ||
				len(current.Turns) != count || turn.Prompt != ungroupedSend["text"] || turn.Status != "completed" {
				t.Fatalf("ungrouped session = %+v, final turn = %+v", current.Session, turn)
			}
			return true
		})
	}
	waitForUngroupedTurns(1)
	if marker, err := os.ReadFile(filepath.Join(ungroupedPath, fixtureFilename)); err != nil || string(marker) != fixtureContents {
		t.Fatalf("ungrouped workspace file = %q, %v", marker, err)
	}
	var sessions struct{ Sessions []sessionSnapshot }
	remote("sessions", map[string]string{}, &sessions)
	if len(sessions.Sessions) != 1 || sessions.Sessions[0].WorkspaceID != selected.ID || sessions.Sessions[0].Cwd != "" {
		t.Fatalf("Cloud sessions = %+v", sessions.Sessions)
	}

	app.Close()
	reopened, launch, err := Start(options)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	localOrigin = bootstrap(launch)
	local("workspaces", nil, &workspaces)
	if len(workspaces.Workspaces) != 1 || workspaces.Workspaces[0].ID != selected.ID {
		t.Fatalf("native workspaces after reopening = %+v", workspaces.Workspaces)
	}
	local("sessions", ungroupedParams, &sessions)
	if len(sessions.Sessions) != 1 || sessions.Sessions[0].ID != ungroupedID || sessions.Sessions[0].WorkspaceID != ungrouped {
		t.Fatalf("ungrouped sessions after reopening = %+v", sessions.Sessions)
	}
	local("sessions", map[string]string{"workspace_id": selected.ID}, &sessions)
	if len(sessions.Sessions) != 1 || sessions.Sessions[0].WorkspaceID != selected.ID {
		t.Fatalf("project sessions after reopening = %+v", sessions.Sessions)
	}
	waitForUngroupedTurns(1)
	ungroupedSend["text"] = "resume without a project"
	desktopTestRequest(t, ctx, native, http.MethodPost, localOrigin+"/desktop/call", "", map[string]any{
		"request_id": "resume-ungrouped", "method": "send", "params": ungroupedSend,
	}, nil)
	waitForUngroupedTurns(2)

	remote("create", map[string]any{"workspace_id": selected.ID, "plan": true}, &created)
	planSession := created.Session.ID
	if created.Session.PlanMode == nil || !*created.Session.PlanMode {
		t.Fatalf("new remote session did not keep its initial mode: %+v", created.Session)
	}
	local("send", map[string]string{"session_id": planSession, "text": fixturePlanPrompt}, nil)
	planQuery := map[string]string{"session_id": planSession}
	var pendingID string
	desktopTestWait(t, ctx, "desktop plan proposal", func() bool {
		var current historySnapshot
		local("history", planQuery, &current)
		if current.Active != nil || current.PendingPlan == nil {
			return false
		}
		if len(current.Turns) != 1 || !current.Turns[0].Planning {
			t.Fatalf("planning history = %+v", current)
		}
		pendingID = current.PendingPlan.ProposalTurnID
		return pendingID != ""
	})
	approve := map[string]string{"session_id": planSession, "approve_plan": pendingID}
	remote("send", approve, nil)
	select {
	case <-continuing:
	case <-ctx.Done():
		t.Fatal("approved plan did not continue after the first model response")
	}
	remote("plan_mode", map[string]any{"session_id": planSession, "plan": false}, nil)
	releasePlan()
	desktopTestWait(t, ctx, "desktop plan pause", func() bool {
		var current historySnapshot
		local("history", planQuery, &current)
		return current.Active == nil && current.Plan != nil && current.Plan.Status == "paused" &&
			current.Session.PlanMode != nil && !*current.Session.PlanMode
	})
	local("plan_mode", map[string]any{"session_id": planSession, "plan": true}, nil)
	desktopTestRequest(t, ctx, cloud.Client(), http.MethodPost, cloud.URL+"/api/desktop/call", browserToken, map[string]any{
		"device_id": device.ID, "request_id": "resume-approved-plan", "method": "send",
		"params": map[string]string{"session_id": planSession, "resume_plan": pendingID},
	}, nil)
	desktopTestWait(t, ctx, "approved desktop plan completion", func() bool {
		var current historySnapshot
		remote("history", planQuery, &current)
		if current.Active != nil || current.Plan == nil || current.Plan.Status != "completed" {
			return false
		}
		if len(current.Turns) != 3 || current.Turns[2].Planning || current.PendingPlan != nil ||
			current.Session.PlanMode == nil || !*current.Session.PlanMode || current.Plan.Summary != fixturePlanSummary {
			t.Fatalf("approved desktop history = %+v", current)
		}
		return true
	})
	remote("send", approve, nil)
	remote("plan_mode", map[string]any{"session_id": planSession, "plan": false}, nil)
	remote("history", planQuery, &history)
	if history.Session.PlanMode == nil || *history.Session.PlanMode || len(history.Turns) != 3 {
		t.Fatalf("plan mode and approval after retry = %+v", history)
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

func desktopTestModel(w http.ResponseWriter, r *http.Request, onContinuation func()) {
	var request struct {
		Input []struct {
			Type    string          `json:"type"`
			CallID  string          `json:"call_id"`
			Content json.RawMessage `json:"content"`
		} `json:"input"`
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, "Invalid fixture model request", http.StatusBadRequest)
		return
	}
	const callID = "call_fixture_write"
	item := map[string]any{"id": "fc_fixture_write", "type": "function_call", "call_id": callID, "name": "write", "status": "completed"}
	arguments, _ := json.Marshal(map[string]string{"path": fixtureFilename, "content": fixtureContents})
	item["arguments"] = string(arguments)
	var plan, continued, marked, wrote, canWrite bool
	for _, tool := range request.Tools {
		canWrite = canWrite || tool.Name == "write"
	}
	for _, input := range request.Input {
		plan = plan || bytes.Contains(input.Content, []byte(fixturePlanPrompt))
		continued = continued || bytes.Contains(input.Content, []byte(fixturePlanProgress))
		marked = marked || input.Type == "function_call_output" && input.CallID == "call_fixture_plan"
		wrote = wrote || input.Type == "function_call_output" && input.CallID == callID
	}
	var reply string
	if plan {
		switch {
		case !canWrite:
			reply = "<proposed_plan>\n# Verify the desktop marker\nInspect the working directory and confirm the marker can be written.\n</proposed_plan>"
		case marked:
			reply = fixturePlanSummary
		case !continued:
			reply = fixturePlanProgress
		default:
			onContinuation()
			item = map[string]any{"id": "fc_fixture_plan", "type": "function_call", "call_id": "call_fixture_plan", "name": "update_plan", "status": "completed",
				"arguments": `{"plan":[{"step":"Verify the desktop marker workflow","status":"completed"}],"status":"completed","summary":"` + fixturePlanSummary + `"}`}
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

func desktopTestRequest(t *testing.T, ctx context.Context, client *http.Client, method, target, token string, input, output any) {
	t.Helper()
	_, data := desktopTestResponse(t, ctx, client, method, target, token, input, http.StatusOK)
	if output != nil {
		if err := json.Unmarshal(data, output); err != nil {
			t.Fatalf("decode %s: %v", target, err)
		}
	}
}

func desktopTestResponse(t *testing.T, ctx context.Context, client *http.Client, method, target, token string, input any, status int) (http.Header, []byte) {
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

func desktopTestWait(t *testing.T, ctx context.Context, description string, check func() bool) {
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
