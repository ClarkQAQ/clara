package history

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/message"
	"clara/ent/cloud/predicate"
)

// MessageFile returns the file owned by this message, if any.
func MessageFile(row *ent.Message) (*MessageAttachment, error) {
	if len(row.Attachment) == 0 {
		return nil, nil
	}
	var file MessageAttachment
	if err := json.Unmarshal(row.Attachment, &file); err != nil {
		return nil, err
	}
	file.LinkID = row.AttachmentLinkID
	return &file, nil
}

func CreateMessageBatch(ctx context.Context, tx *ent.Tx, root *ent.MessageCreate, text string, files []MessageAttachment) (*ent.Message, error) {
	firstChild := 0
	if len(files) != 0 && strings.TrimSpace(text) == "" {
		data, err := json.Marshal(files[0])
		if err != nil {
			return nil, err
		}
		root.SetAttachment(data)
		text = ""
		firstChild = 1
	}
	root.SetBody(text)
	anchor, err := root.Save(ctx)
	if err != nil || firstChild == len(files) {
		return anchor, err
	}
	source := anchor.ChannelSource
	if source != nil && source.QuotedText != "" {
		childSource := *source
		childSource.QuotedText = ""
		source = &childSource
	}
	for batch := range slices.Chunk(files[firstChild:], 100) {
		children := make([]*ent.MessageCreate, 0, len(batch))
		for index, file := range batch {
			data, err := json.Marshal(file)
			if err != nil {
				return nil, err
			}
			child := tx.Message.Create().SetKey(MessageAttachmentKey(anchor.Key, firstChild+index)).
				SetSendKey(anchor.Key).SetConversationID(anchor.ConversationID).SetTurnID(anchor.TurnID).
				SetRole(anchor.Role).SetBody("").SetAttachment(data).SetCreatedAt(anchor.CreatedAt).
				SetChannelID(anchor.ChannelID).SetChannelLabel(anchor.ChannelLabel).SetDeliveryState(anchor.DeliveryState).
				SetSourceAgentID(anchor.SourceAgentID).SetSourceName(anchor.SourceName)
			if source != nil {
				child.SetChannelSource(source)
			}
			children = append(children, child)
		}
		if err := tx.Message.CreateBulk(children...).Exec(ctx); err != nil {
			return nil, err
		}
		firstChild += len(batch)
	}
	return anchor, nil
}

func MessageBatchRows(key string) predicate.Message {
	return message.Or(message.KeyEQ(key), message.SendKeyEQ(key))
}

func MessageBatchKey(row *ent.Message) string {
	if row.SendKey != "" {
		return row.SendKey
	}
	return row.Key
}

func MessageBatchFiles(ctx context.Context, client *ent.Client, conversation string, anchors ...*ent.Message) (map[string][]MessageAttachment, error) {
	files := make(map[string][]MessageAttachment)
	keys := make([]string, 0, len(anchors))
	for _, row := range anchors {
		if row.SendKey != "" {
			continue
		}
		file, err := MessageFile(row)
		if err != nil {
			return nil, err
		}
		if file != nil {
			files[row.Key] = []MessageAttachment{*file}
		}
		keys = append(keys, row.Key)
	}
	if len(keys) == 0 {
		return files, nil
	}
	children, err := client.Message.Query().Where(message.ConversationIDEQ(conversation), message.SendKeyIn(keys...)).
		Select(message.FieldSendKey, message.FieldAttachment).Order(message.ByID()).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range children {
		file, err := MessageFile(row)
		if err != nil {
			return nil, err
		}
		if file != nil {
			files[row.SendKey] = append(files[row.SendKey], *file)
		}
	}
	return files, nil
}

func MessageBatchJSON(ctx context.Context, client *ent.Client, anchor *ent.Message) (json.RawMessage, error) {
	files, err := MessageBatchFiles(ctx, client, anchor.ConversationID, anchor)
	if err != nil {
		return nil, err
	}
	if len(files[anchor.Key]) == 0 {
		return json.RawMessage("[]"), nil
	}
	return json.Marshal(files[anchor.Key])
}

func MessageFilesSize(files []MessageAttachment) int {
	var size int
	for _, file := range files {
		size += len(file.Path) + len(file.Name) + len(file.SourcePath) + 40
	}
	return size
}

func ReplyMessageText(row *ent.Message) (string, error) {
	file, err := MessageFile(row)
	if err != nil {
		return "", err
	}
	if file != nil && (row.Role != "user" || row.ChannelID != "web" || row.SendKey != "" || row.Body == "") {
		return file.Name, nil
	}
	return VisibleMessageText(row), nil
}

// RestoreInputGroups uses the send root in memory. Older retries could move
// the input to a new run while leaving its attachments on the old run.
func RestoreInputGroups(ctx context.Context, tx *ent.Tx, conversation string, page []*ent.Message) error {
	roots := make(map[string]*ent.Message)
	missing := make(map[string]struct{})
	for _, row := range page {
		if row.SendKey == "" {
			roots[row.Key] = row
		} else if row.Role != "assistant" && roots[row.SendKey] == nil {
			missing[row.SendKey] = struct{}{}
		}
	}
	if len(missing) > 0 {
		rows, err := tx.Message.Query().Where(message.ConversationIDEQ(conversation), message.SendKeyEQ(""),
			message.KeyIn(slices.Collect(maps.Keys(missing))...)).
			Select(message.FieldKey, message.FieldTurnID, message.FieldDisplayGroupID).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			roots[row.Key] = row
		}
	}
	for _, row := range page {
		if root := roots[row.SendKey]; root != nil && row.Role != "assistant" {
			row.TurnID, row.DisplayGroupID = root.TurnID, root.DisplayGroupID
		}
	}
	return nil
}
