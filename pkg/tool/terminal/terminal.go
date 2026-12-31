// Package terminal manages interactive shell windows and their persisted state.
package terminal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"clara/pkg/codemode"
	"clara/pkg/util/errs"
	"clara/pkg/util/id"
	"github.com/dlclark/regexp2/v2"
)

// Backend exchanges offset-addressed frames with a machine. Only "open"
// creates a shell. All later operations attach by terminal ID, even after restart.
type Backend func(context.Context, Request) (Frame, error)

// SSHTarget identifies the original login independently of a mutable SSH alias.
type SSHTarget struct {
	Fingerprint, Username string
}

type Request struct {
	actor             string
	follow            bool
	Passive           bool      `json:"-"`
	AllowPendingClose bool      `json:"-"`
	SSHTarget         SSHTarget `json:"-"`
	Op, ID, Cwd, Key  string
	Background        bool   `json:",omitempty"`
	Input             string `json:",omitempty"`
	Pauses            []int  `json:",omitempty"`
	Cols, Rows        int
	Offset            int64
	State             json.RawMessage `json:",omitempty"`
}

type Frame struct {
	SSHTarget                            SSHTarget       `json:"-"`
	PendingClose                         bool            `json:"-"`
	Cwd                                  string          `json:",omitempty"`
	Output                               []byte          `json:",omitempty"`
	State                                json.RawMessage `json:",omitempty"`
	Foreground                           string          `json:",omitempty"`
	ExitCode                             *int            `json:",omitempty"`
	Running, Busy, Interrupted, Accepted bool
	ForegroundUnknown                    bool
}

type terminalAction struct {
	IfIdle     bool     `json:"ifIdle,omitempty"`
	Follow     bool     `json:"follow,omitempty"`
	Op         string   `json:"op"`
	Window     any      `json:"window,omitempty"`
	Name       string   `json:"name,omitempty"`
	Cwd        string   `json:"cwd,omitempty"`
	Command    string   `json:"command,omitempty"`
	Keys       []string `json:"keys,omitempty"`
	Text       string   `json:"text,omitempty"`
	Cols       int      `json:"cols,omitempty"`
	Rows       int      `json:"rows,omitempty"`
	Offset     *int64   `json:"offset,omitempty"`
	RequestID  string   `json:"requestId,omitempty"`
	Wait       string   `json:"wait,omitempty"`
	Timeout    *float64 `json:"timeout,omitempty"`
	Match      string   `json:"match,omitempty"`
	IgnoreCase bool     `json:"ignoreCase,omitempty"`
	Scrollback int      `json:"scrollback,omitempty"`
}

type terminalLocation struct {
	Machine string `json:"machine"`
	Folder  string `json:"folder"`
}

func openedLocation(cwd string) terminalLocation {
	if uri, err := url.Parse(cwd); err == nil && strings.Contains(cwd, "://") {
		machine := uri.Scheme
		if uri.Host != "" {
			machine += "://" + uri.Host
		}
		return terminalLocation{Machine: machine, Folder: uri.Path}
	}
	return terminalLocation{Machine: "local", Folder: cwd}
}

type terminalSummary struct {
	Location          terminalLocation `json:"location"`
	Number            int              `json:"window"`
	ID                string           `json:"terminal"`
	Name              string           `json:"name"`
	Cwd               string           `json:"cwd"`
	Opener            string           `json:"opener"`
	Running           bool             `json:"running"`
	Status            string           `json:"status"`
	Cols              int              `json:"cols"`
	Rows              int              `json:"rows"`
	Size              int64            `json:"size"`
	ExitCode          *int             `json:"exitCode,omitempty"`
	Foreground        string           `json:"foreground,omitempty"`
	ForegroundUnknown bool             `json:"foregroundUnknown,omitempty"`
	Unread            bool             `json:"unread"`
	Error             string           `json:"error,omitempty"`
}

