package agent

import (
	"cmp"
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

// Pending memory revisions from older checkpoints and newly captured inputs
// share one timeline. Never move a revision across a delivery boundary.
func (p requestPrompt) inputSnapshots() []prompt.InputSnapshot {
	inputs := slices.Clone(p.inputs)
	if !p.noMemory {
		for _, change := range p.memory {
			inputs = append(inputs, prompt.InputSnapshot{At: change.At, Role: model.MessageRoleUser, Fragments: []prompt.Fragment{change.fragment()}})
		}
	}
	slices.SortStableFunc(inputs, func(a, b prompt.InputSnapshot) int { return cmp.Compare(a.At, b.At) })
	merged := inputs[:0]
	for _, input := range inputs {
		if n := len(merged); n > 0 && input.At == merged[n-1].At && input.Role == merged[n-1].Role {
			previous := &merged[n-1]
			previous.Fragments = input.Apply(previous.Fragments)
			previous.Kinds = slices.Concat(previous.Kinds, input.Kinds)
			continue
		}
		merged = append(merged, input)
	}
	return merged
}

func (p requestPrompt) pruneWindow(window prompt.Window) prompt.Window {
	var currentFS string
	var face, global bool
	for _, f := range p.fragments {
		if f.Kind == "environment" && f.Source == "filesystem" {
			currentFS = f.Text
		}
		face = face || f.Kind == "face_expression"
	}
	if p.resident {
		for _, f := range window.Snapshot {
			if f.Kind == "permissions_instructions" && strings.Contains(f.Text, "global instructions") {
				global = true
			}
		}
	}
	return window.Without(func(f prompt.Fragment) bool {
		if !p.ssh && sshWorkspaceFragment(f) {
			return true
		}
		switch f.Kind {
		case memoryFragmentKind:
			return p.noMemory
		case "face_expression":
			return !face
		case "workspace_instructions":
			return global && f.Source == "local://"+agentfs.InstructionsPath
		case "environment":
			if f.Source == "filesystem" && f.Text != currentFS {
				for _, root := range strings.Split(f.Text, "<root>")[1:] {
					value, _, _ := strings.Cut(root, "</root>")
					if !strings.Contains(currentFS, "<root>"+value+"</root>") {
						return true
					}
				}
			}
		}
		return false
	})
}

// Only discard host-generated workspace guidance, never account instructions or history.
func sshWorkspaceFragment(f prompt.Fragment) bool {
	switch f.Kind {
	case "environment":
		return f.Source == "cwd" && agentfs.IsSSHWorkspace(f.Text) ||
			f.Source == "shell" && strings.Contains(f.Text, "SSH")
	case "permissions_instructions", "workspace_updates", "tool_workflow":
		if f.Source != "clara-cloud" {
			return false
		}
	default:
		if f.Source != "prompt" {
			return false
		}
	}
	return strings.Contains(f.Text, "sftp://") || strings.Contains(f.Text, "ssh://") ||
		strings.Contains(f.Text, "SSH") || strings.Contains(f.Text, "SFTP")
}

func (p requestPrompt) approvedPlanInHistory(history []model.Message) bool {
	if p.approvedID == "" {
		return false
	}
	for _, message := range history {
		header, body, ok := modelInputHeader(message)
		if !ok || !isApprovalMessage(p.conversation, header.id, p.approvedID) {
			continue
		}
		// Compaction may retain the message header and only part of the plan.
		if markdown, ok := strings.CutPrefix(body, approvedPlanInstruction); ok {
			return slices.ContainsFunc(p.fragments, func(f prompt.Fragment) bool {
				return f.Kind == "approved_plan" && strings.HasPrefix(markdown, f.Text)
			})
		}
	}
	return false
}

func (p requestPrompt) prepareWindow(history []model.Message, window prompt.Window) ([]model.Message, prompt.Window, error) {
	window = p.pruneWindow(window)
	fragments := slices.Clone(p.fragments)
	if p.approvedPlanInHistory(history) {
		fragments = slices.DeleteFunc(fragments, func(f prompt.Fragment) bool { return f.Kind == "approved_plan" })
	}
	if memory := memoryFromWindow(window); memory.Digest != "" {
		fragments = append(fragments, memory.fragment())
	}
	inputs := p.inputSnapshots()
	for _, input := range inputs {
		fragments = input.Apply(fragments)
	}
	return window.PrepareInputs(history, fragments, p.base, inputs)
}

func (p requestPrompt) prepareCompactedWindow(history []model.Message, anchors []int, window prompt.Window) ([]model.Message, prompt.Window, error) {
	next, err := window.Remap(history, anchors)
	if err != nil {
		return nil, next, err
	}
	fragments := next.Snapshot
	if p.approvedID != "" && !p.approvedPlanInHistory(history) && !slices.ContainsFunc(fragments, func(f prompt.Fragment) bool { return f.Kind == "approved_plan" }) {
		for _, f := range p.fragments {
			if f.Kind == "approved_plan" {
				fragments = append(slices.Clone(fragments), f)
			}
		}
	}
	return next.PrepareWithBase(history, fragments, p.base)
}

func summaryWindow(window prompt.Window) prompt.Window {
	return window.Without(func(f prompt.Fragment) bool { return f.Kind == memoryFragmentKind || f.Lifecycle == "live" })
}
