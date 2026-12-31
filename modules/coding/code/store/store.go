// Package code stores Clara Code session checkpoints and visible transcripts.
package code

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	ent "clara/ent/code"
	entsession "clara/ent/code/session"
	"clara/ent/code/sessionturn"
	entturn "clara/ent/code/turn"
	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	modelapi "clara/pkg/model"
	"clara/pkg/tool/goal"
	plantool "clara/pkg/tool/plan"
	"clara/pkg/tool/question"
	"clara/pkg/util/errs"
	"clara/pkg/util/filelock"
	"clara/pkg/util/id"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

var safeID = regexp.MustCompile(`^(session|run)_[a-zA-Z0-9_.-]{1,96}$`)

var (
	ErrInvalidID       = errors.New("invalid session ID")
	ErrProjectMismatch = errors.New("session does not belong to this project")
)

type Meta struct {
	Title                                 string `json:",omitempty"`
	Archived                              bool   `json:",omitempty"`
	Cloud                                 bool   `json:",omitempty"`
	RuntimeMode                           string `json:",omitempty"`
	PathMode                              int    `json:",omitempty"`
	LegacyPathContext                     bool   `json:",omitempty"`
	ID, Project, Cwd, Parent, FirstPrompt string
	Model, Effort                         string
	Provider                              string                  `json:",omitempty"`
	PlanEffort                            string                  `json:",omitempty"`
	PlanModelDefault                      bool                    `json:",omitempty"`
	PlanMode                              *bool                   `json:",omitempty"`
	Questions                             *appwire.QuestionCounts `json:",omitempty"`
	Plan, PendingPlan                     *Plan                   `json:",omitempty"`
	ConvertedPlans                        *convertedPlans         `json:",omitempty"`
	PlanWorkflowInitialized               bool                    `json:",omitempty"`
	ForkPoint                             *ForkPoint              `json:",omitempty"`
	Updated                               time.Time
	LastUsage                             *modelapi.Usage `json:",omitempty"`
	ContextTokens                         *int64          `json:",omitempty"`
	ContextMessageCount                   int             `json:",omitempty"`
	TotalUsage                            modelapi.Usage
	SuggestionUsage                       modelapi.Usage `json:",omitzero"`
	SuggestionCache                       CacheUsage     `json:",omitzero"`
	UsageIncomplete                       bool
	UsageCursor                           uint64
	SessionCache                          CacheUsage `json:",omitzero"`
	RoundCache                            CacheUsage `json:",omitzero"`
	CacheRunID                            string     `json:",omitempty"`
}

type ForkPoint struct {
	AfterTurn int
	Title     string
}

type CompactionMarker struct {
	AfterTurn  int
	AfterFork  bool `json:",omitempty"`
	Compaction Compaction
}

type Cell struct {
	ThoughtStarted time.Time `json:",omitzero"`
	ThoughtAt      time.Time `json:",omitzero"`
	ThoughtLocal   bool      `json:",omitempty"`
	ThoughtRef     string    `json:",omitempty"`
	SubmissionID   string    `json:",omitempty"`
	SubmissionMode string    `json:",omitempty"`
	InputTurnID    string    `json:",omitempty"`
	Kind, Text     string
	QuestionItemID string          `json:",omitempty"`
	Attachments    []Attachment    `json:",omitempty"`
	Tool           *ToolActivity   `json:",omitempty"`
	Compaction     *Compaction     `json:",omitempty"`
	Checklist      *plantool.State `json:",omitempty"`
}

type Turn struct {
	RuntimeMode    string    `json:",omitempty"`
	StartedAt      time.Time `json:",omitzero"`
	FinishedAt     time.Time `json:",omitzero"`
	Status         string    `json:",omitempty"`
	DurationMS     *int64    `json:",omitempty"`
	ID, Prompt     string
	Attachments    []Attachment `json:",omitempty"`
	Cells          []Cell
	Cursor         uint64
	Archived       bool `json:",omitempty"`
	ReplySaved     bool `json:",omitempty"`
	Staged         bool
	Planning       bool    `json:",omitempty"`
	PlanID         string  `json:",omitempty"`
	PlanCompleted  bool    `json:",omitempty"`
	PlanDurationMS *int64  `json:",omitempty"`
	PlanDocument   string  `json:",omitempty"`
	PlanCandidate  *string `json:",omitempty"`
	Internal       bool    `json:",omitempty"`
	Partial        string
	Bytes          int
	StreamedText   string   `json:",omitempty"`
	StreamedCells  []int    `json:",omitempty"`
	Thoughts       Thoughts `json:",omitempty"`
	Failure        *Failure `json:",omitempty"`
	started        time.Time
	planSleeping   bool
}

type checkpoint struct {
	Terminals        json.RawMessage   `json:",omitempty"`
	LastSent         appwire.Selection `json:",omitzero"`
	Questions        []PendingQuestion `json:",omitempty"`
	SkippedQuestions map[string]bool   `json:",omitempty"`
	State            core.State
	Active           *Turn
	Commands         map[string]ToolActivity `json:",omitempty"`
	Compactions      []CompactionMarker      `json:",omitempty"`
	Goal             goal.State              `json:",omitzero"`
	GoalMarkers      []GoalMarker            `json:",omitempty"`
	PlanSteps        plantool.State          `json:",omitzero"`
}

