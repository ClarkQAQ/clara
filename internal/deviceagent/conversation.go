package deviceagent

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"clara/pkg/appwire"
	acp "github.com/coder/acp-go-sdk"
)

type callParams struct {
	TaskID      string  `json:"task_id"`
	TaskBefore  int64   `json:"task_before,string"`
	TaskAfter   int64   `json:"task_after,string"`
	RuntimeMode *string `json:"runtime_mode"`
	WorkspaceID string  `json:"workspace_id"`
	SessionID   string  `json:"session_id"`
	TurnID      string  `json:"turn_id"`
	Hash        string  `json:"hash"`
	Offset      int     `json:"offset"`
	Thumbnail   bool    `json:"thumbnail"`
	Cursor      string  `json:"cursor"`
	Before      *int    `json:"before"`
	Text        string  `json:"text"`
	Model       string  `json:"model"`
	Effort      string  `json:"effort"`
	Plan        *bool   `json:"plan"`
	PlanID      string  `json:"plan_id"`
	ApprovePlan string  `json:"approve_plan"`
	ResumePlan  string  `json:"resume_plan"`
	Images      []struct {
		Data      string `json:"data"`
		MediaType string `json:"mediaType"`
		Filename  string `json:"filename"`
	} `json:"images"`
	Answers map[string]string `json:"answers"`
	Dismiss bool              `json:"dismiss"`
}

type sessionSnapshot struct {
	appwire.Session
	WorkspaceID string `json:"workspace_id,omitempty"`
}

type historySnapshot struct {
	AttachmentRead bool                  `json:"attachmentRead,omitempty"`
	Session        sessionSnapshot       `json:"session"`
	Turns          []appwire.Turn        `json:"turns"`
	Before         int                   `json:"before"`
	Active         *activeTurn           `json:"active,omitempty"`
	Plan           *appwire.PlanWorkflow `json:"plan,omitempty"`
	PendingPlan    *appwire.PlanWorkflow `json:"pendingPlan,omitempty"`
}

var (
	errSession         = fail("session_not_found", "Conversation is unavailable")
	errBusy            = fail("session_busy", "A turn is already running")
	errPlanUnsupported = fail("plan_workflow_unavailable", "This device does not support plan execution")
)