type terminalAnswer struct {
	Control string `json:"control,omitempty"`
	terminalSummary
	Output     string `json:"output"`
	Offset     int64  `json:"offset"`
	NextOffset int64  `json:"nextOffset"`
	Screen     bool   `json:"screen"`
	Skipped    int    `json:"skipped"`
	Waited     string `json:"waited,omitempty"`
}

type terminalWindow struct {
	terminalSummary
	SSHTarget SSHTarget `json:",omitzero"`
	History   []byte
	Shell     json.RawMessage `json:",omitempty"`
	Cursor    int64
	Busy      bool
	Driver    string
	seen      map[string]int64
	io        sync.Mutex
	screen    terminalScreen
	watching  bool
	lastRead  time.Time
}

type terminalReceipt struct {
	Input    json.RawMessage
	Terminal string
	Start    int64
	Deadline time.Time
	Accepted bool
	Result   json.RawMessage `json:",omitempty"`
	Error    string
}

type terminalState struct {
	Windows map[string]*terminalWindow
	Calls   map[string]*terminalReceipt
}

// Manager owns a single conversation's windows. UI reads never advance
// the shared agent cursor. Calls persist their intent before any remote input.
type Manager struct {
	mu sync.Mutex
	terminalState
	backend          Backend
	validateOpen     func(string) error
	currentDirectory func() string
	save             func([]byte) error
	saveHosted       func([]byte, map[string]Listing) error
	monitorHosted    bool
	ctx              context.Context
	cancel           context.CancelFunc
	pending          map[string]chan struct{}
}

func NewManager(backend Backend, save func([]byte) error) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{terminalState: terminalState{Windows: map[string]*terminalWindow{}, Calls: map[string]*terminalReceipt{}}, backend: backend, save: save, ctx: ctx, cancel: cancel, pending: map[string]chan struct{}{}}
}

// SetValidateOpen checks the target before creating a window or closing one
// for restart. The check runs under the manager lock and must not block.
func (m *Manager) SetValidateOpen(validate func(cwd string) error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.validateOpen = validate
}

// SetCurrentDirectory includes the host workspace in viewer listings.
// Tool listings retain their existing schema.
func (m *Manager) SetCurrentDirectory(current func() string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.currentDirectory = current
}

// Listing identifies a hosted process without retaining input or output.
type Listing struct {
	ID, Cwd, Name, Status string
	Foreground            string
	ForegroundUnknown     bool
	Number                int
	SSHTarget             SSHTarget
}

// NewHostedManager checkpoints a separate directory of hosted processes
// in the same transaction as their session state. A "closing" listing requests
// that the host unlink that ID and retry shutdown outside the session.
func NewHostedManager(backend Backend, save func([]byte, map[string]Listing) error) *Manager {
	m := NewManager(backend, nil)
	m.saveHosted = save
	return m
}

// MonitorHosted collects output from detached hosts once per window, regardless
// of the number of viewers. Viewer lists can then read the shared snapshot.
func (m *Manager) MonitorHosted() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.monitorHosted = true
	for _, w := range m.Windows {
		// Give an initial foreground read priority when restoring a session.
		if w.lastRead.IsZero() {
			w.lastRead = time.Now()
		}
		m.startWatch(w)
	}
}

func (m *Manager) Restore(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	var state terminalState
	if err := json.Unmarshal(data, &state); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.Windows) != 0 || len(m.pending) != 0 {
		return errs.ErrConflict
	}
	if state.Windows != nil {
		m.Windows = state.Windows
	}
	if state.Calls != nil {
		m.Calls = state.Calls
	}
	for _, w := range m.Windows {
		if w.Location.Machine == "" {
			w.Location = openedLocation(w.Cwd)
		}
		if w.Status == "opening" {
			w.Status = "reconnecting"
		}
		w.Driver = ""
		w.seen = map[string]int64{}
	}
	return nil
}

func (m *Manager) checkpoint() error {
	return m.checkpointClose("")
}

