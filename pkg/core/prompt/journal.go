package prompt

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"clara/pkg/core"
	"clara/pkg/model"
)

const windowVersion = 2
const maxEntries = 8192

func (w Window) validate() error {
	if w.Version != 1 && w.Version != windowVersion {
		return errors.New("unsupported context window checkpoint version")
	}
	if len(w.Entries) > maxEntries || w.MessageCount < 0 {
		return errors.New("invalid context window journal")
	}
	last := 0
	for _, entry := range w.Entries {
		if entry.At < last || entry.At > w.MessageCount {
			return errors.New("invalid context window anchor")
		}
		last = entry.At
	}
	return nil
}

func digest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// Persist each revision once. The current snapshot and loaded workflow index
// can always be rebuilt from the journal. Live bodies never enter storage.
func (w Window) MarshalJSON() ([]byte, error) {
	type checkpoint Window
	if w.Version == windowVersion {
		w.Snapshot = nil
	}
	w = w.transform(func(f Fragment) (Fragment, bool) {
		if f.Lifecycle == "live" && f.Text != "" {
			f.Revision, f.Text = digest(f.Text), ""
		}
		return f, true
	})
	return json.Marshal(checkpoint(w))
}

// NeedsCompaction reserves space for a new input and its tool results. Never
// force repeated compaction for a single, irreducible initial snapshot.
func (w Window) NeedsCompaction() bool {
	if len(w.Entries) < 2 {
		return false
	}
	if len(w.Entries) >= maxEntries*9/10 {
		return true
	}
	size := 0
	for _, entry := range w.Entries {
		for _, c := range entry.Changes {
			size += len(c.Fragment.Text) + len(c.Fragment.Source) + len(c.Fragment.Scope) + len(c.Fragment.Kind) + 128
		}
	}
	if size < core.MaxContextStateBytes/2 {
		return false
	}
	body, err := w.MarshalJSON()
	return err == nil && len(body) >= core.MaxContextStateBytes*9/10
}

// transform copies only entries whose fragments actually change.
func (w Window) transform(fn func(Fragment) (Fragment, bool)) Window {
	entries := make([]ContextEntry, 0, len(w.Entries))
	for _, entry := range w.Entries {
		var changes []Change
		for i, c := range entry.Changes {
			f, keep := fn(c.Fragment)
			if changes == nil && (!keep || f != c.Fragment) {
				changes = make([]Change, i, len(entry.Changes))
				copy(changes, entry.Changes)
			}
			if keep && changes != nil {
				c.Fragment = f
				changes = append(changes, c)
			}
		}
		if changes != nil {
			entry.Changes = changes
		}
		if len(entry.Changes) > 0 || changes == nil {
			entries = append(entries, entry)
		}
	}
	if len(entries) > 0 || len(w.Entries) > 0 {
		w.Entries = entries
	}
	if w.Snapshot != nil {
		snapshot := make([]Fragment, 0, len(w.Snapshot))
		for _, f := range w.Snapshot {
			if next, keep := fn(f); keep {
				snapshot = append(snapshot, next)
			}
		}
		w.Snapshot = snapshot
	}
	return w
}

// Without invalidates historical material that must no longer be disclosed.
func (w Window) Without(remove func(Fragment) bool) Window {
	return w.transform(func(f Fragment) (Fragment, bool) { return f, !remove(f) })
}

func (w Window) resolveLive(current []Fragment) Window {
	live := map[fragmentKey]Fragment{}
	for _, f := range current {
		if f.Lifecycle == "live" && f.Text != "" {
			live[key(f)] = f
		}
	}
	return w.transform(func(f Fragment) (Fragment, bool) {
		if f.Lifecycle != "live" {
			return f, true
		}
		next, ok := live[key(f)]
		return next, ok && (next.Text == f.Text || f.Text == "" && f.Revision == digest(next.Text))
	})
}