type sessionData struct {
	checkpoint
	Meta                Meta
	Turns               []string
	ModelChanges        []appwire.ModelChange
	rewriteModelChanges bool
}

type Store struct {
	persistTimeout   time.Duration
	home             string
	mu               sync.Mutex
	lock             *os.File
	db               *ent.Client
	draft            bool
	data             sessionData
	compactionCount  uint64
	reply            strings.Builder
	replyTruncated   bool
	observedThoughts Thoughts
	pendingThoughts  []Cell
}

func New(home string, meta Meta) *Store {
	if meta.PathMode == 0 && meta.ID == "" && meta.Parent == "" && meta.Project != "" {
		meta.PathMode = 2
	}
	return &Store{home: home, persistTimeout: core.DefaultPersistTimeout, data: sessionData{Meta: meta}}
}

// NewDraft keeps the initial checkpoint in memory until a run or goal starts.
func NewDraft(home string, meta Meta) *Store {
	store := New(home, meta)
	store.draft = true
	return store
}

func Open(home, sessionID, project string) (*Store, error) {
	return OpenContext(context.Background(), home, sessionID, project)
}

func OpenContext(ctx context.Context, home, sessionID, project string) (*Store, error) {
	if !ValidID(sessionID) {
		return nil, ErrInvalidID
	}
	db, err := openDatabase(ctx, home, false)
	if err != nil {
		return nil, err
	}
	row, err := db.Session.Query().Where(entsession.IDEQ(sessionID)).Select(entsession.FieldProject).Only(ctx)
	if ent.IsNotFound(err) {
		err = os.ErrNotExist
	}
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	if row.Project != project {
		return nil, errors.Join(ErrProjectMismatch, db.Close())
	}
	s := New(home, Meta{})
	s.db = db
	s.persistTimeout = core.ToolLimitsFrom(ctx).PersistTimeout
	if err := s.acquire(sessionID); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	if err := s.restore(ctx, sessionID, &project); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

// OpenTarget acquires the writer lock before reading an offline session. An
// online owner already holds the lock, so polling never reopens the database.
func OpenTarget(ctx context.Context, home, sessionID string) (*Store, error) {
	s := New(home, Meta{})
	if err := s.acquire(sessionID); err != nil {
		return nil, err
	}
	db, err := openDatabase(ctx, home, false)
	if err != nil {
		return nil, errors.Join(err, s.Close())
	}
	s.db = db
	s.persistTimeout = core.ToolLimitsFrom(ctx).PersistTimeout
	if err := s.restore(ctx, sessionID, nil); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

func (s *Store) restore(ctx context.Context, sessionID string, project *string) error {
	row, err := s.db.Session.Query().Where(entsession.IDEQ(sessionID)).
		Select(entsession.FieldMetadata, entsession.FieldCheckpoint, entsession.FieldModelChanges).Only(ctx)
	if ent.IsNotFound(err) {
		return os.ErrNotExist
	}
	if err != nil {
		return err
	}
	meta, err := decodeMeta(row.Metadata)
	if err != nil {
		return err
	}
	if meta.ID != sessionID {
		return errors.New("invalid session metadata")
	}
	if project != nil && meta.Project != *project {
		return ErrProjectMismatch
	}
	data := sessionData{Meta: meta, ModelChanges: row.ModelChanges}
	if err := decodePayload(s.home, row.Checkpoint, &data.checkpoint); err != nil {
		return err
	}
	if data.State.ID != sessionID {
		return errors.New("invalid session checkpoint")
	}
	data.Turns, err = s.db.SessionTurn.Query().Where(sessionturn.SessionIDEQ(sessionID)).
		Order(sessionturn.ByPosition()).Select(sessionturn.FieldTurnID).Strings(ctx)
	if err != nil {
		return err
	}
	if data.LastSent.Model == "" && len(data.Turns) > 0 {
		data.LastSent = meta.Selection()
		for _, change := range data.ModelChanges {
			if change.AfterTurn == len(data.Turns) {
				data.LastSent = change.Previous
				break
			}
		}
	}
	data.LastSent.RuntimeMode = core.NormalizeRuntime(data.LastSent.RuntimeMode)
	if data.Active != nil {
		data.Active.normalizeRuntime()
	}
	data.ModelChanges = sentModelChanges(data.ModelChanges, len(data.Turns))
	data.rewriteModelChanges = len(data.ModelChanges) != len(row.ModelChanges)
	if !data.Meta.PlanWorkflowInitialized && len(data.Turns) > 0 {
		if turn, err := s.readTurn(ctx, s.db.Turn, data.Turns[len(data.Turns)-1]); err == nil {
			data.Meta.adoptLegacyPlan(turn)
		}
	}
	collectUsage(&data.Meta, data.State.Events)
	if data.Meta.ContextMessageCount > 0 || data.Meta.ContextTokens != nil {
		window, err := prompt.LoadWindow(data.State.ContextState)
		if err != nil || !window.Matches(data.State.Messages) || data.Meta.ContextMessageCount > len(data.State.Messages) {
			data.Meta.clearContextUsage()
		}
	}
	data.Meta.Questions = questionCounts(data.Questions)
	s.data = data
	return nil
}

func ValidID(id string) bool {
	return strings.HasPrefix(id, "session_") && safeID.MatchString(id)
}

func (s *Store) acquire(sessionID string) error {
	if !ValidID(sessionID) {
		return ErrInvalidID
	}
	dir := filepath.Join(s.home, "session-locks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lock, err := filelock.Try(filepath.Join(dir, sessionID+".lock"))
	if errors.Is(err, filelock.ErrBusy) {
		return fmt.Errorf("session %s is open in another process: %w", sessionID, filelock.ErrBusy)
	}
	if err != nil {
		return err
	}
	s.lock = lock
	return nil
}

func (s *Store) openWriter(ctx context.Context, sessionID string) error {
	if err := s.acquire(sessionID); err != nil {
		return err
	}
	db, err := openDatabase(ctx, s.home, true)
	if err != nil {
		return errors.Join(err, s.closeLocked())
	}
	s.db = db
	s.persistTimeout = core.ToolLimitsFrom(ctx).PersistTimeout
	return nil
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.draft = false
	return s.closeLocked()
}

func (s *Store) closeLocked() error {
	var err error
	if s.db != nil {
		err = s.db.Close()
		s.db = nil
	}
	if s.lock != nil {
		err = errors.Join(err, s.lock.Close())
		s.lock = nil
	}
	return err
}

func (s *Store) Meta() Meta {
	s.mu.Lock()
	defer s.mu.Unlock()
	meta := s.data.Meta
	if meta.Questions != nil {
		meta.Questions = new(*meta.Questions)
	}
	if meta.ForkPoint != nil {
		meta.ForkPoint = new(*meta.ForkPoint)
	}
	if meta.LastUsage != nil {
		meta.LastUsage = new(*meta.LastUsage)
	}
	if meta.ContextTokens != nil {
		meta.ContextTokens = new(*meta.ContextTokens)
	}
	return meta
}

func (s *Store) Load(ctx context.Context, sessionID string) (core.State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return core.State{}, err
	}
	if (!s.draft && s.db == nil) || sessionID == "" || sessionID != s.data.Meta.ID {
		return core.State{}, errs.ErrNotFound
	}
	state := cloneState(s.data.State)
	// OpenSession settles a run with no resumable script as cancelled, pairing
	// its pending calls and retaining all previously committed history.
	if state.ActiveRun != "" && len(state.Script) != 0 && core.RetiredTool(state.Staged, state.Script) != "" {
		state.Script = nil
	}
	return state, nil
}

func (s *Store) Save(ctx context.Context, state core.State) (err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	started := time.Now()
	next := s.data
	first := s.db == nil
	if first && next.Meta.ID == "" {
		s.persistTimeout = core.ToolLimitsFrom(ctx).PersistTimeout
		if !ValidID(state.ID) {
			return ErrInvalidID
		}
		next.Meta.ID = state.ID
	}
	if state.ID != next.Meta.ID || state.Revision != next.State.Revision+1 ||
		(first && !s.draft && s.data.Meta.ID != "") {
		return errs.ErrConflict
	}
	if s.draft && first && state.ActiveRun == "" {
		next.State = cloneState(state)
		s.data = next
		return nil
	}
	if first {
		if err := s.openWriter(ctx, state.ID); err != nil {
			return err
		}
		defer func() {
			if err != nil {
				err = errors.Join(err, s.closeLocked())
			}
		}()
	}
	var changes turnChanges
	if state.ActiveRun != "" && next.Active != nil && next.Active.ID != state.ActiveRun {
		previous := *next.Active
		previous.Cells = slices.Clone(previous.Cells)
		changes.importActive(&previous)
		changes.collectEvents(&previous, state.Events)
		partial := previous.collectStored(state.Events, s)
		changes.addInterrupted(&previous, s.reply.String(), partial)
		if previous.Status == "completed" {
			previous.Status = "cancelled"
		}
		previous.DurationMS = nil
		previous.append("notice", "Previous run interrupted before its final checkpoint was saved.")
		changes.completed = &previous
		next.Turns = append(slices.Clone(next.Turns), previous.ID)
		next.Active = nil
	}
	if state.ActiveRun != "" && next.Active == nil {
		if !validRunID(state.ActiveRun) {
			return errors.New("invalid run ID")
		}
		before := next.State.Messages
		// Core appends the entire input before saving. The event can be
		// truncated when the submitted batch includes large attachments.
		inputCount := max(1, len(state.Messages)-len(before))
		for _, event := range state.Events {
			if event.RunID == state.ActiveRun && event.Kind == "run.started" {
				var input []modelapi.Message
				if json.Unmarshal(event.Data, &input) == nil && len(input) > 0 {
					inputCount = len(input)
				}
				break
			}
		}
		if len(state.Messages) >= inputCount {
			before = state.Messages[:len(state.Messages)-inputCount]
		}
		checkpoint := turnPrefix{Messages: before, ContextState: next.State.ContextState, Inputs: next.State.Inputs}
		body, err := encodePayload(s.home, checkpoint)
		if err != nil {
			return err
		}
		changes.started = &turnStart{id: state.ActiveRun, beforeMessages: body}
		next.Active = &Turn{Archived: true, RuntimeMode: next.Meta.RuntimeMode, ID: state.ActiveRun, started: started}
		next.Active.Planning, _ = ctx.Value(planningKey{}).(bool)
		if err := next.beginPlan(ctx); err != nil {
			return err
		}
		exec, _ := PlanExecutionFrom(ctx)
		if exec.Approval && exec.Plan.Source != next.Meta.ID {
			changes.transfer = &exec.Plan
		}
		// Match Session.Start: an explicit prompt follows supplied history.
		// Otherwise the trailing user messages are one submitted batch.
		at := len(state.Messages)
		for at > len(before) && state.Messages[at-1].Role == modelapi.MessageRoleUser {
			at--
		}
		if len(next.State.Queued) != 0 {
			// A recovered queue precedes this new prompt in the same save.
			at = len(before)
		} else if len(state.Inputs) > len(next.State.Inputs) {
			at = max(at, state.Inputs[len(state.Inputs)-1].At)
		}
		for ; at < len(state.Messages); at++ {
			input := state.Messages[at]
			first := next.Active.Prompt == ""
			if err := changes.recordInput(s.home, &next, next.Active, input, first, first && exec.Approval); err != nil {
				return err
			}
		}
	}
	if next.Active != nil {
		turn := *next.Active
		turn.Cells = slices.Clone(turn.Cells)
		turn.StreamedCells = slices.Clone(turn.StreamedCells)
		changes.importActive(&turn)
		changes.collectEvents(&turn, state.Events)
		partial := turn.collectStored(state.Events, s)
		// Queue operations do not add transcript entries. A drain appends
		// messages and removes their IDs in the same store revision.
		if changes.started == nil && len(state.Queued) < len(next.State.Queued) && len(state.Messages) > len(next.State.Messages) {
			for _, input := range state.Messages[len(next.State.Messages):] {
				if input.Metadata == nil || input.Metadata.SubmissionID == "" {
					continue
				}
				if err := changes.recordInput(s.home, &next, &turn, input, false, false); err != nil {
					return err
				}
			}
		}
		if len(state.Staged) > 0 && !turn.Staged {
			coverage := "complete"
			if s.replyTruncated {
				coverage = "partial"
			}
			var text strings.Builder
			for _, message := range state.Staged {
				if message.Role == modelapi.MessageRoleAssistant {
					text.WriteString(Text(message))
				}
			}
			full := text.String()
			changes.addReply(&turn, full, coverage)
			turn.ReplySaved = full != ""
			if turn.Planning {
				turn.appendAssistant(full)
			} else if strings.HasPrefix(full, turn.StreamedText) {
				turn.append("assistant", strings.TrimPrefix(full, turn.StreamedText))
			} else {
				// A missing text prefix does not invalidate visible reasoning.
				turn.StreamedCells = slices.DeleteFunc(turn.StreamedCells, func(i int) bool {
					return turn.Cells[i].Kind == ThoughtKind
				})
				turn.discardStreamedCells()
				turn.append("assistant", full)
			}
			turn.Partial = ""
		}
		if turn.Staged && len(state.Staged) == 0 && len(state.Messages) > len(next.State.Messages) {
			if batch := question.Collect(state.Messages[len(next.State.Messages):]); batch != nil {
				next.Questions = append(slices.Clone(next.Questions), PendingQuestion{Batch: *batch, PlanID: turn.PlanID})
				for _, q := range batch.Questions {
					m := changes.addMessage(turn.ID, "assistant", "question", q.Display())
					m.QuestionItemIds = []string{q.ItemID}
					if cell := turn.append("assistant", q.Display()); cell != nil {
						cell.QuestionItemID = q.ItemID
					}
				}
			}
		}
		turn.Staged = len(state.Staged) > 0
		if !turn.Staged {
			turn.ReplySaved = false
		}
		if next.Meta.FirstPrompt == "" {
			next.Meta.FirstPrompt = excerpt(turn.Prompt, 240)
		}
		next.Active = &turn
		if state.ActiveRun == "" {
			if turn.Status == "failed" || turn.Status == "cancelled" {
				changes.addInterrupted(&turn, s.reply.String(), partial)
			}
			next.finishPlan(turn)
			plan := next.Meta.Plan
			turn.PlanCompleted = turn.Status == "completed" && turn.PlanID != "" &&
				plan != nil && plan.ID == turn.PlanID && plan.Status == PlanCompleted
			if turn.Status == "completed" && !turn.started.IsZero() {
				turn.DurationMS = new(time.Since(turn.started).Milliseconds())
			}
			changes.completed = &turn
			next.Turns = append(slices.Clone(next.Turns), turn.ID)
			next.Active = nil
		}
	}
	next.State = cloneState(state)
	hasWindow := len(state.ContextState) > 0 && !bytes.Equal(bytes.TrimSpace(state.ContextState), []byte("null"))
	if !bytes.Equal(s.data.State.ContextState, state.ContextState) {
		if !hasWindow || state.ActiveRun == "" && s.data.State.ActiveRun == "" {
			next.Meta.clearContextUsage()
		}
		if hasWindow {
			next.Meta.recordCompactedUsage(state)
		}
	}
	previousUsage := next.Meta.LastUsage
	collectUsage(&next.Meta, state.Events)
	if usage := next.Meta.LastUsage; usage != nil && usage != previousUsage && hasWindow {
		// Core appends the response and then local tool output in the same step checkpoint.
		count := len(state.Messages)
		if count > len(s.data.State.Messages) && state.Messages[count-1].Role == modelapi.MessageRoleTool {
			count--
		}
		next.Meta.ContextMessageCount = count
	}
	if err := s.saveCheckpoint(ctx, next, first, changes); err != nil {
		return err
	}
	s.pendingThoughts = nil
	if len(state.Staged) > 0 || changes.completed != nil {
		s.observedThoughts = nil
		s.reply.Reset()
		s.replyTruncated = false
	}
	return nil
}

func (m *Meta) clearContextUsage() {
	m.LastUsage = nil
	m.ContextTokens = nil
	m.ContextMessageCount = 0
}

func (m *Meta) recordCompactedUsage(state core.State) {
	window, err := prompt.LoadWindow(state.ContextState)
	if err != nil || window.CompactedTokens == nil {
		return
	}
	m.clearContextUsage()
	if *window.CompactedTokens >= 0 && window.MessageCount == len(state.Messages) && window.Matches(state.Messages) {
		m.ContextTokens = window.CompactedTokens
		m.ContextMessageCount = window.MessageCount
	}
}

// ReportedTokens uses the provider total or reconstructs it from disjoint usage counters.
func ReportedTokens(usage modelapi.Usage) int64 {
	if usage.TotalTokens > 0 {
		return usage.TotalTokens
	}
	var total int64
	for _, tokens := range [...]int64{usage.InputTokens, usage.OutputTokens, usage.CacheReadTokens} {
		total += min(max(0, tokens), math.MaxInt64-total)
	}
	return total
}

func addUsage(total *modelapi.Usage, usage modelapi.Usage) {
	total.InputTokens += usage.InputTokens
	total.OutputTokens += usage.OutputTokens
	total.TotalTokens += usage.TotalTokens
	total.ReasoningTokens += usage.ReasoningTokens
	total.CacheReadTokens += usage.CacheReadTokens
}

// RecordSuggestionUsage updates only billing metadata. A prediction must not
// advance the transcript, the context window or the session's sort key.
func (s *Store) RecordSuggestionUsage(ctx context.Context, usage modelapi.Usage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return errs.ErrConflict
	}
	meta := s.data.Meta
	usage.TotalTokens = ReportedTokens(usage)
	meta.SuggestionCache.add(usage)
	meta.SuggestionUsage.CacheReadReported = !meta.SuggestionCache.Incomplete
	addUsage(&meta.SuggestionUsage, usage)
	body, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	if err := s.db.Session.UpdateOneID(meta.ID).SetMetadata(body).Exec(ctx); err != nil {
		return err
	}
	s.data.Meta = meta
	return nil
}

func collectUsage(meta *Meta, events []core.Event) {
	gap := len(events) > 0 && events[0].Sequence > meta.UsageCursor+1
	if gap {
		meta.UsageIncomplete = true
		meta.SessionCache.Incomplete, meta.RoundCache.Incomplete = true, true
	}
	if meta.SessionCache.Requests == 0 && meta.TotalUsage.TotalTokens > 0 {
		meta.SessionCache.Incomplete = true
	}
	for _, event := range events {
		if event.Sequence <= meta.UsageCursor {
			continue
		}
		meta.UsageCursor = event.Sequence
		if event.Kind == "run.started" {
			meta.CacheRunID = event.RunID
			meta.RoundCache = CacheUsage{}
			gap = false
		}
		if event.Kind == "step.completed" || event.Kind == "task.usage" {
			var response modelapi.Response
			if json.Unmarshal(event.Data, &response) == nil {
				usage := response.Usage
				if meta.CacheRunID != event.RunID {
					meta.CacheRunID, meta.RoundCache = event.RunID, CacheUsage{Incomplete: gap}
				}
				meta.SessionCache.add(usage)
				meta.RoundCache.add(usage)
				meta.TotalUsage.CacheReadReported = !meta.SessionCache.Incomplete
				usage.TotalTokens = ReportedTokens(usage)
				if usage.TotalTokens == 0 {
					meta.UsageIncomplete = true
				}
				if usage.TotalTokens > 0 {
					if event.Kind == "step.completed" {
						meta.clearContextUsage()
						meta.LastUsage = &usage
					}
					addUsage(&meta.TotalUsage, usage)
				}
			} else {
				meta.UsageIncomplete = true
				meta.SessionCache.Incomplete, meta.RoundCache.Incomplete = true, true
				meta.TotalUsage.CacheReadReported = false
			}
		}
	}
}

func cloneState(state core.State) core.State {
	state.Script = slices.Clone(state.Script)
	state.ContextState = slices.Clone(state.ContextState)
	state.Messages = slices.Clone(state.Messages)
	state.Queued = slices.Clone(state.Queued)
	state.Returned = slices.Clone(state.Returned)
	state.Inputs = slices.Clone(state.Inputs)
	state.Events = slices.Clone(state.Events)
	state.Pending = slices.Clone(state.Pending)
	state.Staged = slices.Clone(state.Staged)
	return state
}

// The pre-turn transcript and its prompt journal must be restored together.
type turnPrefix struct {
	Messages     []modelapi.Message
	ContextState json.RawMessage      `json:",omitempty"`
	Inputs       []core.InputSnapshot `json:",omitempty"`
}

type turnStart struct {
	id             string
	beforeMessages []byte
}

type turnChanges struct {
	messages  []*ent.TranscriptMessage
	truncated string
	started   *turnStart
	completed *Turn
	transfer  *Plan
}

func (s *Store) commit(next sessionData) error {
	if s.draft && s.db == nil && next.Meta.ID != "" {
		s.data = next
		return nil
	}
	return s.saveCheckpoint(context.Background(), next, false, turnChanges{})
}

func (s *Store) saveCheckpoint(ctx context.Context, next sessionData, first bool, changes turnChanges) error {
	if s.db == nil {
		return errs.ErrConflict
	}
	next.Meta.Questions = questionCounts(next.Questions)
	now := time.Now()
	next.Meta.Updated = now.UTC()
	next.checkpointPlan(now)
	if turn := changes.completed; turn != nil && turn.PlanCompleted {
		turn.PlanDurationMS = next.Meta.Plan.DurationMS
	}
	meta, err := json.Marshal(next.Meta)
	if err != nil {
		return err
	}
	body, err := encodePayload(s.home, next.checkpoint)
	if err != nil {
		return err
	}
	var transcript []byte
	if changes.completed != nil {
		transcript, err = encodePayload(s.home, changes.completed)
		if err != nil {
			return err
		}
	}
	key := next.Meta.Updated.Format(updatedKey)
	var modelChanges []appwire.ModelChange
	if first || next.rewriteModelChanges || len(next.ModelChanges) != len(s.data.ModelChanges) {
		modelChanges = next.ModelChanges
		next.rewriteModelChanges = false
	}
	err = transact(ctx, s.db, func(tx *ent.Tx) error {
		if changes.transfer != nil {
			if err := consumeTransferredPlan(ctx, tx, *changes.transfer); err != nil {
				return err
			}
		}
		if err := saveSessionRow(ctx, tx.Session, next.Meta, key, meta, body, modelChanges, first); err != nil {
			return err
		}
		if changes.started != nil {
			if err := tx.Turn.Create().SetID(changes.started.id).SetBeforeMessages(changes.started.beforeMessages).Exec(ctx); err != nil {
				return err
			}
		}
		if err := changes.saveMessages(ctx, tx); err != nil {
			return err
		}
		if changes.completed != nil {
			if err := updateTranscript(ctx, tx.Turn, changes.completed.ID, transcript); err != nil {
				return err
			}
		}
		start := len(s.data.Turns)
		if first {
			start = 0
		}
		for index := start; index < len(next.Turns); index++ {
			if err := tx.SessionTurn.Create().SetSessionID(next.Meta.ID).SetPosition(index).
				SetTurnID(next.Turns[index]).Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.data = next
	s.draft = false
	return nil
}

func saveSessionRow(ctx context.Context, sessions *ent.SessionClient, meta Meta, key string, metadata, checkpoint []byte, changes []appwire.ModelChange, first bool) error {
	if first {
		err := sessions.Create().SetID(meta.ID).SetProject(meta.Project).SetCwd(meta.Cwd).
			SetUpdatedKey(key).SetMetadata(metadata).SetCheckpoint(checkpoint).SetModelChanges(changes).Exec(ctx)
		var constraint *sqlite.Error
		if errors.As(err, &constraint) && constraint.Code() == sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY {
			return errs.ErrConflict
		}
		return err
	}
	update := sessions.Update().Where(entsession.IDEQ(meta.ID)).SetProject(meta.Project).SetCwd(meta.Cwd).
		SetUpdatedKey(key).SetMetadata(metadata).SetCheckpoint(checkpoint)
	if changes != nil {
		update.SetModelChanges(changes)
	}
	rows, err := update.Save(ctx)
	if err == nil && rows != 1 {
		return errs.ErrConflict
	}
	return err
}

func updateTranscript(ctx context.Context, turns *ent.TurnClient, runID string, body []byte) error {
	rows, err := turns.Update().Where(entturn.IDEQ(runID)).SetTranscript(body).Save(ctx)
	if err == nil && rows != 1 {
		return errs.ErrNotFound
	}
	return err
}

func (s *Store) InvalidateContext() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data
	next.Meta.clearContextUsage()
	return s.commit(next)
}

// ReplaceHistory saves compacted history and its visible marker together. Reopen
// the idle Core session after it succeeds so its revision matches the store.
func (s *Store) ReplaceHistory(ctx context.Context, messages []modelapi.Message, contextState json.RawMessage, compaction Compaction) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	next := s.data
	state := cloneState(next.State)
	if state.ActiveRun != "" {
		return errs.ErrBusy
	}
	state.Messages = messages
	state.ContextState = slices.Clone(contextState)
	state.Inputs = nil
	state.Revision++
	next.State = state
	next.Meta.clearContextUsage()
	next.Meta.recordCompactedUsage(state)
	after := len(next.Turns)
	next.Compactions = append(next.Compactions, CompactionMarker{
		AfterTurn: after, Compaction: compaction.clone(),
		AfterFork: next.Meta.ForkPoint != nil && next.Meta.ForkPoint.AfterTurn == after,
	})
	if err := s.saveCheckpoint(ctx, next, false, turnChanges{}); err != nil {
		return err
	}
	s.compactionCount++
	return nil
}

// Compactions returns the saved markers outside completed or active turns.
func (s *Store) Compactions() []CompactionMarker {
	s.mu.Lock()
	defer s.mu.Unlock()
	markers := slices.Clone(s.data.Compactions)
	for i := range markers {
		markers[i].Compaction = markers[i].Compaction.clone()
	}
	return markers
}

// CompactionCount tracks successful history replacements on this open store.
func (s *Store) CompactionCount() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.compactionCount
}

func (s *Store) Turns() ([]Turn, error) {
	count := s.TurnCount()
	turns := make([]Turn, 0, count)
	for i := range count {
		turn, err := s.ReadTurn(i)
		if err != nil {
			return nil, err
		}
		turns = append(turns, turn)
	}
	return turns, nil
}

func (s *Store) TurnCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.data.Turns)
}

