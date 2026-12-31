package prompt

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"clara/pkg/model"
)

// Window keeps request-only context anchored to the durable transcript.
// Its journal is saved independently of transcript messages and never replayed as UI history.
type Window struct {
	Version      int
	MessageCount int
	Fingerprint  string
	// RequestSignature identifies the model, base instructions and tools used for this request.
	RequestSignature string `json:",omitempty"`
	// CompactedTokens records the estimated footprint of a newly replaced history.
	CompactedTokens *int64     `json:",omitempty"`
	Snapshot        []Fragment `json:",omitempty"`
	Entries         []ContextEntry
	Summary         *savedSummary `json:",omitempty"`
	Projection      *Projection   `json:",omitempty"`
	changes         []Change
}

type ContextEntry struct {
	At      int
	Changes []Change
}

type Change struct {
	Fragment  Fragment
	Operation string `json:",omitempty"`
}

type fragmentKey struct {
	Role                model.MessageRole
	Kind, Source, Scope string
}

func key(fragment Fragment) fragmentKey {
	return fragmentKey{fragment.Role, fragment.Kind, fragment.Source, fragment.Scope}
}

func LoadWindow(raw json.RawMessage) (Window, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return Window{}, nil
	}
	var saved struct {
		Window
		DisabledGroups string
	}
	if err := json.Unmarshal(raw, &saved); err != nil {
		return Window{}, fmt.Errorf("invalid context window checkpoint: %w", err)
	}
	window := saved.Window
	if err := window.validate(); err != nil {
		return Window{}, err
	}
	// Rebuild generated tool instructions for the current catalog. Keep mode
	// choices, project instructions and the original transcript intact.
	if window.Version < windowVersion || saved.DisabledGroups != "" {
		window = window.Without(toolPolicy)
	}
	if bytes.Contains(raw, []byte("ultra")) || bytes.Contains(raw, []byte(previousSwarmEffort)) {
		window = window.transform(func(f Fragment) (Fragment, bool) {
			return upgradeReasoningPolicy(f), true
		})
	}
	if window.Version >= 2 {
		window.Snapshot = window.active()
	}
	return window, nil
}

func (w Window) Marshal() (json.RawMessage, error) {
	return w.MarshalJSON()
}

func fingerprint(history []model.Message) (string, error) {
	if len(history) == 0 {
		history = []model.Message{}
	}
	body, err := json.Marshal(history)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}

var emptyLegacyFingerprint = digest("null")

// Matches reports whether the checkpoint belongs to this transcript prefix.
func (w Window) Matches(history []model.Message) bool {
	if w.Version < 1 || w.Version > windowVersion || w.MessageCount < 0 || w.MessageCount > len(history) {
		return false
	}
	digest, err := fingerprint(history[:w.MessageCount])
	return err == nil && (digest == w.Fingerprint || w.Version == 1 && w.MessageCount == 0 && w.Fingerprint == emptyLegacyFingerprint)
}

// Prepare creates a stable initial prefix and appends changes at safe boundaries.
// The returned window is a candidate; callers checkpoint it before model dispatch.
func (w Window) Prepare(history []model.Message, current []Fragment) ([]model.Message, Window, error) {
	return w.PrepareWithBase(history, current, "")
}

// PrepareWithBase places the base instructions in the leading developer message,
// together with the initial host policy. The base is outside the window journal.
func (w Window) PrepareWithBase(history []model.Message, current []Fragment, base string) ([]model.Message, Window, error) {
	return w.PrepareInputs(history, current, base, nil)
}