func (m *Manager) checkpointClose(pendingID string) error {
	if m.save == nil && m.saveHosted == nil {
		return nil
	}
	data, err := json.Marshal(m.terminalState)
	if err != nil {
		return err
	}
	if m.saveHosted == nil {
		return m.save(data)
	}
	list := make(map[string]Listing, len(m.Windows))
	for id, w := range m.Windows {
		list[id] = Listing{ID: id, Cwd: w.Cwd, Name: w.Name, Status: w.Status, Number: w.Number, SSHTarget: w.SSHTarget,
			Foreground: w.Foreground, ForegroundUnknown: w.ForegroundUnknown}
	}
	if pendingID != "" {
		list[pendingID] = Listing{ID: pendingID, Status: "closing"}
	}
	return m.saveHosted(data, list)
}

// Close releases the host's connection. Hosted processes survive a client close.
func (m *Manager) Close() error {
	m.cancel()
	m.mu.Lock()
	windows := slices.Collect(maps.Values(m.Windows))
	m.mu.Unlock()
	var err error
	for _, w := range windows {
		err = errors.Join(err, m.exchange(context.Background(), w, Request{Op: "detach"}))
	}
	return err
}

// Forget releases local resources after the session was removed. Persistent
// hosts are stopped separately using their saved routing information.
func (m *Manager) Forget() error {
	m.mu.Lock()
	m.save = nil
	m.saveHosted = nil
	m.mu.Unlock()
	return m.Close()
}

// Destroy closes every window, including the ones whose shells have ended.
func (m *Manager) Destroy(ctx context.Context) error {
	m.cancel()
	m.mu.Lock()
	windows := slices.Collect(maps.Values(m.Windows))
	m.mu.Unlock()
	var err error
	for _, w := range windows {
		err = errors.Join(err, m.exchange(ctx, w, Request{Op: "close"}))
	}
	return err
}

func (m *Manager) lookup(window any) *terminalWindow {
	ref := fmt.Sprint(window)
	if w := m.Windows[ref]; w != nil {
		return w
	}
	if _, named := window.(string); named {
		for _, w := range m.Windows {
			if ref != "" && w.Name == ref {
				return w
			}
		}
	}
	for _, w := range m.Windows {
		if strconv.Itoa(w.Number) == ref {
			return w
		}
	}
	return nil
}

var ErrNameExists = errs.New(errs.CodeConflict, "terminal window name already exists")

func (m *Manager) nameTaken(name string) bool {
	w := m.lookup(name)
	return name != "" && w != nil && (w.Name == name || w.ID == name)
}

func (m *Manager) create(a terminalAction, person bool) (*terminalWindow, error) {
	if m.nameTaken(a.Name) {
		return nil, ErrNameExists
	}
	n := 1
	for m.lookup(n) != nil {
		n++
	}
	if a.Cols == 0 {
		a.Cols = 120
	}
	if a.Rows == 0 {
		a.Rows = 40
	}
	opener := "agent"
	if person {
		opener = "person"
	}
	w := &terminalWindow{terminalSummary: terminalSummary{Location: openedLocation(a.Cwd), Number: n, ID: id.New("term"), Name: a.Name, Cwd: a.Cwd, Opener: opener, Cols: a.Cols, Rows: a.Rows, Running: true, Status: "opening"}, seen: map[string]int64{}}
	m.Windows[w.ID] = w
	return w, nil
}

// A rename changes only session metadata. Save it and its replay result together.
func (m *Manager) renameLocked(w *terminalWindow, a terminalAction, actor, key string, receipt *terminalReceipt) ([]byte, error) {
	name := strings.TrimSpace(a.Name)
	if name != w.Name && m.nameTaken(name) {
		return nil, ErrNameExists
	}
	answer := w.answer(actor, a, w.position(actor), "")
	answer.Name = name
	body, err := json.Marshal(answer)
	if err != nil || name == w.Name && key == "" {
		return body, err
	}
	if key != "" {
		receipt.Result = slices.Clone(body)
		m.Calls[key] = receipt
	}
	previous := w.Name
	w.Name = name
	if err := m.checkpoint(); err != nil {
		w.Name = previous
		delete(m.Calls, key)
		return nil, err
	}
	return body, nil
}

