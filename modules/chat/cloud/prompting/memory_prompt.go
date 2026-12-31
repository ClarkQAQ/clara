package prompting

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	"clara/internal/selected/chat/cloud/checkpoint"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/prompts"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

var emptyMemoryDigest = fmt.Sprintf("%x", sha256.Sum256(nil))

func (s *Service) ReadMemoryChange(ctx context.Context, j turnstate.Job, state *checkpoint.State) (*checkpoint.MemoryChange, error) {
	if !j.ImportantMemoryAllowed() {
		return nil, nil
	}
	previous := emptyMemoryDigest
	if len(state.PendingMemory) > 0 {
		previous = state.PendingMemory[len(state.PendingMemory)-1].Digest
	} else {
		window, _ := prompt.LoadWindow(state.PromptWindow)
		if memory := MemoryFromWindow(window); memory.Digest != "" {
			previous = memory.Digest
		}
	}
	body, digest, err := s.Blobs.Scope(blob.Memory).ReadChanged(ctx, j.Account, blob.MemoryPath, previous)
	if err != nil || digest == previous {
		return nil, err
	}
	text, err := renderMemoryFile(body)
	if err != nil {
		return nil, err
	}
	return &checkpoint.MemoryChange{At: len(state.History), Digest: digest, Text: text}, nil
}

func renderMemoryFile(body []byte) (string, error) {
	text := string(body)
	if strings.TrimSpace(text) == "" {
		text = prompts.MustRender("memory-cleared", nil)
	}
	return prompts.Render("memory-file", text)
}

func MemoryFromWindow(window prompt.Window) checkpoint.MemoryChange {
	for _, fragment := range window.Snapshot {
		if fragment.Kind == checkpoint.MemoryFragmentKind {
			return memoryFromFragment(fragment)
		}
	}
	return checkpoint.MemoryChange{}
}

func memoryFromFragment(fragment prompt.Fragment) checkpoint.MemoryChange {
	digest, _ := strings.CutPrefix(fragment.Lifecycle, checkpoint.MemoryLifecycle)
	return checkpoint.MemoryChange{Digest: digest, Text: fragment.Text}
}

func TranslateMemoryChanges(changes []checkpoint.MemoryChange, removed int) []checkpoint.MemoryChange {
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
func (p Request) inputSnapshots() []prompt.InputSnapshot {
	inputs := slices.Clone(p.Inputs)
	if p.noMemory {
		for i, input := range inputs {
			inputs[i].Fragments = slices.DeleteFunc(slices.Clone(input.Fragments), func(f prompt.Fragment) bool {
				return f.Kind == checkpoint.MemoryFragmentKind
			})
		}
	} else {
		for _, change := range p.Memory {
			inputs = append(inputs, prompt.InputSnapshot{At: change.At, Role: model.MessageRoleUser, Fragments: []prompt.Fragment{change.Fragment()}})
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

func (p Request) pruneWindow(window prompt.Window) prompt.Window {
	var currentFS, currentRole, currentShell string
	var face, global bool
	for _, f := range p.Fragments {
		if f.Kind == "environment" && f.Source == "filesystem" {
			currentFS = f.Text
		}
		if f.Kind == "environment" && f.Source == "shell" {
			currentShell = f.Text
		}
		if f.Kind == "agent_role" && f.Source == "clara-cloud" {
			currentRole = f.Text
		}
		face = face || f.Kind == "clara__face__set_expression"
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
		case "local_commands":
			return f.Source == "clara-cloud" && f.Role == model.MessageRoleDeveloper
		case "agent_role":
			return f.Source == "clara-cloud" && f.Role == model.MessageRoleDeveloper && f.Text != currentRole
		case checkpoint.MemoryFragmentKind, "account_memory", "memory_updates":
			return p.noMemory
		case "knowledge_policy", "knowledge_sources":
			return !p.Has["read"]
		case "knowledge_updates":
			return !p.Has["write"]
		case "clara__face__set_expression":
			return !face
		case "workspace_instructions":
			return f.Source == "local://"+agentfs.InstructionsPath && (global || p.resident && f.Text == formerPersonalTemplate)
		case "environment":
			if f.Source == "shell" {
				return f.Text != currentShell
			}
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

func (p Request) approvedPlanInHistory(history []model.Message) bool {
	if p.ApprovedID == "" {
		return false
	}
	for _, message := range history {
		header, body, ok := chatlog.ModelInputHeader(message)
		if !ok || !chatlog.IsApprovalMessage(p.Conversation, header.ID, p.ApprovedID) {
			continue
		}
		// Compaction may retain the message header and only part of the plan.
		if markdown, ok := strings.CutPrefix(body, chatlog.ApprovedPlanInstruction); ok {
			return slices.ContainsFunc(p.Fragments, func(f prompt.Fragment) bool {
				return f.Kind == "approved_plan" && strings.HasPrefix(markdown, f.Text)
			})
		}
	}
	return false
}

func (p Request) PrepareWindow(history []model.Message, window prompt.Window) ([]model.Message, prompt.Window, error) {
	window = p.pruneWindow(window)
	fragments := slices.Clone(p.Fragments)
	if p.approvedPlanInHistory(history) {
		fragments = slices.DeleteFunc(fragments, func(f prompt.Fragment) bool { return f.Kind == "approved_plan" })
	}
	if memory := MemoryFromWindow(window); memory.Digest != "" {
		fragments = append(fragments, memory.Fragment())
	}
	inputs := p.inputSnapshots()
	for _, input := range inputs {
		fragments = input.Apply(fragments)
	}
	return window.PrepareInputs(history, fragments, p.Base, inputs)
}

func (p Request) PrepareCompactedWindow(history []model.Message, anchors []int, window prompt.Window) ([]model.Message, prompt.Window, error) {
	next, err := window.Remap(history, anchors)
	if err != nil {
		return nil, next, err
	}
	fragments := next.Snapshot
	if p.ApprovedID != "" && !p.approvedPlanInHistory(history) && !slices.ContainsFunc(fragments, func(f prompt.Fragment) bool { return f.Kind == "approved_plan" }) {
		for _, f := range p.Fragments {
			if f.Kind == "approved_plan" {
				fragments = append(slices.Clone(fragments), f)
			}
		}
	}
	return next.PrepareWithBase(history, fragments, p.Base)
}

func SummaryWindow(window prompt.Window) prompt.Window {
	return window.Without(func(f prompt.Fragment) bool { return f.Kind == checkpoint.MemoryFragmentKind || f.Lifecycle == "live" })
}
