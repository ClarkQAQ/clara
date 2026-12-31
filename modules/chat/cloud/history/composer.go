package history

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/submission"
	"clara/internal/apperror"
	"clara/internal/selected/chat/cloud/composer"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/storage/cloud/agentfs"
)

type ComposedInput struct {
	Draft, Body string
	Skills      []ComposerSkill
	References  []KnowledgeReference
}

type conversationReference struct {
	Title   string `json:"title"`
	OwnerID string `json:"owner_id"`
}

func conversationReferences(content *composer.Content) []conversationReference {
	if content == nil {
		return nil
	}
	var refs []conversationReference
	seen := make(map[string]bool)
	for _, part := range content.Parts {
		if chat := part.Chat; chat != nil && !seen[chat.ConversationID] {
			seen[chat.ConversationID] = true
			refs = append(refs, conversationReference{Title: chat.Title, OwnerID: chat.ConversationID})
		}
	}
	return refs
}

var errConversationReferenceUnavailable = apperror.Wrap(host.ErrInvalid, "conversation_reference_unavailable", "A referenced conversation is unavailable.", nil)

type deviceKey struct {
	kind, id string
}

func (s *Service) ValidateComposerReferences(ctx context.Context, client *ent.Client, chat *ent.Conversation, content *composer.Content) error {
	if content == nil {
		return nil
	}
	refs := conversationReferences(content)
	ids := make([]string, 0, len(refs))
	for _, ref := range refs {
		if chat.Temporary || ref.OwnerID == chat.ID || ref.OwnerID == "" || strings.TrimSpace(ref.Title) == "" {
			return errConversationReferenceUnavailable
		}
		ids = append(ids, ref.OwnerID)
	}
	for batch := range slices.Chunk(ids, 200) {
		count, err := client.Conversation.Query().Where(conversation.IDIn(batch...),
			conversation.AccountIDEQ(chat.AccountID), conversation.TemporaryEQ(false)).Count(ctx)
		if err != nil {
			return err
		}
		if count != len(batch) {
			return errConversationReferenceUnavailable
		}
	}
	var available map[deviceKey]bool
	for _, part := range content.Parts {
		d := part.Device
		if d == nil {
			continue
		}
		if available == nil {
			devices, err := s.Devices.AvailableReferences(ctx, client, chat.AccountID)
			if err != nil {
				return err
			}
			available = make(map[deviceKey]bool, len(devices))
			for _, item := range devices {
				available[deviceKey{item.Kind, item.ID}] = true
			}
		}
		if !available[deviceKey{d.Kind, d.ID}] || strings.TrimSpace(d.Name) == "" || d.Kind == "ssh" && d.Name != d.ID {
			return apperror.Wrap(host.ErrInvalid, "device_reference_unavailable", "A referenced device is unavailable.", map[string]string{"name": d.Name})
		}
	}
	return nil
}

const ConversationLookupPrompt = "\n\nThe user referenced these conversations. Use clara__context__list with scope=\"all\" and the corresponding owner_id to read relevant messages as needed.\n"

const DeviceLookupPrompt = "\n\nThe user referenced these devices. Match them to the currently available workspace roots. Pass the listed directory URI as cwd when running shell on a device.\n"

type deviceReference struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	Workdir string `json:"workdir_prefix,omitempty"`
}

func deviceReferences(content *composer.Content) []deviceReference {
	var refs []deviceReference
	seen := make(map[deviceKey]bool)
	for _, part := range content.Parts {
		d := part.Device
		if d == nil || seen[deviceKey{d.Kind, d.ID}] {
			continue
		}
		seen[deviceKey{d.Kind, d.ID}] = true
		target := agentfs.Target{Scheme: "device", Alias: d.ID, Path: "/"}
		ref := deviceReference{Kind: d.Kind, Name: d.Name}
		if d.Kind == "container" {
			target.Scheme = "container"
		}
		if d.Kind == "ssh" {
			target.Scheme = "ssh"
			ref.Workdir = target.String()
			target.Scheme = "sftp"
		}
		ref.Path = target.String()
		refs = append(refs, ref)
	}
	return refs
}

// Only model inputs include lookup instructions. Stored messages keep their display text.
func WithComposerReferences(body string, content *composer.Content) string {
	if content == nil {
		return body
	}
	if refs := conversationReferences(content); len(refs) > 0 {
		data, _ := json.Marshal(refs)
		body += ConversationLookupPrompt + string(data)
	}
	if refs := deviceReferences(content); len(refs) > 0 {
		data, _ := json.Marshal(refs)
		body += DeviceLookupPrompt + string(data)
	}
	return body
}