func (s *Store) ReadTurn(index int) (Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil || index < 0 || index >= len(s.data.Turns) {
		return Turn{}, errs.ErrNotFound
	}
	turn, err := s.readTurn(context.Background(), s.db.Turn, s.data.Turns[index])
	if err != nil {
		return Turn{}, err
	}
	s.data.Meta.applyConvertedPlan(&turn, index)
	for i, cell := range turn.Cells {
		if s.data.SkippedQuestions[cell.QuestionItemID] {
			turn.Cells[i].Text = "Skipped · " + cell.Text
		}
		if cell.Tool == nil {
			continue
		}
		value, ok := s.data.Commands[cell.Tool.Key()]
		if !ok {
			value = interruptedCommand(*cell.Tool, "Interrupted; this terminal is not running in this process")
		}
		turn.Cells[i].Tool = &value
	}
	return turn, nil
}

func validRunID(id string) bool {
	return strings.HasPrefix(id, "run_") && safeID.MatchString(id)
}

func (s *Store) readTurn(ctx context.Context, turns *ent.TurnClient, runID string) (Turn, error) {
	var turn Turn
	if !validRunID(runID) {
		return turn, errors.New("invalid stored run ID")
	}
	row, err := turns.Query().Where(entturn.IDEQ(runID)).Select(entturn.FieldTranscript).Only(ctx)
	if ent.IsNotFound(err) {
		return turn, sql.ErrNoRows
	}
	if err != nil {
		return turn, err
	}
	err = decodePayload(s.home, row.Transcript, &turn)
	turn.normalizeRuntime()
	return turn, err
}