// PrepareInputs replays previously committed changes verbatim. Only new
// boundaries participate in ordering, even when two updates share an anchor.
func (w Window) PrepareInputs(history []model.Message, current []Fragment, base string, inputs []InputSnapshot) ([]model.Message, Window, error) {
	legacy := w.Version > 0 && w.Version < windowVersion
	if w.Version != 0 {
		if err := w.validate(); err != nil {
			return nil, w, err
		}
		if !w.Matches(history) {
			w = Window{}
		}
	}
	refresh := slices.ContainsFunc(current, generatedPolicy) && !slices.ContainsFunc(current, obsoletePolicy)
	if refresh && slices.ContainsFunc(w.Snapshot, obsoletePolicy) {
		w = w.Without(generatedPolicy)
	}
	codeMode := slices.ContainsFunc(current, codeModePolicy)
	if codeMode {
		w = w.upgradeToolGuidance()
	}
	inputs = upgradeToolInputs(inputs, current, refresh, codeMode, legacy)
	w = w.refreshGuidance(current)
	w.CompactedTokens = nil
	w.Summary = nil
	loaded := make(map[fragmentKey]Fragment)
	for _, entry := range w.Entries {
		for _, c := range entry.Changes {
			if c.Fragment.Kind == "mode_workflow" {
				loaded[key(c.Fragment)] = c.Fragment
			}
		}
	}
	initial := w.Version == 0
	last := w.MessageCount
	start := len(w.Entries)
	w.changes = nil
	// A new group may be coalesced only with changes from this preparation.
	record := func(at int, next []Fragment) error {
		if at < last || at > len(history) {
			return errors.New("invalid context input anchor")
		}
		// Compare input positions before moving them past an open tool group.
		last = at
		for at < len(history) && !completeTools(history[:at]) {
			at++
		}
		if !completeTools(history[:at]) {
			return errors.New("no safe context insertion boundary")
		}
		changes, snapshot, err := diff(w.Snapshot, next, loaded)
		if err != nil {
			return err
		}
		w.Snapshot = snapshot
		if len(changes) == 0 {
			return nil
		}
		idx := len(w.Entries) - 1
		if idx >= start && w.Entries[idx].At == at {
			w.Entries[idx].Changes = append(w.Entries[idx].Changes, changes...)
		} else {
			w.Entries = append(w.Entries, ContextEntry{At: at, Changes: changes})
		}
		return nil
	}
	recordInput := func(input InputSnapshot) error {
		if input.At < w.MessageCount {
			return nil
		}
		return record(input.At, input.Apply(w.Snapshot))
	}
	first, lastInput := len(history), len(history)
	for i := w.MessageCount; i < len(history); i++ {
		m := history[i]
		if m.Role == model.MessageRoleUser && (m.Metadata == nil || m.Metadata.Kind != "context" && m.Metadata.Kind != "handoff") {
			first = min(first, i)
			lastInput = i
		}
	}
	// Values pinned to later inputs must not leak into the first batch.
	managed := make(map[fragmentKey]bool)
	for _, input := range inputs {
		for _, f := range input.Fragments {
			managed[key(f)] = true
		}
	}
	pinned := func(f Fragment) bool {
		return managed[key(f)] || slices.ContainsFunc(inputs, func(input InputSnapshot) bool { return input.replaces(f) })
	}
	pending := inputs
	if initial && len(inputs) > 0 {
		var prefix []Fragment
		for _, f := range current {
			if !pinned(f) {
				prefix = append(prefix, f)
			}
		}
		if err := record(0, prefix); err != nil {
			return nil, w, err
		}
	} else if !initial && first < lastInput {
		// A compacted suffix can retain step updates before its first user message.
		for len(pending) > 0 && pending[0].At < first {
			if err := recordInput(pending[0]); err != nil {
				return nil, w, err
			}
			pending = pending[1:]
		}
		var policy []Fragment
		for _, f := range current {
			if f.Role == model.MessageRoleDeveloper && !pinned(f) {
				policy = append(policy, f)
			}
		}
		for _, f := range w.Snapshot {
			if f.Role != model.MessageRoleDeveloper || pinned(f) {
				policy = append(policy, f)
			}
		}
		if err := record(first, policy); err != nil {
			return nil, w, err
		}
	}
	for _, input := range pending {
		if err := recordInput(input); err != nil {
			return nil, w, err
		}
	}
	at := max(last, lastInput)
	if initial && len(inputs) == 0 {
		at = 0
	}
	if err := record(at, current); err != nil {
		return nil, w, err
	}
	for i := start; i < len(w.Entries); i++ {
		slices.SortStableFunc(w.Entries[i].Changes, func(a, b Change) int { return compareFragments(a.Fragment, b.Fragment) })
		w.changes = append(w.changes, w.Entries[i].Changes...)
	}
	w.Version, w.MessageCount = windowVersion, len(history)
	var err error
	w.Fingerprint, err = fingerprint(history)
	if err != nil {
		return nil, w, err
	}
	return w.render(history, base), w, nil
}

