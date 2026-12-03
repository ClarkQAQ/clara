package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/internal/db/ent"
	"clara/internal/db/ent/agentcontext"
	"clara/internal/db/ent/channeldelivery"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/event"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/run"
	"clara/internal/db/ent/submission"
	"clara/pkg/model"
)

const (
	legacyProjectRoot      = "/.agents/projects/"
	legacyVoicePrefix      = "/.agents/outputs/voice_"
	inheritedAttachmentKey = blob.ConversationBranchAttachmentKey
)

// MigrateLegacyAgentFiles runs before requests, run recovery, and channel workers.
func (s *Service) MigrateLegacyAgentFiles(ctx context.Context) error {
	state, err := s.DB.Installation.Query().Only(ctx)
	if err != nil || state.ConversationFilesMigrated {
		return err
	}
	accounts, err := s.DB.Account.Query().IDs(ctx)
	if err != nil {
		return err
	}
	for _, account := range accounts {
		if err := s.migrateConversationFiles(ctx, account); err != nil {
			return fmt.Errorf("migrate conversation files for account %s: %w", account, err)
		}
	}
	if err := s.Blobs.MigrateProjectFolders(ctx); err != nil {
		return fmt.Errorf("migrate project folders: %w", err)
	}
	for _, account := range accounts {
		if err := s.Blobs.ArchiveLegacyAgentTree(ctx, account); err != nil {
			return fmt.Errorf("archive legacy agent files: %w", err)
		}
	}
	return s.DB.Installation.UpdateOneID(state.ID).SetConversationFilesMigrated(true).Exec(ctx)
}

type legacyFileMigration struct {
	store    *blob.Store
	account  string
	outputs  map[string]blob.Entry
	chats    map[string]*ent.Conversation
	files    map[string]map[string]string
	messages map[string][]MessageAttachment
}

func (s *Service) migrateConversationFiles(ctx context.Context, account string) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		outputs, err := s.Blobs.LegacyConversationOutputs(ctx, tx, account)
		if err != nil {
			return err
		}
		chats, err := tx.Conversation.Query().Where(conversation.AccountIDEQ(account)).All(ctx)
		if err != nil {
			return err
		}
		migration := legacyFileMigration{store: s.Blobs, account: account,
			outputs: make(map[string]blob.Entry, len(outputs)), chats: make(map[string]*ent.Conversation, len(chats)),
			files: make(map[string]map[string]string), messages: make(map[string][]MessageAttachment)}
		for _, entry := range outputs {
			migration.outputs[entry.Path] = entry
		}
		for _, chat := range chats {
			migration.chats[chat.ID] = chat
		}
		if err := migration.migrateSpeech(ctx, tx); err != nil {
			return err
		}
		if err := migration.migrateSavedSpeech(ctx, tx, chats); err != nil {
			return err
		}
		if err := migration.migrateMessages(ctx, tx); err != nil {
			return err
		}
		if err := migration.migrateReferences(ctx, tx, chats); err != nil {
			return err
		}
		for _, entry := range migration.outputs {
			name := "Legacy file · Unknown source"
			if strings.Contains(entry.Path, legacyVoicePrefix) {
				name = "Legacy voice recording · Unknown source"
			}
			chat := &ent.Conversation{ID: blob.LegacyConversationFileSource, AccountID: account, Title: name}
			if _, err := migration.storeFile(ctx, tx, chat, entry.Path, path.Base(entry.Path), entry.Path, 0, entry.Modified, "", ""); err != nil {
				return err
			}
		}
		var migrated []blob.Entry
		for _, output := range outputs {
			if _, preserved := migration.outputs[output.Path]; !preserved {
				migrated = append(migrated, output)
			}
		}
		return s.Blobs.RetireLegacyConversationOutputs(ctx, tx, account, migrated)
	})
}

func (m *legacyFileMigration) storeFile(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, source, name, key string, index int, created time.Time, submissionKey, inheritedSource string) (string, error) {
	if blob.IsConversationFilePath(source) {
		return source, nil
	}
	if name == "" {
		name = path.Base(source)
	}
	target := conversationAttachmentPath(key, index, name)
	scope, physical := blob.Space, source
	if inheritedSource != "" && blob.IsConversationFilePath(inheritedSource) {
		scope, physical = blob.ConversationFiles, inheritedSource
	}
	if err := m.store.BackfillConversationFile(ctx, tx, m.account, chat.ID, chat.Title, physical, target, scope, created, submissionKey); err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrInvalid) {
			return source, nil
		}
		return "", err
	}
	delete(m.outputs, source)
	if m.files[chat.ID] == nil {
		m.files[chat.ID] = make(map[string]string)
	}
	refs := m.files[chat.ID]
	refs[source] = target
	refs[localURI(agentfs.SpaceRoot+source)] = localURI(target)
	if chat.GroupID != "" {
		if name, ok := strings.CutPrefix(source, legacyProjectRoot+chat.GroupID); ok && strings.HasPrefix(name, "/") {
			refs[localURI(agentfs.SpaceRoot+name)] = localURI(target)
		}
	}
	return target, nil
}

