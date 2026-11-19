package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"strings"

	"clara-cloud/ent"
	"clara-cloud/ent/conversation"
	"clara-cloud/ent/run"
	"clara-cloud/ent/turninput"
	"clara-cloud/internal/knowledge"
	"clara-code/pkg/model"
	"clara-code/pkg/util/id"
)

const maxKnowledgeReferences = 10

type KnowledgeReference struct {
	SpaceID string `json:"spaceId"`
	PageID  string `json:"pageId,omitempty"`
}

func DecodeKnowledgeReferences(raw json.RawMessage) ([]KnowledgeReference, error) {
	var references []KnowledgeReference
	if len(raw) == 0 {
		return nil, nil
	}
	err := json.Unmarshal(raw, &references)
	if len(references) == 0 {
		references = nil
	}
	return references, err
}

func encodeKnowledgeReferences(references []KnowledgeReference) json.RawMessage {
	if len(references) == 0 {
		return json.RawMessage("[]")
	}
	raw, _ := json.Marshal(references)
	return raw
}

func ProjectKnowledgeReferences(project *ent.SidebarGroup) ([]KnowledgeReference, error) {
	if project == nil {
		return nil, nil
	}
	return DecodeKnowledgeReferences(project.KnowledgeReferences)
}

func knowledgeReferenceWellFormed(ref KnowledgeReference) bool {
	validID := func(value string) bool {
		return len(value) <= 128 && !strings.ContainsAny(value, "/\\?# \t\r\n\x00")
	}
	return ref.SpaceID != "" && validID(ref.SpaceID) && validID(ref.PageID)
}

func (s *Service) ValidateKnowledgeReferences(ctx context.Context, client *ent.Client, account string, refs []KnowledgeReference) error {
	if len(refs) == 0 {
		return nil
	}
	if s.Knowledge == nil || len(refs) > maxKnowledgeReferences {
		return ErrInvalid
	}
	seen := make(map[KnowledgeReference]bool, len(refs))
	for _, ref := range refs {
		if !knowledgeReferenceWellFormed(ref) || seen[ref] {
			return ErrInvalid
		}
		seen[ref] = true
		if err := s.Knowledge.AuthorizeReference(ctx, client, account, ref.SpaceID, ref.PageID, false); err != nil {
			return err
		}
	}
	return nil
}

func knowledgeAllowed(chat *ent.Conversation, project *ent.SidebarGroup) bool {
	return !chat.Temporary && chat.Kind == conversation.KindOrdinary && workspaceRoot(project) == ""
}

func pageConversationReference(chat *ent.Conversation) KnowledgeReference {
	return KnowledgeReference{SpaceID: chat.KnowledgeSpaceID, PageID: chat.KnowledgePageID}
}

func (s *Service) validateSubmissionKnowledge(ctx context.Context, client *ent.Client, chat *ent.Conversation, project *ent.SidebarGroup, in SubmitInput) error {
	bound := pageConversationReference(chat)
	if bound.PageID == "" && len(in.KnowledgeReferences) == 0 && !in.KnowledgeEdit {
		return nil
	}
	if s.Knowledge == nil || !knowledgeAllowed(chat, project) {
		return ErrInvalid
	}
	if err := s.ValidateKnowledgeReferences(ctx, client, chat.AccountID, in.KnowledgeReferences); err != nil {
		return err
	}
	if in.KnowledgeEdit && (bound.PageID == "" || chat.PlanMode) {
		return ErrInvalid
	}
	if bound.PageID != "" {
		return s.Knowledge.AuthorizeReference(ctx, client, chat.AccountID, bound.SpaceID, bound.PageID, in.KnowledgeEdit)
	}
	return nil
}

// GetOrCreatePageConversation opens the caller's private chat for the page.
func (s *Service) GetOrCreatePageConversation(ctx context.Context, account, spaceID, pageID string) (*ent.Conversation, error) {
	ref := KnowledgeReference{SpaceID: spaceID, PageID: pageID}
	if s.Knowledge == nil || pageID == "" || !knowledgeReferenceWellFormed(ref) {
		return nil, ErrInvalid
	}
	var chat *ent.Conversation
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		if err := s.Knowledge.AuthorizeReference(ctx, tx.Client(), account, spaceID, pageID, false); err != nil {
			return err
		}
		var err error
		chat, err = tx.Conversation.Query().Where(conversation.AccountIDEQ(account), conversation.KnowledgeSpaceIDEQ(spaceID),
			conversation.KnowledgePageIDEQ(pageID)).Only(ctx)
		if !ent.IsNotFound(err) {
			return err
		}
		chat, err = createConversationRecord(ctx, tx, id.New("chat"), account, "页面聊天", conversation.KindOrdinary, "", func(create *ent.ConversationCreate) {
			create.SetKnowledgeSpaceID(spaceID).SetKnowledgePageID(pageID)
		})
		if err == nil {
			s.DB.NotifyAccountActivityAfterCommit(tx, account)
		}
		return err
	})
	return chat, err
}