func (p *profile) call(ctx context.Context, requestID, method string, raw json.RawMessage) (any, error) {
	if p.ctx.Err() != nil {
		return nil, ErrSignedOut
	}
	var input callParams
	if len(raw) > 0 && json.Unmarshal(raw, &input) != nil {
		return nil, errInvalid
	}
	folders, err := p.workspaces()
	if err != nil {
		return nil, err
	}
	if method == "workspaces" {
		for i := range folders {
			folders[i].Path = ""
		}
		return struct {
			Workspaces []workspace `json:"workspaces"`
		}{folders}, nil
	}
	switch method {
	case "sessions", "history", "task_history", "attachment_read", "stop", "answer", "create", "send", "plan_mode", "discard_plan":
	default:
		return nil, errInvalid
	}
	if (method == "create" || method == "send") && (requestID == "" || len(requestID) > 128) {
		return nil, errInvalid
	}
	if method == "send" {
		hasMessage := strings.TrimSpace(input.Text) != "" || len(input.Images) > 0
		hasPlanAction := input.ApprovePlan != "" || input.ResumePlan != ""
		if hasMessage == hasPlanAction || (input.ApprovePlan != "" && input.ResumePlan != "") ||
			len(input.Text) > 256<<10 || len(input.ApprovePlan) > 128 || len(input.ResumePlan) > 128 {
			return nil, errInvalid
		}
	}
	if method == "history" && input.Before != nil && *input.Before < -1 {
		return nil, errInvalid
	}
	if method == "create" || method == "send" || method == "answer" || method == "stop" || method == "plan_mode" || method == "discard_plan" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(p.ctx, 25*time.Second)
		defer cancel()
	}
	if method == "create" || (method == "sessions" && input.WorkspaceID != "") {
		index := slices.IndexFunc(folders, func(folder workspace) bool { return folder.ID == input.WorkspaceID })
		if index < 0 {
			return nil, errWorkspace
		}
		folder := folders[index]
		if method == "create" {
			if path, err := filepath.EvalSymlinks(folder.Path); err != nil || path != folder.Path {
				return nil, errWorkspace
			}
			active, err := p.worker(ctx, true)
			if err != nil {
				return nil, err
			}
			return active.create(ctx, folder, requestID, input.Plan)
		}
		folders = []workspace{folder}
	}
	active, err := p.worker(ctx, method == "send")
	if err != nil {
		return nil, err
	}
	if method == "sessions" {
		return active.sessions(ctx, input, folders)
	}
	if input.SessionID == "" || len(input.SessionID) > 128 {
		return nil, errInvalid
	}
	if method != "history" {
		input.Before = new(int)
	}
	history, err := active.history(ctx, input)
	if err != nil {
		return nil, err
	}
	snapshot, authorized := exposeSession(history.Session, folders)
	if !authorized {
		return nil, errSession
	}
	switch method {
	case "attachment_read":
		req := appwire.Request{SessionID: input.SessionID, RunID: input.TurnID, Offset: input.Offset,
			Attachments: []appwire.Attachment{{Hash: input.Hash}}}
		if input.Thumbnail {
			req.Kind = "thumbnail"
		}
		var chunk appwire.AttachmentChunk
		if err := active.extension(ctx, "session/attachment", req, &chunk); err != nil {
			return nil, fail("attachment_unavailable", "The image is unavailable")
		}
		return chunk, nil
	case "task_history":
		var page appwire.TaskPage
		err := active.extension(ctx, "session/task_history", appwire.Request{SessionID: input.SessionID, TaskID: input.TaskID, TaskBefore: input.TaskBefore, TaskAfter: input.TaskAfter}, &page)
		return page, err
	case "history":
		result := historySnapshot{Session: snapshot, Turns: history.Turns, Before: history.Before, Plan: history.Plan, PendingPlan: history.PendingPlan,
			AttachmentRead: history.AttachmentRead}
		active.mu.Lock()
		if run := active.runs[input.SessionID]; run != nil &&
			(!run.done || (run.Error != "" && !slices.ContainsFunc(history.Turns, func(turn appwire.Turn) bool { return turn.Status == "failed" && turn.Prompt == run.Prompt }))) {
			current := run.activeTurn
			current.Tools = slices.Clone(current.Tools)
			current.Activity = history.Activity
			current.Images = history.ActiveImages
			result.Active = &current
		}
		active.mu.Unlock()
		return result, nil
	case "send":
		return nil, p.send(ctx, active, history.Session, input, requestID)
	case "stop":
		return nil, active.stop(ctx, input.SessionID)
	case "answer":
		return nil, active.answer(input.SessionID, input.Answers, input.Dismiss)
	case "plan_mode":
		if input.Plan == nil {
			return nil, errInvalid
		}
		return nil, active.changePlan(ctx, history.Session, "session/plan_mode",
			appwire.Request{SessionID: input.SessionID, PlanMode: input.Plan})
	case "discard_plan":
		if input.PlanID == "" || len(input.PlanID) > 128 {
			return nil, errInvalid
		}
		return nil, active.changePlan(ctx, history.Session, "session/discard_plan",
			appwire.Request{SessionID: input.SessionID, RunID: input.PlanID})
	}
	return nil, errInvalid
}

func exposeSession(session appwire.Session, folders []workspace) (sessionSnapshot, bool) {
	for _, folder := range folders {
		if session.Cwd == folder.Path {
			session.Root, session.Cwd = "", ""
			return sessionSnapshot{Session: session, WorkspaceID: folder.ID}, true
		}
	}
	return sessionSnapshot{}, false
}

