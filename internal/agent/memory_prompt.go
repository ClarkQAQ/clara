package agent

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	"clara/internal/agent/prompts"
	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

const (
	memoryFragmentKind = "account_memory_file"
	memoryLifecycle    = "input:sha256:"
	legacyMemoryNotice = "\n[File truncated; read the source for more.]"
)

var emptyMemoryDigest = fmt.Sprintf("%x", sha256.Sum256(nil))

// memoryChange is checkpointed with the input batch before its prompt is assembled.
type memoryChange struct {
	At     int
	Digest string
	Text   string
}

func (m memoryChange) fragment() prompt.Fragment {
	return prompt.Fragment{
		Kind: memoryFragmentKind, Source: "local://" + agentfs.MemoryPath,
		Scope: "account", Lifecycle: memoryLifecycle + m.Digest, Role: model.MessageRoleUser, Text: m.Text,
	}
}

func (s *Service) readMemoryChange(ctx context.Context, j job, state *checkpoint) (*memoryChange, error) {
	if !j.importantMemoryAllowed() {
		return nil, nil
	}
	previous := emptyMemoryDigest
	if len(state.PendingMemory) > 0 {
		previous = state.PendingMemory[len(state.PendingMemory)-1].Digest
	} else {
		window, _ := prompt.LoadWindow(state.PromptWindow)
		if memory := memoryFromWindow(window); memory.Digest != "" {
			previous = memory.Digest
		}
	}
	body, digest, err := s.Blobs.Scope(blob.Memory).ReadChanged(ctx, j.account, blob.MemoryPath, previous)
	if err != nil || digest == previous {
		return nil, err
	}
	text, err := renderMemoryFile(body)
	if err != nil {
		return nil, err
	}
	return &memoryChange{At: len(state.History), Digest: digest, Text: text}, nil
}

func renderMemoryFile(body []byte) (string, error) {
	text := string(body)
	if strings.TrimSpace(text) == "" {
		text = prompts.MustRender("memory-cleared", nil)
	}
	return prompts.Render("memory-file", text)
}

func (m memoryChange) wasTruncated() bool {
	if m.Digest == "" || !strings.HasSuffix(m.Text, legacyMemoryNotice+"\n</MEMORY>") {
		return false
	}
	_, body, ok := strings.Cut(m.Text, "\n<MEMORY>\n")
	if !ok {
		return false
	}
	// The original digest was computed over the full file, before clipping.
	body = strings.TrimSuffix(body, "\n</MEMORY>")
	return fmt.Sprintf("%x", sha256.Sum256([]byte(body))) != m.Digest
}

// Restore the same file revision in a freshly decoded window without moving its input anchors.
func (s *Service) restorePromptMemory(ctx context.Context, j job, window *prompt.Window, pending []memoryChange) ([]memoryChange, error) {
	if !j.importantMemoryAllowed() {
		return pending, nil
	}
	prior := memoryFromWindow(*window)
	if !prior.wasTruncated() && !slices.ContainsFunc(pending, memoryChange.wasTruncated) {
		return pending, nil
	}
	store := s.Blobs.Scope(blob.Memory)
	digest, err := store.Revision(ctx, j.account, blob.MemoryPath)
	if err != nil {
		return nil, err
	}
	needsRestore := func(memory memoryChange) bool {
		return memory.Digest == digest && memory.wasTruncated()
	}
	restorePending := slices.ContainsFunc(pending, needsRestore)
	if !needsRestore(prior) && !restorePending {
		return pending, nil
	}
	body, currentDigest, err := store.ReadVersion(ctx, j.account, blob.MemoryPath)
	if err != nil || currentDigest != digest {
		return pending, err
	}
	text, err := renderMemoryFile(body)
	if err != nil {
		return nil, err
	}
	restore := func(fragment *prompt.Fragment) {
		if fragment.Kind == memoryFragmentKind && needsRestore(memoryFromFragment(*fragment)) {
			fragment.Text = text
		}
	}
	for i := range window.Snapshot {
		restore(&window.Snapshot[i])
	}
	for i := range window.Entries {
		for k := range window.Entries[i].Changes {
			restore(&window.Entries[i].Changes[k].Fragment)
		}
	}
	if restorePending {
		pending = slices.Clone(pending)
		for i := range pending {
			if needsRestore(pending[i]) {
				pending[i].Text = text
			}
		}
	}
	return pending, nil
}