func (m *Manager) exchange(ctx context.Context, w *terminalWindow, r Request) error {
	w.io.Lock()
	defer w.io.Unlock()
	return m.exchangeLocked(ctx, w, r, nil)
}

func (m *Manager) exchangeLocked(ctx context.Context, w *terminalWindow, r Request, closeReceipt *terminalReceipt) error {
	m.mu.Lock()
	if m.Windows[w.ID] != w {
		m.mu.Unlock()
		return errs.ErrNotFound
	}
	if m.ctx.Err() != nil && r.Op != "close" && r.Op != "detach" {
		m.mu.Unlock()
		return context.Canceled
	}
	if r.Op == "resize" && w.Driver != "" && w.Driver != r.actor {
		m.mu.Unlock()
		if r.follow {
			return nil
		}
		return errors.New("another viewer controls the terminal size")
	}
	if !w.Running && r.Op == "send" {
		m.mu.Unlock()
		return errors.New("terminal has exited")
	}
	if (!w.Running || w.Status == "opening") && r.Op == "read" {
		m.mu.Unlock()
		return nil
	}
	r.ID, r.Cwd, r.Offset, r.State = w.ID, w.Cwd, w.Size, w.Shell
	r.SSHTarget = w.SSHTarget
	r.AllowPendingClose = closeReceipt != nil && m.saveHosted != nil
	r.Background = r.Op == "read" && r.actor == ""
	if r.Cols == 0 {
		r.Cols, r.Rows = w.Cols, w.Rows
	}
	m.mu.Unlock()
	frame, err := m.backend(ctx, r)
	m.mu.Lock()
	w.lastRead = time.Now()
	if r.Op == "open" {
		w.SSHTarget = frame.SSHTarget
	}
	if frame.Cwd != "" {
		w.Cwd = frame.Cwd
		if r.Op == "open" {
			w.Location = openedLocation(frame.Cwd)
		}
	}
	if err != nil {
		if r.Op == "open" && !frame.Accepted && !errors.Is(err, codemode.ErrUncertain) && ctx.Err() == nil {
			delete(m.Windows, w.ID)
		} else if w.Running && (ctx.Err() == nil || r.Op == "open") && !errs.IsCode(err, errs.CodeForbidden) && !errs.IsCode(err, errs.CodeUnauthorized) {
			changed := w.Status != "reconnecting" || w.Error != err.Error()
			w.Status, w.Error = "reconnecting", err.Error()
			m.startWatch(w)
			if r.Op == "read" {
				err = nil
				if changed {
					err = m.checkpoint()
				}
				m.mu.Unlock()
				return err
			}
		}
		err = errors.Join(err, m.checkpoint())
		m.mu.Unlock()
		return err
	}
	if r.Op == "close" {
		pendingID := ""
		if frame.PendingClose {
			pendingID = w.ID
		}
		delete(m.Windows, w.ID)
		if closeReceipt != nil {
			closeReceipt.Result = closedTerminal(w, frame.PendingClose)
		}
		if err = m.checkpointClose(pendingID); err != nil {
			m.Windows[w.ID] = w
			// Keep the saved intent bound to this ID. A later retry by window
			// number must never resolve to another shell after number reuse.
			if r.Key != "" {
				intent := *closeReceipt
				intent.Result = nil
				m.Calls[r.Key] = &intent
			}
		} else {
			w.Status, w.Running, w.Foreground, w.ForegroundUnknown = "closed", false, "", false
		}
		m.mu.Unlock()
		return err
	}
	if r.Op == "detach" && frame.State == nil {
		m.mu.Unlock()
		return nil
	}
	if r.actor != "" && (r.Op == "open" || r.Op == "send" || r.Op == "resize") {
		w.Driver = r.actor
	}
	status := "running"
	if !frame.Running {
		status = "exited"
	}
	if frame.Interrupted {
		status = "interrupted"
	}
	changed := len(frame.Output) > 0 || w.Status != status || frame.Busy != w.Busy || frame.Foreground != w.Foreground || frame.ForegroundUnknown != w.ForegroundUnknown || !bytes.Equal(frame.State, w.Shell) || w.Cols != r.Cols || w.Rows != r.Rows
	w.Running, w.Busy, w.ExitCode, w.Status, w.Error = frame.Running, frame.Busy, frame.ExitCode, status, ""
	w.Foreground = frame.Foreground
	w.ForegroundUnknown = frame.ForegroundUnknown
	w.Cols, w.Rows = r.Cols, r.Rows
	w.Shell = frame.State
	w.History = append(w.History, frame.Output...)
	w.Size = int64(len(w.History))
	if r.Key != "" && frame.Accepted {
		if receipt := m.Calls[r.Key]; receipt != nil && !receipt.Accepted {
			receipt.Accepted = true
			changed = true
		}
	}
	if changed {
		err = m.checkpoint()
	}
	m.startWatch(w)
	m.mu.Unlock()
	return err
}