// Fork seeds a separate session with the context before turn index. Index -1
// branches from the current tip. The branch shares completed turn records.
func (s *Store) Fork(ctx context.Context, index int) (*Store, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Meta.ID == "" || (s.db == nil && !s.draft) {
		return nil, errs.ErrNotFound
	}
	if s.data.Active != nil {
		return nil, errs.ErrBusy
	}
	meta := s.data.Meta
	meta.Parent, meta.ID = meta.ID, ""
	meta.ForkPoint = nil
	meta.Plan, meta.PendingPlan = nil, nil
	meta.Questions = questionCounts(nil)
	meta.PlanWorkflowInitialized = true
	if s.draft {
		meta.Parent = ""
	}
	meta.clearContextUsage()
	meta.TotalUsage, meta.UsageCursor, meta.UsageIncomplete = modelapi.Usage{}, 0, false
	meta.SuggestionUsage, meta.SuggestionCache = modelapi.Usage{}, CacheUsage{}
	meta.SessionCache, meta.RoundCache, meta.CacheRunID = CacheUsage{}, CacheUsage{}, ""
	prefix := turnPrefix{Messages: s.data.State.Messages, ContextState: s.data.State.ContextState, Inputs: s.data.State.Inputs}
	turns := s.data.Turns
	if index >= 0 {
		if index >= len(turns) || !validRunID(turns[index]) {
			return nil, errors.New("invalid rewind position")
		}
		row, err := s.db.Turn.Query().Where(entturn.IDEQ(turns[index])).Select(entturn.FieldBeforeMessages).Only(ctx)
		if ent.IsNotFound(err) {
			return nil, sql.ErrNoRows
		}
		if err != nil {
			return nil, err
		}
		prefix = turnPrefix{}
		var destination any = &prefix
		if !bytes.HasPrefix(bytes.TrimSpace(row.BeforeMessages), []byte("{")) {
			// Old checkpoints saved only the message array.
			destination = &prefix.Messages
		}
		if err := decodePayload(s.home, row.BeforeMessages, destination); err != nil {
			return nil, err
		}
		turns = turns[:index]
		if index == 0 {
			meta.FirstPrompt = ""
		}
	}
	if meta.Parent != "" {
		meta.ForkPoint = &ForkPoint{AfterTurn: len(turns), Title: s.data.Meta.FirstPrompt}
	}
	meta.keepConvertedPlans(len(turns))
	child := New(s.home, meta)
	if len(turns) == 0 && len(prefix.Messages) == 0 {
		child.draft = true
	}
	child.data.Turns = slices.Clone(turns)
	child.data.LastSent = s.data.LastSent
	for _, change := range s.data.ModelChanges {
		if change.AfterTurn >= len(turns) {
			child.data.LastSent = change.Previous
			break
		}
		change.AfterFork = false
		child.data.ModelChanges = append(child.data.ModelChanges, change)
	}
	if len(turns) == 0 {
		child.data.LastSent = appwire.Selection{}
	}
	for _, marker := range s.data.Compactions {
		if marker.AfterTurn <= len(turns) {
			marker.AfterFork = false
			child.data.Compactions = append(child.data.Compactions, marker)
		}
	}
	for _, marker := range s.data.GoalMarkers {
		if marker.AfterTurn <= len(turns) {
			marker.AfterFork = false
			child.data.GoalMarkers = append(child.data.GoalMarkers, marker)
		}
	}
	child.data.Commands = map[string]ToolActivity{}
	allowed := map[string]bool{}
	for _, turnID := range turns {
		turn, err := s.readTurn(ctx, s.db.Turn, turnID)
		if err != nil {
			return nil, err
		}
		for _, cell := range turn.Cells {
			if s.data.SkippedQuestions[cell.QuestionItemID] {
				if child.data.SkippedQuestions == nil {
					child.data.SkippedQuestions = make(map[string]bool)
				}
				child.data.SkippedQuestions[cell.QuestionItemID] = true
			}
			if cell.Tool != nil {
				allowed[cell.Tool.Key()] = true
			}
		}
	}
	for key, value := range s.data.Commands {
		if index < 0 || allowed[key] {
			child.data.Commands[key] = interruptedCommand(value, "Terminal not resumed in this branch")
		}
	}
	state := core.State{ID: id.New("session"), Revision: 1, Messages: prefix.Messages, Inputs: prefix.Inputs}
	if window, err := prompt.LoadWindow(prefix.ContextState); err == nil && window.Matches(prefix.Messages) {
		window.RequestSignature, window.CompactedTokens, window.Projection = "", nil, nil
		state.ContextState, err = window.Marshal()
		if err != nil {
			return nil, err
		}
	} else if index >= 0 && len(prefix.ContextState) == 0 {
		// Older rewinds can reuse the parent journal only for a verified prefix.
		if original, err := prompt.LoadWindow(s.data.State.ContextState); err == nil {
			cut, err := original.Cut(s.data.State.Messages, prefix.Messages)
			if err != nil {
				return nil, err
			}
			if cut.Version != 0 {
				state.ContextState, err = cut.Marshal()
				if err != nil {
					return nil, err
				}
			}
		}
	}
	if err := child.Save(ctx, state); err != nil {
		return nil, errors.Join(err, child.Close())
	}
	return child, nil
}