func (w Window) active() []Fragment {
	var order []fragmentKey
	active := make(map[fragmentKey]Fragment)
	for _, e := range w.Entries {
		for _, c := range e.Changes {
			k := key(c.Fragment)
			if c.Operation == "remove" {
				delete(active, k)
				continue
			}
			if _, ok := active[k]; !ok {
				order = append(order, k)
			}
			active[k] = c.Fragment
		}
	}
	mode := active[fragmentKey{Role: model.MessageRoleDeveloper, Kind: "collaboration_mode", Source: "prompt"}]
	workflows := strings.Split(mode.Workflows, ", ")
	var snapshot []Fragment
	for _, k := range order {
		f, ok := active[k]
		if !ok || k.Kind == "mode_workflow" && !slices.Contains(workflows, k.Scope) {
			continue
		}
		snapshot = append(snapshot, f)
		delete(active, k)
	}
	slices.SortStableFunc(snapshot, compareFragments)
	return snapshot
}

// Cut retains only changes whose input belongs to the verified prefix. It
// deliberately discards usage baselines owned by the source conversation.
func (w Window) Cut(original, prefix []model.Message) (Window, error) {
	if len(prefix) == 0 || len(prefix) > len(original) || !w.Matches(original) || !completeTools(prefix) {
		return Window{}, nil
	}
	from, err := fingerprint(original[:len(prefix)])
	if err != nil {
		return Window{}, err
	}
	to, err := fingerprint(prefix)
	if err != nil || from != to {
		return Window{}, err
	}
	n := len(w.Entries)
	for n > 0 && w.Entries[n-1].At >= len(prefix) && len(prefix) < len(original) {
		n--
	}
	w.Entries = slices.Clone(w.Entries[:n])
	w.Snapshot = w.active()
	w.Version, w.MessageCount, w.Fingerprint = windowVersion, len(prefix), to
	w.RequestSignature, w.CompactedTokens = "", nil
	w.Projection, w.changes = nil, nil
	return w, nil
}

// Remap starts a fresh window at the handoff, retaining only the active state
// of the summarized history and the exact updates of pending submissions.
func (w Window) Remap(history []model.Message, anchors []int) (Window, error) {
	if len(anchors) <= w.MessageCount || !slices.IsSorted(anchors) || anchors[0] < 0 || anchors[len(anchors)-1] > len(history) {
		return Window{}, errors.New("invalid context window remapping")
	}
	pending := len(history)
	for i, m := range history {
		if handoffMessage(m) {
			pending = i + 1
		}
	}
	before := w
	before.Entries = nil
	var after []ContextEntry
	for _, entry := range w.Entries {
		if entry.At < 0 || entry.At >= len(anchors) {
			return Window{}, errors.New("invalid context window anchor")
		}
		entry.At = anchors[entry.At]
		if entry.At < pending || pending == len(history) {
			before.Entries = append(before.Entries, entry)
		} else {
			after = append(after, entry)
		}
	}
	snapshot := before.active()
	var inputs []InputSnapshot
	for _, entry := range after {
		input := InputSnapshot{At: entry.At}
		before.Entries = append(before.Entries, entry)
		modeChanged := false
		for _, c := range entry.Changes {
			modeChanged = modeChanged || c.Fragment.Kind == "collaboration_mode"
			f := c.Fragment
			if c.Operation == "remove" {
				f.Text = ""
			}
			input.Fragments = append(input.Fragments, f)
		}
		if modeChanged {
			// A retained notice can reference a definition that existed only
			// in summarized history. Restore it at the first retained use.
			input.Kinds = []string{"mode_workflow"}
			input.Fragments = slices.DeleteFunc(input.Fragments, func(f Fragment) bool { return f.Kind == "mode_workflow" })
			for _, f := range before.active() {
				if f.Kind == "mode_workflow" {
					input.Fragments = append(input.Fragments, f)
				}
			}
		}
		inputs = append(inputs, input)
	}
	_, next, err := (Window{}).Prepare(nil, snapshot)
	if err != nil {
		return Window{}, err
	}
	next.DisabledGroups = w.DisabledGroups
	_, next, err = next.PrepareInputs(history, w.Snapshot, "", inputs)
	return next, err
}