func (w *worker) create(ctx context.Context, folder workspace, requestID string, plan *bool) (any, error) {
	w.opMu.Lock()
	defer w.opMu.Unlock()
	key := "remote:" + folder.ID + ":" + requestID

	type creation struct {
		Session sessionSnapshot `json:"session"`
	}
	if previous, ok := w.created[key]; ok {
		return creation{previous}, nil
	}
	response, err := w.conn.NewSession(ctx, acp.NewSessionRequest{Cwd: folder.Path, McpServers: []acp.McpServer{}})
	if err != nil {
		return nil, err
	}
	var options appwire.Options
	_ = w.extension(ctx, "config/get", appwire.Request{Cwd: folder.Path}, &options)
	session := appwire.Session{ID: string(response.SessionId), Cwd: folder.Path, Selection: options.Selection,
		Updated: time.Now().Format(time.RFC3339Nano)}
	if w.planWorkflow {
		if plan != nil {
			if err := w.setPlanMode(ctx, session.ID, plan); err != nil {
				return nil, err
			}
			session.PlanMode = plan
		} else {
			history, err := w.history(ctx, callParams{SessionID: session.ID, Before: new(int)})
			if err == nil {
				session.PlanMode = history.Session.PlanMode
			}
		}
	}
	w.mu.Lock()
	w.open[session.ID] = session
	w.mu.Unlock()
	result, _ := exposeSession(session, []workspace{folder})
	w.created[key] = result
	return creation{result}, nil
}

func (w *worker) sessions(ctx context.Context, input callParams, folders []workspace) (any, error) {
	query := acp.ListSessionsRequest{}
	if input.Cursor != "" {
		query.Cursor = &input.Cursor
	}
	if input.WorkspaceID != "" {
		query.Cwd = &folders[0].Path
	}
	result := struct {
		Sessions []sessionSnapshot `json:"sessions"`
		Cursor   string            `json:"cursor,omitempty"`
	}{Sessions: []sessionSnapshot{}}
	seen := map[string]bool{}
	for {
		response, err := w.conn.ListSessions(ctx, query)
		if err != nil {
			return nil, err
		}
		for _, item := range response.Sessions {
			id := string(item.SessionId)
			seen[id] = true
			session := appwire.Session{ID: id, Cwd: item.Cwd}
			if item.Title != nil {
				session.Title = *item.Title
			}
			if item.UpdatedAt != nil {
				session.Updated = *item.UpdatedAt
			}
			if view, ok := exposeSession(session, folders); ok {
				result.Sessions = append(result.Sessions, view)
			}
		}
		if response.NextCursor == nil {
			break
		}
		if len(result.Sessions) >= 50 {
			result.Cursor = *response.NextCursor
			break
		}
		query.Cursor = response.NextCursor
	}
	if input.Cursor == "" {
		w.mu.Lock()
		for _, item := range w.open {
			if seen[item.ID] || (input.WorkspaceID != "" && item.Cwd != *query.Cwd) {
				continue
			}
			if view, ok := exposeSession(item, folders); ok {
				result.Sessions = append(result.Sessions, view)
			}
		}
		w.mu.Unlock()
	}
	slices.SortStableFunc(result.Sessions, func(a, b sessionSnapshot) int { return strings.Compare(b.Updated, a.Updated) })
	return result, nil
}

func (w *worker) history(ctx context.Context, input callParams) (appwire.History, error) {
	before := -1
	if input.Before != nil {
		before = *input.Before
	}
	var result appwire.History
	if err := w.extension(ctx, "session/history", appwire.Request{SessionID: input.SessionID, Before: before}, &result); err == nil {
		if w.planWorkflow && result.Session.PlanMode == nil {
			result.Session.PlanMode = new(false)
		}
		return result, nil
	}
	w.mu.Lock()
	draft, ok := w.open[input.SessionID]
	w.mu.Unlock()
	if !ok {
		return appwire.History{}, errSession
	}
	return appwire.History{Session: draft, Turns: []appwire.Turn{}}, nil
}