func (m *Manager) startWatch(w *terminalWindow) {
	if (w.Busy || (m.monitorHosted && w.Running)) && !w.watching && m.ctx.Err() == nil {
		w.watching = true
		go m.watch(w)
	}
}

// Virtual commands need prompt completion checkpoints. For remote PTYs that
// provide only a read API, reuse the former two-second host sampling cadence
// and skip reads while a foreground viewer is already consuming output.
func (m *Manager) watch(w *terminalWindow) {
	for {
		m.mu.Lock()
		if m.Windows[w.ID] != w || (!w.Busy && (!m.monitorHosted || !w.Running)) {
			w.watching = false
			m.mu.Unlock()
			return
		}
		interval := 2 * time.Second
		if w.Busy {
			interval = 50 * time.Millisecond
		}
		delay := interval - time.Since(w.lastRead)
		m.mu.Unlock()
		if delay > 0 {
			select {
			case <-m.ctx.Done():
				return
			case <-time.After(delay):
				continue
			}
		}
		err := m.exchange(m.ctx, w, Request{Op: "read", Passive: true})
		if err != nil {
			m.mu.Lock()
			w.watching = false
			m.mu.Unlock()
			return
		}
	}
}

// RunningWindows reports the most recently observed count without polling the backend.
func (m *Manager) RunningWindows() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, window := range m.Windows {
		if window.Running {
			count++
		}
	}
	return count
}

func (m *Manager) list(ctx context.Context, actor string) ([]byte, error) {
	m.mu.Lock()
	windows := slices.Collect(maps.Values(m.Windows))
	current := m.currentDirectory
	cached := m.monitorHosted && actor != ""
	m.mu.Unlock()
	out := make([]terminalSummary, 0, len(windows))
	for _, w := range windows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !cached {
			if err := m.exchange(ctx, w, Request{Op: "read", Passive: true}); err != nil && !errors.Is(err, errs.ErrNotFound) {
				return nil, err
			}
		}
		m.mu.Lock()
		if m.Windows[w.ID] == w {
			summary := w.terminalSummary
			summary.Unread = w.position(actor) < w.Size
			out = append(out, summary)
		}
		m.mu.Unlock()
	}
	slices.SortFunc(out, func(a, b terminalSummary) int { return a.Number - b.Number })
	reply := map[string]any{"windows": out}
	if actor != "" && current != nil {
		reply["cwd"] = current()
	}
	return json.Marshal(reply)
}

func (w *terminalWindow) position(actor string) int64 {
	if actor == "" {
		return w.Cursor
	}
	return w.seen[actor]
}

// Action accepts the same JSON operations from Web, TUI, CLI and ACP clients.
// Actor identifies the viewing tab. An empty actor is reserved for Tools.
func (m *Manager) Action(ctx context.Context, actor string, readOnly bool, input []byte) ([]byte, error) {
	var a terminalAction
	if err := json.Unmarshal(input, &a); err != nil {
		return nil, err
	}
	if actor == "" {
		actor = "person"
	}
	if readOnly && a.Op != "list" && a.Op != "capture" && a.Op != "read" {
		return nil, errs.New(errs.CodeForbidden, "terminal is read-only")
	}
	return m.action(ctx, actor, a)
}