func localURI(name string) string {
	return (agentfs.Target{Scheme: "local", Path: name}).String()
}

func (m *legacyFileMigration) migrateSpeech(ctx context.Context, tx *ent.Tx) error {
	if len(m.outputs) == 0 {
		return nil
	}
	query := tx.Event.Query().Where(event.HasConversationWith(conversation.AccountIDEQ(m.account)),
		event.KindIn("tool.call", "tool.result")).Order(event.ByID()).Limit(200)
	calls := make(map[int64]string)
	var after int64
	for {
		rows, err := query.Clone().Where(event.IDGT(after)).All(ctx)
		if err != nil || len(rows) == 0 {
			return err
		}
		for _, row := range rows {
			after = row.ID
			var data ToolActivity
			if json.Unmarshal([]byte(row.Body), &data) != nil {
				continue
			}
			if row.Kind == "tool.call" && data.Name == "speech_generate" {
				calls[row.ID] = row.ConversationID
			}
			if row.Kind != "tool.result" || calls[data.Call] != row.ConversationID {
				continue
			}
			delete(calls, data.Call)
			if err := m.captureSpeech(ctx, tx, m.chats[row.ConversationID], data.Detail); err != nil {
				return err
			}
		}
	}
}

func (m *legacyFileMigration) captureSpeech(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, detail string) error {
	uri, err := agentfs.Resolve(detail, "")
	if err != nil || chat == nil || uri.Scheme != "local" {
		return nil
	}
	legacy, ok := strings.CutPrefix(uri.Path, agentfs.SpaceRoot)
	if !ok || !strings.HasPrefix(legacy, legacyVoicePrefix) {
		return nil
	}
	physical := legacy
	if chat.GroupID != "" && m.outputs[legacyProjectRoot+chat.GroupID+legacy].Path != "" {
		physical = legacyProjectRoot + chat.GroupID + legacy
	}
	entry, exists := m.outputs[physical]
	if !exists {
		return nil
	}
	_, err = m.storeFile(ctx, tx, chat, physical, path.Base(legacy), physical, 0, entry.Modified, "", "")
	return err
}