// VisibleMessageText omits the model instructions generated for inline skills.
func VisibleMessageText(row *ent.Message) string {
	if row.ComposerContent != nil {
		return row.ComposerContent.Text()
	}
	return row.Body
}

// Keep every mention in the draft, but load each resource only once.
func ComposeInput(content *composer.Content) ComposedInput {
	input := ComposedInput{Draft: content.Text(), Skills: []ComposerSkill{}}
	paths := make(map[string]bool)
	sources := make(map[KnowledgeReference]bool)
	var instructions strings.Builder
	for _, part := range content.Parts {
		switch {
		case part.Skill != nil:
			skill := part.Skill
			if paths[skill.Path] {
				continue
			}
			paths[skill.Path] = true
			input.Skills = append(input.Skills, ComposerSkill{Name: skill.Name, Path: skill.Path})
			fmt.Fprintf(&instructions, "Use skill %q (%s).\n\n", skill.Name, skill.Path)
		case part.Wiki != nil:
			ref := KnowledgeReference{PageID: part.Wiki.PageID}
			if !sources[ref] {
				sources[ref] = true
				input.References = append(input.References, ref)
			}
		}
	}
	input.Body = strings.TrimSpace(instructions.String() + strings.TrimSpace(input.Draft))
	return input
}

func CheckInputBytes(size, limit int, kind string) error {
	if size <= limit {
		return nil
	}
	return apperror.Wrap(host.ErrInvalid, kind+"_too_long", fmt.Sprintf("%s exceeds %d UTF-8 bytes", kind, limit),
		map[string]string{"limit": fmt.Sprint(limit)})
}

func ValidSubmissionContent(body string, skills []ComposerSkill, hasFiles bool) bool {
	if strings.TrimSpace(body) == "" && !hasFiles {
		return false
	}
	for _, skill := range skills {
		if skill.Name == "" || skill.Path == "" || len(skill.Name)+len(skill.Path) > 4096 {
			return false
		}
	}
	return true
}

// Older composers displayed selected skills and Wiki sources above the draft.
func LegacyComposerContent(draft string, skills []ComposerSkill, refs []KnowledgeReference) *composer.Content {
	if len(skills) == 0 && len(refs) == 0 {
		return nil
	}
	content := &composer.Content{}
	for _, skill := range skills {
		content.Parts = append(content.Parts, composer.Part{Skill: &composer.Skill{Name: skill.Name, Path: skill.Path}})
	}
	for _, ref := range refs {
		content.Parts = append(content.Parts, composer.Part{Wiki: &composer.Wiki{PageID: ref.PageID}})
	}
	if draft != "" {
		content.Parts = append(content.Parts, composer.Part{Text: draft})
	}
	return content
}

func SubmissionContent(row *ent.Submission) (*composer.Content, error) {
	if row.ComposerContent != nil {
		return row.ComposerContent, nil
	}
	var skills []ComposerSkill
	if err := json.Unmarshal(row.Skills, &skills); err != nil {
		return nil, err
	}
	refs, err := DecodeKnowledgeReferences(row.KnowledgeReferences)
	if err != nil {
		return nil, err
	}
	return LegacyComposerContent(row.Draft, skills, refs), nil
}

// RestoreComposerContent fills in legacy selections for a page without modifying storage.
func RestoreComposerContent(ctx context.Context, client *ent.Client, rows []*ent.Message) error {
	var keys []string
	byKey := make(map[string]*ent.Message)
	for _, row := range rows {
		if row.ComposerContent != nil || row.Role != "user" || row.ChannelID != "web" || row.SendKey != "" {
			continue
		}
		keys = append(keys, row.Key)
		byKey[row.Key] = row
	}
	if len(keys) == 0 {
		return nil
	}
	receipts, err := client.Submission.Query().Where(submission.KeyIn(keys...)).
		Select(submission.FieldKey, submission.FieldDraft, submission.FieldSkills, submission.FieldKnowledgeReferences).All(ctx)
	if err != nil {
		return err
	}
	for _, receipt := range receipts {
		content, err := SubmissionContent(receipt)
		if err != nil {
			return err
		}
		byKey[receipt.Key].ComposerContent = content
		delete(byKey, receipt.Key)
	}
	// Inherited messages have no submission receipt, but retain explicit Wiki sources.
	for _, row := range byKey {
		refs, err := DecodeKnowledgeReferences(row.KnowledgeReferences)
		if err != nil {
			return err
		}
		row.ComposerContent = LegacyComposerContent(row.Body, nil, refs)
	}
	return nil
}