func (m *Manager) action(ctx context.Context, actor string, a terminalAction) ([]byte, error) {
	if m.ctx.Err() != nil {
		return nil, errs.ErrConflict
	}
	switch a.Op {
	case "list":
		return m.list(ctx, actor)
	case "release":
		m.mu.Lock()
		if w := m.lookup(a.Window); w != nil && w.Driver == actor {
			w.Driver = ""
		}
		m.mu.Unlock()
		return []byte("{}"), nil
	case "open", "restart", "read", "send", "capture", "close", "resize", "rename":
	default:
		return nil, errors.New("unknown terminal operation")
	}
	if a.Rows < 0 || a.Cols < 0 || a.Rows > math.MaxInt16 || a.Cols > math.MaxInt16 || (a.Rows == 0) != (a.Cols == 0) || a.Op == "resize" && a.Rows == 0 {
		return nil, errors.New("terminal size requires positive 16-bit rows and columns")
	}
	if a.Scrollback < 0 || a.Offset != nil && *a.Offset < 0 {
		return nil, errors.New("negative terminal position")
	}
	wait, err := newTerminalWait(a)
	if err != nil {
		return nil, err
	}
	key := ""
	args, _ := json.Marshal(a)
	if a.RequestID != "" {
		key = actor + "\x00" + a.RequestID
		for {
			m.mu.Lock()
			if done := m.pending[key]; done != nil {
				m.mu.Unlock()
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-done:
					continue
				}
			}
			m.pending[key] = make(chan struct{})
			m.mu.Unlock()
			break
		}
		defer func() { m.mu.Lock(); close(m.pending[key]); delete(m.pending, key); m.mu.Unlock() }()
	}
	m.mu.Lock()
	receipt := m.Calls[key]
	resume := receipt != nil
	var w *terminalWindow
	if resume {
		if !bytes.Equal(receipt.Input, args) {
			m.mu.Unlock()
			return nil, errors.New("terminal request ID reused with different arguments")
		}
		if receipt.Error != "" {
			m.mu.Unlock()
			return nil, errors.New(receipt.Error)
		}
		if receipt.Result != nil {
			m.mu.Unlock()
			return slices.Clone(receipt.Result), nil
		}
		w = m.Windows[receipt.Terminal]
		wait.deadline = receipt.Deadline
	} else {
		w = m.lookup(a.Window)
		if a.Op == "restart" {
			if w == nil || w.Running {
				m.mu.Unlock()
				return nil, errors.New("only an ended window can restart")
			}
			a.Name, a.Cwd, a.Cols, a.Rows = w.Name, w.Cwd, w.Cols, w.Rows
		}
		if (a.Op == "open" || a.Op == "restart") && m.validateOpen != nil {
			if err := m.validateOpen(a.Cwd); err != nil {
				m.mu.Unlock()
				return nil, err
			}
		}
		if a.Op == "restart" {
			m.mu.Unlock()
			if err := m.exchange(ctx, w, Request{Op: "close"}); err != nil {
				return nil, err
			}
			m.mu.Lock()
		}
		if a.Op == "open" || a.Op == "restart" {
			w, err = m.create(a, actor != "")
			if err != nil {
				m.mu.Unlock()
				return nil, err
			}
		}
		if w != nil {
			receipt = &terminalReceipt{Input: args, Terminal: w.ID, Start: w.position(actor), Deadline: wait.deadline}
			if a.Op == "rename" {
				defer m.mu.Unlock()
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				return m.renameLocked(w, a, actor, key, receipt)
			}
			if a.Offset != nil {
				receipt.Start = *a.Offset
			}
			if key != "" {
				m.Calls[key] = receipt
			}
			if key != "" || a.Op == "open" || a.Op == "restart" {
				if err = m.checkpoint(); err != nil {
					delete(m.Calls, key)
					if w.Status == "opening" {
						delete(m.Windows, w.ID)
					}
					m.mu.Unlock()
					return nil, err
				}
			}
		}
	}
	if w == nil {
		m.mu.Unlock()
		return nil, errs.ErrNotFound
	}
	request := Request{Op: a.Op, Key: key, actor: actor, follow: a.Follow}
	if a.Op == "resize" || a.Op == "send" || a.Op == "open" || a.Op == "restart" {
		request.Cols, request.Rows = a.Cols, a.Rows
	}
	switch a.Op {
	case "open", "restart":
		request.Op = "open"
		if a.Command != "" {
			request.Input = a.Command + "\r"
		}
	case "send":
		request.Input, request.Pauses = terminalKeys(a.Text, a.Keys, w.applicationCursor())
	case "capture":
		request.Op, request.Input = "read", ""
	}
	if resume && a.Op != "close" {
		request.Op, request.Input = "read", ""
		request.Cols, request.Rows, request.Pauses = 0, 0, nil
	}
	m.mu.Unlock()
	result, err := m.perform(ctx, actor, w, a, request, wait, receipt, resume)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if m.ctx.Err() != nil || errors.Is(err, codemode.ErrUncertain) {
		return result, err
	}
	if key != "" && err != nil {
		m.mu.Lock()
		if receipt.Result == nil {
			receipt.Error = err.Error()
		}
		saveErr := m.checkpoint()
		m.mu.Unlock()
		err = errors.Join(err, saveErr)
	}
	return result, err
}