// render includes the final boundary, where new context can follow the last
// tool result. Prefix deliberately excludes that boundary for summaries.
func (w Window) render(history []model.Message, base string) []model.Message {
	history = projectFoldNotice(history)
	var messages []model.Message
	if len(w.Entries) == 0 || w.Entries[0].At != 0 {
		messages = renderChanges(nil, base)
		base = ""
	}
	position := 0
	for _, entry := range w.Entries {
		messages = append(messages, history[position:entry.At]...)
		messages = append(messages, renderChanges(entry.Changes, base)...)
		base = ""
		position = entry.At
	}
	messages = append(messages, history[position:]...)
	return messages
}

func diff(previous, current []Fragment, loaded map[fragmentKey]Fragment) ([]Change, []Fragment, error) {
	old := make(map[fragmentKey]Fragment, len(previous))
	for _, f := range previous {
		old[key(f)] = f
	}
	seen := make(map[fragmentKey]bool, len(current))
	var changes []Change
	var snapshot []Fragment
	for _, f := range current {
		if strings.TrimSpace(f.Text) == "" {
			continue
		}
		if f.Role != model.MessageRoleUser && f.Role != model.MessageRoleDeveloper {
			return nil, nil, errors.New("context requires user or developer roles")
		}
		k := key(f)
		if seen[k] {
			return nil, nil, errors.New("duplicate context fragment identity")
		}
		seen[k] = true
		snapshot = append(snapshot, f)
		prior, exists := old[k]
		if f.Kind == "mode_workflow" {
			prior, exists = loaded[k]
			loaded[k] = f
		}
		if !exists {
			changes = append(changes, Change{Fragment: f})
		} else if prior.Text != f.Text || prior.Lifecycle != f.Lifecycle {
			changes = append(changes, Change{Fragment: f, Operation: "replace"})
		}
	}
	for _, f := range previous {
		if !seen[key(f)] && f.Kind != "mode_workflow" {
			f.Text = ""
			changes = append(changes, Change{Fragment: f, Operation: "remove"})
		}
	}
	slices.SortStableFunc(snapshot, compareFragments)
	return changes, snapshot, nil
}

// Render returns the model-facing text, without journal metadata.
func (c Change) Render() string {
	if c.Fragment.Kind != "environment" {
		return renderChange(c)
	}
	value := c.Fragment.Text
	if c.Operation == "remove" {
		value = "[removed]"
	}
	name := c.Fragment.Source
	if !environmentName(name) {
		name = "value"
	}
	return renderEnvironmentField(name, value)
}

func renderChanges(changes []Change, base string) []model.Message {
	var messages []model.Message
	if strings.TrimSpace(base) != "" {
		message := model.NewDeveloperMessage(base)
		message.Metadata = &model.MessageMetadata{Kind: "context"}
		messages = append(messages, message)
	}
	for i := 0; i < len(changes); {
		change := changes[i]
		if change.Fragment.Lifecycle == "live" && change.Fragment.Text == "" {
			i++
			continue
		}
		text := renderChange(change)
		next := i + 1
		if change.Fragment.Kind == "environment" {
			var fields strings.Builder
			for next = i; next < len(changes) && changes[next].Fragment.Kind == "environment" && changes[next].Fragment.Role == change.Fragment.Role; next++ {
				fields.WriteString(changes[next].Render())
			}
			text = "<environment_context>\n" + fields.String() + "</environment_context>"
		}
		role := change.Fragment.Role
		if len(messages) == 0 || messages[len(messages)-1].Role != role {
			messages = append(messages, model.Message{Role: role, Metadata: &model.MessageMetadata{Kind: "context"}})
		}
		last := len(messages) - 1
		messages[last].Content = append(messages[last].Content, model.TextPart{Text: text})
		i = next
	}
	for i := range messages {
		if messages[i].Role != model.MessageRoleDeveloper || len(messages[i].Content) < 2 {
			continue
		}
		var parts []string
		for _, part := range messages[i].Content {
			text, _ := model.AsMessagePart[model.TextPart](part)
			parts = append(parts, text.Text)
		}
		messages[i].Content = []model.MessagePart{model.TextPart{Text: strings.Join(parts, "\n\n")}}
	}
	return messages
}