// RecordInput persists an input already accepted by the Core run queue.
// It also handles a run finishing between queue acceptance and this write.
func (s *Store) RecordInput(runID, text string) error { return s.RecordFiles(runID, text, nil) }
func (s *Store) RecordFiles(runID, text string, attachments []Attachment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return errs.ErrConflict
	}
	var changes turnChanges
	if s.data.Active != nil && s.data.Active.ID == runID {
		next := s.data
		turn := *next.Active
		turn.Cells = slices.Clone(turn.Cells)
		changes.importActive(&turn)
		changes.addInput(runID, text, modelapi.Message{}, attachments)
		turn.append("user", text)
		turn.appendAttachments(attachments)
		next.Active = &turn
		return s.saveCheckpoint(context.Background(), next, false, changes)
	}
	if !slices.Contains(s.data.Turns, runID) {
		return errs.ErrNotFound
	}
	ctx := context.Background()
	return transact(ctx, s.db, func(tx *ent.Tx) error {
		turn, err := s.readTurn(ctx, tx.Turn, runID)
		if err != nil {
			return err
		}
		turn.append("user", text)
		turn.appendAttachments(attachments)
		body, err := encodePayload(s.home, turn)
		if err != nil {
			return err
		}
		changes.addInput(runID, text, modelapi.Message{}, attachments)
		if err := changes.saveMessages(ctx, tx); err != nil {
			return err
		}
		return updateTranscript(ctx, tx.Turn, runID, body)
	})
}

func (s *Store) ActiveTurn() *Turn {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Active == nil {
		return nil
	}
	turn := *s.data.Active
	turn.Cells = slices.Clone(turn.Cells)
	turn.Thoughts = turn.Thoughts.Clone()
	if turn.PlanCandidate != nil {
		turn.PlanCandidate = new(*turn.PlanCandidate)
	}
	for i, cell := range turn.Cells {
		if cell.Checklist != nil {
			checklist := *cell.Checklist
			checklist.Steps = slices.Clone(checklist.Steps)
			turn.Cells[i].Checklist = &checklist
		}
	}
	return &turn
}

// MarkHostPaths records the native path namespace without rewriting old messages.
func (s *Store) MarkHostPaths() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Meta.PathMode == 2 {
		return nil
	}
	if s.data.Meta.PathMode != 0 && s.data.Meta.PathMode != 1 {
		return errors.New("unsupported session path namespace")
	}
	next := s.data
	next.Meta.PathMode = 2
	next.Meta.LegacyPathContext = len(next.State.Messages) > 0 || len(next.Turns) > 0
	return s.commit(next)
}