type knowledgeAccess struct {
	read []knowledge.Reference
	edit KnowledgeReference
}

func (a knowledgeAccess) canRead(ref knowledge.Reference) bool {
	return slices.ContainsFunc(a.read, func(scope knowledge.Reference) bool {
		return scope.SpaceID == ref.SpaceID && (scope.PageID == "" || scope.PageID == ref.PageID)
	})
}

func unavailableKnowledge(err error) bool {
	return ent.IsNotFound(err) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission)
}

func (s *Service) activeKnowledgeAccess(ctx context.Context, j job) (access knowledgeAccess, err error) {
	if s.Knowledge == nil || j.temporary || j.kind != string(conversation.KindOrdinary) || j.turn == "" {
		return access, nil
	}
	err = s.DB.Read(ctx, func(tx *ent.Tx) error {
		client := tx.Client()
		chat, err := ownedConversation(ctx, client, j.account, j.conversation)
		if err != nil {
			return err
		}
		project, err := readProject(ctx, client, j.account, chat.GroupID)
		if err != nil || !knowledgeAllowed(chat, project) {
			return err
		}
		rows, err := client.TurnInput.Query().Where(turninput.TurnIDEQ(j.turn), turninput.DeliveredEQ(true),
			turninput.HasRunWith(run.ConversationIDEQ(j.conversation), run.StateEQ(run.StateRunning))).WithMessage().
			Order(ent.Desc(turninput.FieldID)).All(ctx)
		if err != nil || len(rows) == 0 {
			return err
		}
		var references []KnowledgeReference
		var editRequested bool
		for _, row := range rows {
			msg := row.Edges.Message
			if msg.Role != "user" {
				continue
			}
			selected, err := DecodeKnowledgeReferences(msg.KnowledgeReferences)
			if err != nil {
				return err
			}
			references = append(references, selected...)
			editRequested = editRequested || row.KnowledgeEdit
		}
		if len(references) == 0 {
			references, err = ProjectKnowledgeReferences(project)
			if err != nil {
				return err
			}
		}
		bound := pageConversationReference(chat)
		if bound.PageID != "" {
			references = append([]KnowledgeReference{bound}, references...)
		}
		seen := make(map[KnowledgeReference]bool)
		for _, ref := range references {
			if seen[ref] {
				continue
			}
			seen[ref] = true
			if err := s.Knowledge.AuthorizeReference(ctx, client, j.account, ref.SpaceID, ref.PageID, false); err != nil {
				if unavailableKnowledge(err) {
					continue
				}
				return err
			}
			access.read = append(access.read, knowledge.Reference{SpaceID: ref.SpaceID, PageID: ref.PageID})
			if len(access.read) == maxKnowledgeReferences {
				break
			}
		}
		if editRequested && bound.PageID != "" && !j.inPlanMode() {
			err := s.Knowledge.AuthorizeReference(ctx, client, j.account, bound.SpaceID, bound.PageID, true)
			if err == nil {
				access.edit = bound
			} else if !unavailableKnowledge(err) {
				return err
			}
		}
		return nil
	})
	return access, err
}

// The effect and its receipt are committed together. A restarted worker can
// resolve a pending edit without keeping the Markdown arguments in its state.
func (s *Service) recoverKnowledgeEdits(ctx context.Context, j job, state *checkpoint) error {
	if s.Knowledge == nil {
		return nil
	}
	for _, message := range state.Staged {
		for _, part := range message.Content {
			call, ok := model.AsMessagePart[model.ToolCallPart](part)
			if !ok || call.ToolName != knowledgeEditPageTool || !state.Effects[call.ToolCallID] || len(state.Results[call.ToolCallID].Content) > 0 {
				continue
			}
			chat, err := s.Get(ctx, j.account, j.conversation)
			if err != nil {
				return err
			}
			ref := pageConversationReference(chat)
			revision, found, err := s.Knowledge.PageSaveReceipt(ctx, j.account, ref.SpaceID, ref.PageID, knowledgeEditID(j.turn, call.ToolCallID))
			var output model.ToolResultOutputContent
			switch {
			case unavailableKnowledge(err):
				output = model.ToolResultOutputContentError{Error: errors.New(knowledgeUnavailable)}
			case err != nil:
				return err
			case found:
				result, err := knowledgeRevisionResult(revision)
				if err != nil {
					return err
				}
				output = model.ToolResultOutputContentText{Text: result.Content}
			default:
				output = model.ToolResultOutputContentError{Error: errors.New("上次编辑未提交，请重新读取当前版本后重试。")}
			}
			if state.Results == nil {
				state.Results = make(map[string]model.Message)
			}
			state.Results[call.ToolCallID] = model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{
				model.ToolResultPart{ToolCallID: call.ToolCallID, Output: output},
			}}
		}
	}
	return nil
}