func (p *profile) send(ctx context.Context, active *worker, session appwire.Session, input callParams, requestID string) error {
	active.opMu.Lock()
	defer active.opMu.Unlock()
	key := "remote:" + session.ID + ":" + requestID

	seen, err := p.sendReceipt(key, false)
	if err != nil || seen {
		return err
	}
	if !active.planWorkflow && (input.ApprovePlan != "" || input.ResumePlan != "") {
		return errPlanUnsupported
	}
	active.mu.Lock()
	run := active.runs[session.ID]
	busy := run != nil && !run.done
	active.mu.Unlock()
	if busy {
		return errBusy
	}
	if err := active.openSession(ctx, session); err != nil {
		return err
	}
	if err := active.configure(ctx, session, input); err != nil {
		return err
	}
	if _, err := p.sendReceipt(key, true); err != nil {
		return err
	}
	mode := session.Selection.RuntimeMode
	if input.RuntimeMode != nil {
		mode = *input.RuntimeMode
	}
	prompt := input.Text
	if input.ApprovePlan != "" && input.Plan != nil {
		prompt = appwire.PlanApprovalPrompt
	}
	promptCtx, cancel := context.WithCancel(active.ctx)
	active.mu.Lock()
	active.runs[session.ID] = &execution{
		activeTurn: activeTurn{
			ID: requestID, RuntimeMode: mode, StartedAt: time.Now().UnixMilli(),
			Prompt: prompt, Tools: []appwire.Activity{},
		},
		ready: make(chan struct{}), cancel: cancel,
	}
	active.mu.Unlock()
	go active.prompt(promptCtx, session.ID, input, requestID)
	return nil
}

// The caller holds opMu.
func (w *worker) openSession(ctx context.Context, session appwire.Session) error {
	path, err := filepath.EvalSymlinks(session.Cwd)
	if err != nil || path != session.Cwd {
		return errWorkspace
	}
	w.mu.Lock()
	_, opened := w.open[session.ID]
	w.mu.Unlock()
	if opened {
		return nil
	}
	if _, err := w.conn.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: acp.SessionId(session.ID),
		Cwd: session.Cwd, McpServers: []acp.McpServer{}}); err != nil {
		return err
	}
	w.mu.Lock()
	w.open[session.ID] = session
	w.mu.Unlock()
	return nil
}

func (w *worker) changePlan(ctx context.Context, session appwire.Session, method string, input appwire.Request) error {
	if !w.planWorkflow {
		return errPlanUnsupported
	}
	w.opMu.Lock()
	defer w.opMu.Unlock()
	if err := w.openSession(ctx, session); err != nil {
		return err
	}
	if method == "session/plan_mode" {
		return w.setPlanMode(ctx, input.SessionID, input.PlanMode)
	}
	var result struct{}
	return w.extension(ctx, method, input, &result)
}

func (p *profile) sendReceipt(key string, record bool) (bool, error) {
	p.receiptMu.Lock()
	defer p.receiptMu.Unlock()
	path := filepath.Join(p.home, "send-receipts.json")
	var items []string
	if err := readJSON(path, &items); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if slices.Contains(items, key) {
		return true, nil
	}
	if record {
		items = append(items, key)
		return false, writeJSON(path, items[max(0, len(items)-2048):])
	}
	return false, nil
}

func (w *worker) stop(ctx context.Context, session string) error {
	w.opMu.Lock()
	defer w.opMu.Unlock()
	w.mu.Lock()
	run := w.runs[session]
	w.mu.Unlock()
	if run == nil {
		return nil
	}
	cancel := acp.CancelNotification{SessionId: acp.SessionId(session)}
	if err := w.conn.Cancel(ctx, cancel); err != nil {
		return err
	}
	// The first cancel can race the agent's handling of session/prompt.
	go func() {
		timer := time.NewTicker(100 * time.Millisecond)
		defer timer.Stop()
		timeout, done := context.WithTimeout(w.ctx, 5*time.Second)
		defer done()
		for {
			select {
			case <-timeout.Done():
				return
			case <-run.ready:
				return
			case <-timer.C:
				w.opMu.Lock()
				w.mu.Lock()
				active := w.runs[session] == run && !run.done
				w.mu.Unlock()
				if active {
					_ = w.conn.Cancel(timeout, cancel)
				}
				w.opMu.Unlock()
				if !active {
					return
				}
			}
		}
	}()
	return nil
}