func closedTerminal(w *terminalWindow, pending bool) json.RawMessage {
	result := map[string]any{"window": w.Number, "terminal": w.ID}
	if pending {
		result["pendingClose"] = true
	}
	data, _ := json.Marshal(result)
	return data
}

func (m *Manager) perform(ctx context.Context, actor string, w *terminalWindow, a terminalAction, r Request, wait terminalWait, receipt *terminalReceipt, resume bool) ([]byte, error) {
	if r.Op == "close" {
		// Check at the time of the click, serialized with input to this window.
		w.io.Lock()
		defer w.io.Unlock()
		if a.IfIdle {
			if err := m.exchangeLocked(ctx, w, Request{Op: "read", Passive: true}, nil); err != nil {
				return nil, err
			}
			m.mu.Lock()
			if w.Running && (w.Foreground != "" || w.ForegroundUnknown || w.Status == "reconnecting") {
				body, err := json.Marshal(struct {
					terminalSummary
					Busy bool `json:"busy"`
				}{w.terminalSummary, true})
				if err == nil && r.Key != "" {
					receipt.Result = slices.Clone(body)
					err = m.checkpoint()
				}
				m.mu.Unlock()
				return body, err
			}
			m.mu.Unlock()
		}
		if err := m.exchangeLocked(ctx, w, r, receipt); err != nil {
			return nil, err
		}
		return slices.Clone(receipt.Result), nil
	}
	start := receipt.Start
	lastChange := time.Now()
	var lastSize int64 = -1
	for {
		err := m.exchange(ctx, w, r)
		m.mu.Lock()
		closedDuringRead := r.Op == "read" && w.Status == "closed" && errors.Is(err, errs.ErrNotFound)
		if err != nil && !closedDuringRead {
			m.mu.Unlock()
			return nil, err
		}
		pending := resume && (a.Op == "send" || a.Op == "open" || a.Op == "restart") && !receipt.Accepted && w.Status != "interrupted"
		if pending {
			if w.Status != "reconnecting" || time.Now().After(wait.deadline) {
				m.mu.Unlock()
				return nil, fmt.Errorf("%w: terminal input interrupted before acknowledgement, not repeated", codemode.ErrUncertain)
			}
		}
		if r.Op == "open" || r.Op == "send" {
			wait.deadline = time.Now().Add(wait.duration)
			receipt.Deadline = wait.deadline
		}
		if start > w.Size {
			m.mu.Unlock()
			return nil, errors.New("terminal output offset exceeds its current size")
		}
		matched := false
		if lastSize != w.Size {
			lastChange = time.Now()
			lastSize = w.Size
			if wait.pattern != nil {
				// History is append-only. A slow expression must not hold up input or
				// another window, and unchanged output only needs to be tested once.
				data := w.History[start:]
				m.mu.Unlock()
				wait.pattern.MatchTimeout = max(time.Millisecond, time.Until(wait.deadline))
				matched, err = wait.pattern.MatchString(terminalPlain(data))
				if err != nil && time.Now().Before(wait.deadline) {
					return nil, err
				}
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				m.mu.Lock()
			}
		}
		waited, done := wait.check(w, matched, lastChange)
		if done && !pending {
			answer := w.answer(actor, a, start, waited)
			if a.Op != "capture" && a.Op != "resize" {
				if actor == "" && a.Offset == nil {
					w.Cursor = max(w.Cursor, answer.NextOffset)
				}
				if actor != "" {
					w.seen[actor] = max(w.seen[actor], answer.NextOffset)
				}
			}
			body, err := json.Marshal(answer)
			if err == nil && r.Key != "" {
				receipt.Result = slices.Clone(body)
				err = m.checkpoint()
			}
			m.mu.Unlock()
			return body, err
		}
		m.mu.Unlock()
		r.Op, r.Input, r.Pauses = "read", "", nil
		r.Rows, r.Cols = 0, 0
		select {
		case <-m.ctx.Done():
			return nil, context.Canceled
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(min(40*time.Millisecond, time.Until(wait.deadline))):
		}
	}
}