// Rebind transfers a verified window to a host copy whose local IDs have
// changed in place. Message boundaries and roles must remain unchanged.
func (w Window) Rebind(history []model.Message) (Window, error) {
	if w.Version == 0 {
		return w, nil
	}
	if w.MessageCount != len(history) {
		return Window{}, errors.New("context rebind changed message count")
	}
	var err error
	w.Fingerprint, err = fingerprint(history)
	w.RequestSignature, w.CompactedTokens, w.Projection = "", nil, nil
	return w, err
}

// Rebuild superseded host guidance once, preserving mode decisions, live
// sources, the transcript and user-supplied fragments.
func obsoletePolicy(f Fragment) bool {
	if generatedPolicy(f) {
		switch f.Kind {
		case "subagents":
			return strings.Contains(f.Text, "in Ultra and Persistent") ||
				strings.Contains(f.Text, "unless the active workflow sets the highest level")
		case "tool_workflow":
			return strings.Contains(f.Text, "ultra for proactive parallel delegation") ||
				strings.Contains(f.Text, "selected model's highest available reasoning level")
		}
	}
	if f.Role != model.MessageRoleDeveloper || f.Source != "prompt" || f.Lifecycle != "window" {
		return false
	}
	switch f.Kind {
	case "codemode":
		return strings.HasPrefix(f.Text, "<codemode>\nUse codemode to batch independent calls with Promise.allSettled,") ||
			strings.Contains(f.Text, "\n- pi__")
	case "mode_workflow":
		return strings.Contains(f.Text, "\nApply only while listed in the latest collaboration mode.\n")
	case "reply":
		return strings.HasSuffix(f.Text, "A prose response alone cannot deliver the required result.")
	}
	return false
}

const previousSwarmEffort = "Leave reasoning unset. Each model runs at its highest supported effort."

// Upgrade only host-generated workflow IDs and the built-in delegation policy.
// Preserve custom instruction bodies, user messages and historical mode boundaries.
func upgradeReasoningPolicy(f Fragment) Fragment {
	if f.Role != model.MessageRoleDeveloper || f.Source != "prompt" {
		return f
	}
	switch f.Kind {
	case "collaboration_mode":
		if strings.Contains(f.Workflows, "ultra") {
			f.Workflows = strings.ReplaceAll(f.Workflows, "ultra", core.Swarm)
			f.Text = strings.NewReplacer("ultra", core.Swarm, "Proactive delegation is active", "Swarm delegation is active").Replace(f.Text)
		}
	case "mode_workflow":
		if f.Scope == "ultra" {
			f.Scope = core.Swarm
			f.Text = strings.Replace(f.Text, `<mode_workflow name="ultra">`, `<mode_workflow name="swarm">`, 1)
		}
		if f.Scope == core.Swarm && (strings.Contains(f.Text, "\n# Ultra\n") || strings.Contains(f.Text, previousSwarmEffort)) {
			f.Text = "<mode_workflow name=\"swarm\">\n" + Default(core.Swarm) + "\n</mode_workflow>"
		}
	case "ultra", core.Swarm:
		f.Kind = core.Swarm
		if strings.HasPrefix(f.Text, "# Ultra\n") || strings.Contains(f.Text, previousSwarmEffort) {
			f.Text = Default(core.Swarm)
		}
	}
	return f
}

func generatedPolicy(f Fragment) bool {
	return f.Role == model.MessageRoleDeveloper && f.Lifecycle == "window" &&
		(f.Source == "prompt" || f.Source == "clara-cloud" || f.Source == "host" && f.Scope == "current agent")
}

func codeModePolicy(f Fragment) bool {
	return f.Role == model.MessageRoleDeveloper && f.Source == "prompt" && f.Kind == "codemode"
}

// The first Code Mode request rebuilds host tool guidance. Never rewrite a
// user's rules, a tool exchange or a previously delivered mode decision.
func upgradeToolPolicy(f Fragment) (Fragment, bool) {
	if f.Role != model.MessageRoleDeveloper || f.Lifecycle == "live" {
		return f, true
	}
	switch f.Source {
	case "prompt":
		switch f.Kind {
		case "collaboration_mode":
			f.Workflows = strings.ReplaceAll(f.Workflows, "hashline", "editing")
			f.Text = strings.NewReplacer("hashline", "editing", "spawn_agent", "the subagent tools in codemode").Replace(f.Text)
			return f, true
		case "mode_workflow":
			switch f.Scope {
			case "hashline", "swarm", "persistent", "questions", "editing":
				return f, false
			}
		case "hashline", "commands", "tasks", "search", "editing":
			return f, false
		}
	case "host", "clara-cloud":
		switch f.Kind {
		case "permissions_instructions", "tool_workflow", "agent_role", "interactive_replies", "memory_updates":
			return f, false
		}
	}
	return f, true
}