func (m *legacyFileMigration) migrateSavedSpeech(ctx context.Context, tx *ent.Tx, chats []*ent.Conversation) error {
	var voice bool
	for name := range m.outputs {
		if strings.Contains(name, legacyVoicePrefix) {
			voice = true
			break
		}
	}
	if !voice {
		return nil
	}
	for _, chat := range chats {
		working, err := tx.AgentContext.Query().Where(agentcontext.ConversationIDEQ(chat.ID)).Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		var history []model.Message
		if working != nil && json.Unmarshal(working.History, &history) == nil {
			if err := m.captureSpeechResults(ctx, tx, chat, history); err != nil {
				return err
			}
		}
		rows, err := tx.Run.Query().Where(run.ConversationIDEQ(chat.ID), run.CheckpointNotNil()).
			Select(run.FieldCheckpoint).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			var state checkpoint
			if json.Unmarshal(row.Checkpoint, &state) != nil {
				continue
			}
			transcript := slices.Concat(state.History, state.Staged)
			for _, result := range state.Results {
				transcript = append(transcript, result)
			}
			if err := m.captureSpeechResults(ctx, tx, chat, transcript); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *legacyFileMigration) captureSpeechResults(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, transcript []model.Message) error {
	calls := make(map[string]bool)
	for _, item := range transcript {
		for _, part := range item.Content {
			if call, ok := model.AsMessagePart[model.ToolCallPart](part); ok {
				calls[call.ToolCallID] = call.ToolName == "speech_generate"
			}
			if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok && calls[result.ToolCallID] {
				if text, ok := result.Output.(model.ToolResultOutputContentText); ok {
					if err := m.captureSpeech(ctx, tx, chat, text.Text); err != nil {
						return err
					}
				}
				delete(calls, result.ToolCallID)
			}
		}
	}
	return nil
}

func (m *legacyFileMigration) migrateMessages(ctx context.Context, tx *ent.Tx) error {
	query := tx.Message.Query().Where(message.HasConversationWith(conversation.AccountIDEQ(m.account))).Order(message.ByID()).Limit(200)
	var after int64
	for {
		rows, err := query.Clone().Where(message.IDGT(after)).All(ctx)
		if err != nil || len(rows) == 0 {
			return err
		}
		for _, row := range rows {
			after = row.ID
			if err := m.migrateMessage(ctx, tx, row); err != nil {
				return err
			}
		}
	}
}

func (m *legacyFileMigration) migrateMessage(ctx context.Context, tx *ent.Tx, row *ent.Message) error {
	chat := m.chats[row.ConversationID]
	var inherited []MessageAttachment
	var pending string
	if row.ID <= chat.BranchAfterMessageSequence {
		pending = inheritedAttachmentKey
		original := strings.TrimPrefix(row.Key, chat.ID+":")
		inherited = m.messages[original]
	}
	date := time.UnixMilli(row.CreatedAt)
	if row.Role == "attachment" {
		var item attachment
		if err := json.Unmarshal([]byte(row.Body), &item); err != nil || item.Path == "" {
			return nil
		}
		var source string
		if len(inherited) != 0 {
			source = inherited[0].Path
		}
		name, err := m.storeFile(ctx, tx, chat, item.Path, item.Name, row.Key, 0, date, pending, source)
		if err != nil {
			return err
		}
		m.messages[row.Key] = []MessageAttachment{{Path: name, Name: item.Name}}
		if item.Path == name {
			return nil
		}
		item.Path = name
		encoded, err := json.Marshal(item)
		if err != nil {
			return err
		}
		return tx.Message.UpdateOneID(row.ID).SetBody(string(encoded)).Exec(ctx)
	}
	var list []MessageAttachment
	if err := json.Unmarshal(row.Attachments, &list); err != nil || len(list) == 0 {
		return nil
	}
	if pending == "" {
		queued, err := tx.Submission.Query().Where(submission.KeyEQ(row.Key)).Exist(ctx)
		if err != nil {
			return err
		}
		if queued {
			pending = row.Key
		}
	}
	modified, err := m.migrateFileList(ctx, tx, chat, row.Key, pending, date, list, inherited)
	if err != nil {
		return err
	}
	m.messages[row.Key] = list
	if !modified {
		return nil
	}
	encoded, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return tx.Message.UpdateOneID(row.ID).SetAttachments(encoded).Exec(ctx)
}

func (m *legacyFileMigration) migrateFileList(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, key, pending string, date time.Time, files, inherited []MessageAttachment) (bool, error) {
	changed := false
	for index := range files {
		item := &files[index]
		var source string
		if index < len(inherited) {
			source = inherited[index].Path
		}
		name, err := m.storeFile(ctx, tx, chat, item.Path, item.Name, key, index, date, pending, source)
		if err != nil {
			return false, err
		}
		if item.Path != name {
			if item.SourcePath == "" {
				item.SourcePath = item.Path
			}
			item.Path = name
			changed = true
		}
	}
	return changed, nil
}

func (m *legacyFileMigration) migrateReferences(ctx context.Context, tx *ent.Tx, chats []*ent.Conversation) error {
	for _, chat := range chats {
		if err := m.migrateSubmissions(ctx, tx, chat); err != nil {
			return err
		}
		refs := m.files[chat.ID]
		if len(refs) == 0 {
			continue
		}
		if err := migrateSavedConversationFiles(ctx, tx, chat, refs); err != nil {
			return err
		}
		if err := m.migrateChannelFiles(ctx, tx, chat.ID, refs); err != nil {
			return err
		}
	}
	for _, chat := range chats {
		rows, err := tx.Message.Query().Where(message.ConversationIDEQ(chat.ID), message.RoleEQ("callback")).
			Select(message.FieldID, message.FieldCallback).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			var result DelegationEvent
			if json.Unmarshal([]byte(row.Callback), &result) != nil {
				continue
			}
			if raw := rewriteAttachmentJSON([]byte(row.Callback), m.files[result.ConversationID]); raw != nil {
				if err := tx.Message.UpdateOneID(row.ID).SetCallback(string(raw)).Exec(ctx); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (m *legacyFileMigration) migrateSubmissions(ctx context.Context, tx *ent.Tx, chat *ent.Conversation) error {
	query := tx.Submission.Query().Where(submission.ConversationIDEQ(chat.ID)).Order(submission.ByID()).Limit(200)
	var after int64
	for {
		rows, err := query.Clone().Where(submission.IDGT(after)).All(ctx)
		if err != nil || len(rows) == 0 {
			return err
		}
		for _, row := range rows {
			after = row.ID
			files, exists := m.messages[row.Key]
			if !exists {
				if json.Unmarshal(row.Attachments, &files) != nil || len(files) == 0 {
					continue
				}
				changed, err := m.migrateFileList(ctx, tx, chat, row.Key, row.Key, time.UnixMilli(row.CreatedAt), files, nil)
				if err != nil {
					return err
				}
				if !changed {
					continue
				}
			}
			raw, err := json.Marshal(files)
			if err != nil {
				return err
			}
			if !bytes.Equal(row.Attachments, raw) {
				if err := tx.Submission.UpdateOneID(row.ID).SetAttachments(raw).Exec(ctx); err != nil {
					return err
				}
			}
		}
	}
}

func (m *legacyFileMigration) migrateChannelFiles(ctx context.Context, tx *ent.Tx, chat string, refs map[string]string) error {
	turns, err := tx.Run.Query().Where(run.ConversationIDEQ(chat)).IDs(ctx)
	if err != nil {
		return err
	}
	for batch := range slices.Chunk(turns, 200) {
		rows, err := tx.ChannelDelivery.Query().Where(channeldelivery.TurnIDIn(batch...)).
			Select(channeldelivery.FieldID, channeldelivery.FieldMessageID, channeldelivery.FieldFiles).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			paths := refs
			if attachments, ok := m.messages[row.MessageID]; ok {
				paths = make(map[string]string, len(attachments))
				for _, item := range attachments {
					if item.SourcePath != "" {
						paths[item.SourcePath] = item.Path
					}
				}
			}
			if raw := rewriteAttachmentJSON(row.Files, paths); raw != nil {
				if err := tx.ChannelDelivery.UpdateOneID(row.ID).SetFiles(raw).Exec(ctx); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func migrateSavedConversationFiles(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, refs map[string]string) error {
	if raw := rewriteAttachmentJSON(chat.Seed, refs); raw != nil {
		if err := tx.Conversation.UpdateOneID(chat.ID).SetSeed(raw).Exec(ctx); err != nil {
			return err
		}
	}
	working, err := tx.AgentContext.Query().Where(agentcontext.ConversationIDEQ(chat.ID)).Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	if working != nil {
		if raw := rewriteAttachmentJSON(working.History, refs); raw != nil {
			if err := tx.AgentContext.UpdateOneID(working.ID).SetHistory(raw).Exec(ctx); err != nil {
				return err
			}
		}
	}
	rows, err := tx.Run.Query().Where(run.ConversationIDEQ(chat.ID), run.CheckpointNotNil()).Select(run.FieldID, run.FieldCheckpoint).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if raw := rewriteAttachmentJSON(row.Checkpoint, refs); raw != nil {
			if err := tx.Run.UpdateOneID(row.ID).SetCheckpoint(raw).Exec(ctx); err != nil {
				return err
			}
		}
	}
	return nil
}

// rewriteAttachmentJSON changes structured paths and the attachment lines we
// added to saved model input. It leaves user and assistant chat messages intact.
func rewriteAttachmentJSON(raw []byte, refs map[string]string) []byte {
	if len(raw) == 0 || len(refs) == 0 {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil || !rewriteAttachmentValue(value, refs) {
		return nil
	}
	encoded, _ := json.Marshal(value)
	return encoded
}

func rewriteAttachmentValue(value any, refs map[string]string) bool {
	changed := false
	switch value := value.(type) {
	case []any:
		for _, item := range value {
			changed = rewriteAttachmentValue(item, refs) || changed
		}
	case map[string]any:
		for key, item := range value {
			if text, ok := item.(string); ok {
				switch key {
				case "path", "from", "to", "cwd", "workdir", "text", "detail":
					if replacement := refs[text]; replacement != "" {
						value[key] = replacement
						changed = true
					} else if key == "text" {
						lines := strings.Split(text, "\n")
						for index, line := range lines {
							name, attachment := strings.CutPrefix(line, "Attachment: ")
							if replacement := refs[name]; attachment && replacement != "" {
								lines[index] = "Attachment: " + replacement
								value[key] = strings.Join(lines, "\n")
								changed = true
							}
						}
					}
				case "input":
					if replacement := rewriteAttachmentJSON([]byte(text), refs); replacement != nil {
						value[key] = string(replacement)
						changed = true
					}
				}
			} else {
				changed = rewriteAttachmentValue(item, refs) || changed
			}
		}
	}
	return changed
}