type terminalWait struct {
	mode     string
	pattern  *regexp2.Regexp
	deadline time.Time
	duration time.Duration
}

func newTerminalWait(a terminalAction) (terminalWait, error) {
	wait := terminalWait{mode: a.Wait}
	timeout := 10.0
	if a.Op == "send" {
		timeout = 5
	}
	if a.Timeout != nil {
		timeout = *a.Timeout
	}
	if timeout < 0 || timeout > float64(math.MaxInt64)/float64(time.Second) {
		return wait, errors.New("invalid terminal timeout in seconds")
	}
	wait.duration = time.Duration(timeout * float64(time.Second))
	wait.deadline = time.Now().Add(wait.duration)
	if a.Match != "" {
		pattern := strings.TrimPrefix(a.Match, "(?i)")
		if pattern == "" {
			return wait, errors.New("empty match pattern")
		}
		flags := regexp2.ECMAScript | regexp2.Multiline
		if a.IgnoreCase || pattern != a.Match {
			flags |= regexp2.IgnoreCase
		}
		compiled, err := regexp2.Compile(pattern, flags)
		if err != nil {
			return wait, fmt.Errorf("invalid match pattern: %w", err)
		}
		wait.mode, wait.pattern = "match", compiled
		return wait, nil
	}
	if wait.mode == "" {
		wait.mode = "none"
		if a.Op == "open" || a.Op == "send" {
			wait.mode = "quiet"
		}
	}
	switch wait.mode {
	case "quiet", "exit", "none":
		return wait, nil
	default:
		return wait, errors.New("wait must be quiet, exit or none")
	}
}

func (wait terminalWait) check(w *terminalWindow, matched bool, lastChange time.Time) (string, bool) {
	if w.Status == "interrupted" {
		return "interrupted", true
	}
	if wait.mode == "none" {
		return "", true
	}
	if matched {
		return "match", true
	}
	if w.Status == "closed" {
		return "closed", true
	}
	if !w.Running {
		return "exit", true
	}
	if wait.mode == "quiet" && w.Status != "reconnecting" && time.Since(lastChange) >= 500*time.Millisecond {
		return "quiet", true
	}
	if !time.Now().Before(wait.deadline) {
		return "timeout", true
	}
	return "", false
}