func legacyToolPolicy(f Fragment) bool {
	if f.Role != model.MessageRoleDeveloper || f.Lifecycle == "live" {
		return false
	}
	switch f.Source {
	case "prompt":
		if f.Kind == "tasks" || f.Kind == "hashline" || f.Scope == "hashline" {
			return true
		}
	case "host", "clara-cloud":
	default:
		return false
	}
	return strings.Contains(f.Text, "exec_command") || strings.Contains(f.Text, "write_stdin") ||
		strings.Contains(f.Text, "spawn_agent") || strings.Contains(f.Workflows, "hashline") ||
		strings.Contains(f.Text, "anchored=true") || strings.Contains(f.Text, "anchored read")
}

func (w Window) upgradeToolGuidance() Window {
	if slices.ContainsFunc(w.Snapshot, codeModePolicy) {
		return w
	}
	for _, entry := range w.Entries {
		if slices.ContainsFunc(entry.Changes, func(c Change) bool { return legacyToolPolicy(c.Fragment) }) {
			return w.transform(upgradeToolPolicy)
		}
	}
	return w
}

func upgradeToolInputs(inputs []InputSnapshot, refresh, codeMode bool) []InputSnapshot {
	out := slices.Clone(inputs)
	for i, input := range inputs {
		var upgraded []Fragment
		for j, f := range input.Fragments {
			if next := upgradeReasoningPolicy(f); next != f {
				if upgraded == nil {
					upgraded = slices.Clone(input.Fragments)
				}
				upgraded[j] = next
			}
		}
		if upgraded != nil {
			input.Fragments, out[i].Fragments = upgraded, upgraded
		}
		if refresh && slices.ContainsFunc(input.Fragments, obsoletePolicy) {
			out[i].Fragments = slices.DeleteFunc(slices.Clone(input.Fragments), generatedPolicy)
			continue
		}
		if !codeMode || !slices.ContainsFunc(input.Fragments, legacyToolPolicy) || slices.ContainsFunc(input.Fragments, codeModePolicy) {
			continue
		}
		var fragments []Fragment
		for _, f := range input.Fragments {
			if next, keep := upgradeToolPolicy(f); keep {
				fragments = append(fragments, next)
			}
		}
		out[i].Fragments = fragments
	}
	return out
}

// A settings change invalidates superseded host tool instructions, even when
// an older input was queued before the change. Keep user text and mode history.
func (w Window) refreshGroups(groups core.ToolGroups, current []Fragment, inputs []InputSnapshot) (Window, []InputSnapshot) {
	var disabled []string
	for group, enabled := range groups {
		if !enabled {
			disabled = append(disabled, group)
		}
	}
	slices.Sort(disabled)
	signature := strings.Join(disabled, ",")
	if signature == w.DisabledGroups && len(inputs) == 0 {
		return w, inputs
	}
	latest := map[fragmentKey]string{}
	for _, f := range current {
		if generatedPolicy(f) {
			latest[key(f)] = f.Text
		}
	}
	stale := func(f Fragment) bool {
		if !generatedPolicy(f) {
			return false
		}
		if f.Kind == "mode_workflow" && (f.Scope == "plan" || f.Scope == "execute") {
			return false
		}
		text, ok := latest[key(f)]
		return !ok || text != f.Text
	}
	if signature != w.DisabledGroups {
		w = w.Without(stale)
		w.DisabledGroups = signature
	}
	if len(inputs) > 0 {
		inputs = slices.Clone(inputs)
		for i, input := range inputs {
			if slices.ContainsFunc(input.Fragments, stale) {
				inputs[i].Fragments = slices.DeleteFunc(slices.Clone(input.Fragments), stale)
			}
		}
	}
	return w, inputs
}