func environmentName(name string) bool {
	if name == "" {
		return false
	}
	for _, char := range name {
		if char != '_' && (char < 'a' || char > 'z') {
			return false
		}
	}
	return true
}

// Prefix restores historical context for a complete transcript prefix, excluding
// updates anchored to the next turn. It does not apply the current snapshot.
func (w Window) Prefix(history []model.Message) ([]model.Message, error) {
	if len(history) > w.MessageCount {
		return nil, errors.New("context prefix exceeds checkpoint transcript")
	}
	history = projectFoldNotice(history)
	var messages []model.Message
	position := 0
	for _, entry := range w.Entries {
		if entry.At >= len(history) {
			break
		}
		if entry.At < position {
			return nil, errors.New("invalid context prefix anchor")
		}
		messages = append(messages, history[position:entry.At]...)
		messages = append(messages, renderChanges(entry.Changes, "")...)
		position = entry.At
	}
	return append(messages, history[position:]...), nil
}

func renderChange(change Change) string {
	f := change.Fragment
	label := map[string]string{
		"global_instructions": "global AGENTS.md instructions", "workspace_instructions": "directory AGENTS.md instructions",
		"collaboration_mode": "collaboration mode instructions", "permissions_instructions": "permissions instructions",
		"workspace_updates": "workspace update guidance", "knowledge_updates": "knowledge update guidance", "memory_updates": "memory update guidance",
		"approved_plan": "approved plan",
		"codemode":      "Code Mode catalog", "subagents": "delegation instructions", "child_messages": "agent messaging instructions",
		"agent_role": "agent role instructions", "context_instructions": "context guidance", "tool_workflow": "tool workflow guidance",
		"plan": "execution plan", "goal": "goal state", "tasks": "child task state", "background_terminals": "background terminal state", "skills": "skill catalog",
	}[f.Kind]
	if label == "" {
		label = "host guidance"
	}
	if change.Operation == "remove" {
		return fmt.Sprintf("Previously supplied %s from %s no longer applies.", label, f.Source)
	}
	text := f.Text
	if f.Role == model.MessageRoleUser {
		switch f.Kind {
		case "global_instructions", "workspace_instructions":
			text = fmt.Sprintf("# AGENTS.md instructions for %s\nSource: %s\n\n<INSTRUCTIONS>\n%s\n</INSTRUCTIONS>", f.Scope, f.Source, f.Text)
		case "skills":
			text = "# Available skills\n" + f.Text
		case "plan":
			text = "<execution_plan>\n" + f.Text + "\n</execution_plan>"
		case "goal":
			text = "<active_goal>\n" + f.Text + "\n</active_goal>"
		case "tasks":
			text = "<child_tasks>\n" + f.Text + "\n</child_tasks>"
		case "background_terminals":
			text = "<background_terminals>\n" + f.Text + "\n</background_terminals>"
		case "task_assignment":
			text = "<task_assignment>\n" + f.Text + "\n</task_assignment>"
		}
	}
	if change.Operation == "replace" && f.Kind != "environment" {
		text = fmt.Sprintf("This %s replaces the previous version from %s.\n\n%s", label, f.Source, text)
	}
	return text
}