func memoryFromWindow(window prompt.Window) memoryChange {
	for _, fragment := range window.Snapshot {
		if fragment.Kind == memoryFragmentKind {
			return memoryFromFragment(fragment)
		}
	}
	return memoryChange{}
}

func memoryFromFragment(fragment prompt.Fragment) memoryChange {
	digest, _ := strings.CutPrefix(fragment.Lifecycle, memoryLifecycle)
	return memoryChange{Digest: digest, Text: fragment.Text}
}

func translateMemoryChanges(changes []memoryChange, removed int) []memoryChange {
	if removed == 0 {
		return changes
	}
	adjusted := slices.Clone(changes)
	for i := range adjusted {
		adjusted[i].At = max(0, adjusted[i].At-removed)
	}
	return adjusted
}

// prepareWindow inserts each memory change before the first input it belongs to.
// Other host context can still use the normal window-wide change detection.
func (p requestPrompt) prepareWindow(history []model.Message, window prompt.Window) ([]model.Message, prompt.Window, error) {
	var current *prompt.Fragment
	for i := range window.Snapshot {
		if window.Snapshot[i].Kind == memoryFragmentKind {
			current = &window.Snapshot[i]
			break
		}
	}
	if !window.Matches(history) {
		window = prompt.Window{}
		current = nil
	} else if !samePromptCapabilities(window.Snapshot, p.fragments) {
		// Rebuild the capability policy while preserving memory's existing input anchors.
		_, rebuilt, err := (prompt.Window{}).Prepare(nil, p.fragments)
		if err != nil {
			return nil, window, err
		}
		for _, entry := range window.Entries {
			var changes []prompt.Change
			for _, change := range entry.Changes {
				if change.Fragment.Kind == memoryFragmentKind {
					changes = append(changes, change)
				}
			}
			if len(changes) > 0 {
				rebuilt.Entries = append(rebuilt.Entries, prompt.ContextEntry{At: entry.At, Changes: changes})
			}
		}
		if current != nil {
			rebuilt.Snapshot = append(rebuilt.Snapshot, *current)
		}
		rebuilt.MessageCount, rebuilt.Fingerprint = window.MessageCount, window.Fingerprint
		window = rebuilt
	}
	for _, change := range p.memory {
		if change.At < window.MessageCount {
			continue
		}
		fragment := change.fragment()
		current = &fragment
		// An initial context window places content in its prefix. Build the prefix
		// separately when historical messages or multiple batches already exist.
		if window.Version == 0 && change.At > 0 {
			var err error
			_, window, err = window.Prepare(history[:0], p.fragments)
			if err != nil {
				return nil, window, err
			}
		}
		prefix := history[:min(change.At+1, len(history))]
		var err error
		_, window, err = window.Prepare(prefix, append(slices.Clone(p.fragments), fragment))
		if err != nil {
			return nil, window, err
		}
	}
	fragments := p.fragments
	if current != nil {
		fragments = append(slices.Clone(fragments), *current)
	}
	request, next, err := window.Prepare(history, fragments)
	if err != nil {
		return nil, next, err
	}
	return p.withBase(request), next, nil
}

// Rebuild memory anchors at the positions retained by compaction.
func (p requestPrompt) prepareCompactedWindow(history []model.Message, anchors []int, window prompt.Window) ([]model.Message, prompt.Window, error) {
	p.memory = nil
	for _, entry := range window.Entries {
		for _, change := range entry.Changes {
			if change.Fragment.Kind != memoryFragmentKind {
				continue
			}
			memory := memoryFromFragment(change.Fragment)
			memory.At = anchors[entry.At]
			if last := len(p.memory) - 1; last >= 0 && p.memory[last].At == memory.At {
				p.memory[last] = memory
			} else {
				p.memory = append(p.memory, memory)
			}
		}
	}
	return p.prepareWindow(history, prompt.Window{})
}

func withoutWindowMemory(window prompt.Window) prompt.Window {
	window.Entries = slices.Clone(window.Entries)
	for i, entry := range window.Entries {
		window.Entries[i].Changes = slices.DeleteFunc(slices.Clone(entry.Changes), func(change prompt.Change) bool {
			return change.Fragment.Kind == memoryFragmentKind
		})
	}
	return window
}
