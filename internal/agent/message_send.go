package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

	"clara/internal/agent/prompts"
	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/internal/channel/wire"
	"clara/internal/db/ent"
	"clara/internal/db/ent/channelbinding"
	"clara/internal/db/ent/channeldelivery"
	"clara/internal/db/ent/channelinput"
	"clara/internal/db/ent/claramessagereactioncall"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/residentagent"
	runrow "clara/internal/db/ent/run"
	"clara/internal/db/ent/turninput"
	"clara/internal/db/entstore"
	"clara/pkg/model"
	"clara/pkg/tool"
	entsql "entgo.io/ent/dialect/sql"
)

var (
	messageSendDescription = prompts.MustRender("message-send-tool", nil)
	channelListDescription = prompts.MustRender("channel-list-tool", nil)
)

type SendOutput struct {
	Channel     string           `json:"channel"`
	Text        string           `json:"text,omitempty"`
	Attachments []SendAttachment `json:"attachments,omitempty"`
	ReplyTo     string           `json:"reply_to,omitempty" description:"Optional message ID such as #42 from the same channel. Set this to quote a specific message in the channel."`
}

type SendAttachment struct {
	Path string              `json:"path" description:"Local workspace file path."`
	Type wire.AttachmentType `json:"type" enum:"file,image,sticker,voice,audio,video" description:"Delivery format supported by the destination channel."`
}

func (a *SendAttachment) UnmarshalJSON(raw []byte) error {
	if len(raw) > 0 && raw[0] == '"' {
		var name string
		if err := json.Unmarshal(raw, &name); err != nil {
			return err
		}
		*a = SendAttachment{Path: name}
		return nil
	}
	type attachment SendAttachment
	var item attachment
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&item); err != nil {
		return err
	}
	if item.Path == "" || item.Type == "" {
		return ErrInvalid
	}
	*a = SendAttachment(item)
	return nil
}

type SentMessage struct {
	ID        string `json:"message_id"`
	Status    string `json:"status"`
	reference string
}

type callTool struct {
	tool.Tool
	invoke func(context.Context, model.ToolCall) (tool.Result, error)
}

func (t callTool) Run(ctx context.Context, call model.ToolCall) (tool.Result, error) {
	return t.invoke(ctx, call)
}

func (r *ResidentRuntime) sendTool(j job, cwd func() string) tool.Tool {
	base := tool.Func(tool.Definition{
		Name: "message_send", Description: messageSendDescription,
		Effects: []tool.Effect{tool.EffectInteraction},
	}, func(context.Context, SendOutput) (tool.Result, error) { return tool.Result{}, nil })
	return callTool{Tool: base, invoke: func(ctx context.Context, call model.ToolCall) (tool.Result, error) {
		var in SendOutput
		decoder := json.NewDecoder(strings.NewReader(call.Input))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&in); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
			return tool.ErrorResult("Invalid message parameters"), nil
		}
		for i, attachment := range in.Attachments {
			target, err := agentfs.ResolveWorkspace(attachment.Path, cwd(), "")
			if err != nil || target.Scheme != "local" || attachment.Path == "" {
				return tool.ErrorResult("Attachments must use local file paths"), nil
			}
			in.Attachments[i].Path = target.String()
		}
		result, err := r.sendOutput(ctx, j.account, j.conversation, j.turn, call.ID, in, true)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		nativeMedia := slices.ContainsFunc(in.Attachments, func(attachment SendAttachment) bool {
			return attachment.Type != "" && attachment.Type != wire.AttachmentFile
		})
		if await := r.service.AwaitChannelDelivery; await != nil && (in.ReplyTo != "" || nativeMedia) &&
			(result.Status == "pending" || result.Status == "sending") {
			if status := await(ctx, j.conversation, j.turn, result.ID); status != "" {
				result.Status = status
			}
		}
		result.ID = result.reference
		return resultJSON(result)
	}}
}

type outputAttachment struct {
	scope blob.Scope
	path  string
	share string
}

const (
	retiredSkillSource   blob.Scope = "skills"
	retiredStickerSource blob.Scope = "stickers"
)

func outputSource(name string) (outputAttachment, error) {
	target, err := agentfs.ResolveWorkspace(name, agentfs.DefaultCwd, "")
	if err != nil || target.Scheme != "local" || name == "" {
		return outputAttachment{}, ErrInvalid
	}
	if blob.IsConversationFilePath(target.Path) {
		return outputAttachment{scope: blob.ConversationFiles, path: target.Path}, nil
	}
	if share, relative, ok := agentfs.SharedPath(target.Path); ok && relative != "/" {
		return outputAttachment{scope: blob.StickerPacks, path: relative, share: share}, nil
	}
	// Retain the source identity for matching a send saved before these mounts were removed.
	if relative, ok := strings.CutPrefix(target.Path, "/mnt/skills/"); ok {
		return outputAttachment{scope: retiredSkillSource, path: "/" + relative}, nil
	}
	if relative, ok := strings.CutPrefix(target.Path, "/mnt/stickers/"); ok {
		return outputAttachment{scope: retiredStickerSource, path: "/" + relative}, nil
	}
	workspace := agentfs.Namespace{WorkspaceOptions: agentfs.WorkspaceOptions{ResidentInstructions: true}}
	scope, location, ok := workspace.AccountPath(target.Path)
	if !ok || location == "/" {
		return outputAttachment{}, ErrInvalid
	}
	return outputAttachment{scope: scope, path: location}, nil
}

func (source outputAttachment) key() string {
	if source.share != "" {
		return "shared_sticker:" + source.share + ":" + source.path
	}
	return string(source.scope) + ":" + source.path
}

func (s *Service) lockAttachmentAccounts(ctx context.Context, tx *ent.Tx, account string, shares []string) error {
	accounts := []string{account}
	if len(shares) != 0 {
		owners, err := s.Blobs.SharedStickerOwners(ctx, tx, shares)
		if err != nil {
			return err
		}
		accounts = append(accounts, owners...)
		// Opposite-direction sends lock the same account rows in the same order.
		slices.Sort(accounts)
	}
	for _, id := range slices.Compact(accounts) {
		if _, err := s.DB.LockAccount(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

func matchingOutputAttachments(key string, saved, files []MessageAttachment, sources []outputAttachment) bool {
	if len(saved) != len(files) {
		return false
	}
	for i, previous := range saved {
		if previous.SendType != files[i].SendType {
			return false
		}
		source := sources[i]
		if previous == files[i] || previous.Path == files[i].Path && previous.SourcePath == "" ||
			source.scope == blob.ConversationFiles && previous.Path == source.path &&
				(previous.SourcePath == "" || previous.SourcePath == source.key()) ||
			source.scope == blob.Space && previous.SourcePath == source.path ||
			previous.Path == files[i].Path && matchesFormerSnapshot(key, i, source, previous.SourcePath) {
			continue
		}
		legacy, err := outputSource(previous.LegacyPath)
		if err != nil || legacy != source {
			return false
		}
	}
	return true
}

func matchesFormerSnapshot(key string, index int, source outputAttachment, oldPath string) bool {
	if source.scope == blob.Space || source.scope == blob.ConversationFiles || source.share != "" || oldPath == "" {
		return false
	}
	scope := source.scope
	if scope == blob.ResidentInstructions {
		scope = blob.Instructions
	}
	digest := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d\x00%s\x00%s", key, index, scope, source.path))
	return path.Base(path.Dir(oldPath)) == fmt.Sprintf("%x", digest)
}

func (r *ResidentRuntime) SendOutput(ctx context.Context, account, owner, run, call string, in SendOutput) (SentMessage, error) {
	return r.sendOutput(ctx, account, owner, run, call, in, false)
}

func (r *ResidentRuntime) sendOutput(ctx context.Context, account, owner, run, call string, in SendOutput, modelRefs bool) (SentMessage, error) {
	messageID, legacyID := outputMessageKeys(run, call)
	result := SentMessage{ID: messageID}
	if len(in.Text) > 65536 {
		return result, ErrInvalid
	}
	if strings.TrimSpace(in.Text) == "" {
		in.Text = ""
	}
	if call == "" || in.Channel == "" || len(in.Attachments) > 10 || in.Text == "" && len(in.Attachments) == 0 {
		return result, ErrInvalid
	}
	s := r.service
	files := make([]MessageAttachment, 0, len(in.Attachments))
	sources := make([]outputAttachment, 0, len(in.Attachments))
	var shares []string
	for _, attachment := range in.Attachments {
		source, err := outputSource(attachment.Path)
		if err != nil {
			return result, err
		}
		filename := path.Base(source.path)
		files = append(files, MessageAttachment{Name: filename, SourcePath: source.key(), SendType: attachment.Type})
		sources = append(sources, source)
		if source.share != "" {
			shares = append(shares, source.share)
		}
	}
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if err := s.lockAttachmentAccounts(ctx, tx, account, shares); err != nil {
			return err
		}
		if err := r.lockResidentEffect(ctx, tx, account, owner, run); err != nil {
			return err
		}
		if modelRefs {
			if err := normalizeSendReferences(ctx, tx.Client(), account, owner, &in); err != nil {
				return err
			}
		}
		saved, err := tx.Message.Query().Where(message.KeyIn(messageID, legacyID), message.ConversationIDEQ(owner),
			message.TurnIDEQ(run)).Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		if saved != nil {
			result.ID = saved.Key
		}
		for i := range files {
			files[i].Path = conversationAttachmentPath(result.ID, i, files[i].Name)
		}
		if err == nil {
			attached, err := messageBatchFiles(ctx, tx.Client(), owner, saved)
			if err != nil {
				return err
			}
			if saved.Body != in.Text || saved.ChannelID != in.Channel || saved.ReplyTo != in.ReplyTo ||
				!matchingOutputAttachments(result.ID, attached[result.ID], files, sources) {
				return ErrInvalid
			}
			result.Status = saved.DeliveryState
			if modelRefs {
				result.reference = messageReference(saved)
			}
			return nil
		}
		for _, source := range sources {
			if source.scope == retiredSkillSource || source.scope == retiredStickerSource {
				return ErrInvalid
			}
		}
		platform := "web"
		var binding *ent.ChannelBinding
		if in.Channel != "web" {
			binding, err = tx.ChannelBinding.Query().Where(channelbinding.IDEQ(in.Channel),
				channelbinding.AccountIDEQ(account), channelbinding.EnabledEQ(true),
				channelbinding.PlatformIn(channelbinding.PlatformTelegram, channelbinding.PlatformWechat)).Only(ctx)
			if err != nil {
				return err
			}
			platform = string(binding.Platform)
		}
		types := wire.AttachmentTypes(platform)
		for _, file := range files {
			if file.SendType != "" && !slices.Contains(types, file.SendType) {
				return fmt.Errorf("%w: attachment type %q is unavailable on this channel", ErrInvalid, file.SendType)
			}
		}
		label, routeKey := "Web", ""
		var route *wire.DeliveryMetadata
		result.Status = "delivered"
		if binding != nil {
			label = channelBindingLabel(binding)
			routeKey, route, err = channelDeliveryRoute(ctx, tx, binding, owner, run, in.ReplyTo)
			if err != nil {
				return err
			}
			result.Status = "pending"
		} else if in.ReplyTo != "" {
			if _, err := tx.Message.Query().Where(message.KeyEQ(in.ReplyTo), message.ConversationIDEQ(owner),
				message.ChannelIDEQ("web")).OnlyID(ctx); err != nil {
				return err
			}
		}
		chat, err := tx.Conversation.Get(ctx, owner)
		if err != nil {
			return err
		}
		for i, attachment := range files {
			source := sources[i]
			if source.share != "" {
				if err := s.Blobs.AttachSharedSticker(ctx, tx, account, owner, chat.Title, source.share, source.path, attachment.Path, ""); err != nil {
					return err
				}
				continue
			}
			if source.scope == blob.ConversationFiles {
				j := job{account: account, conversation: owner}
				location, err := s.forwardConversationFile(ctx, tx, j, chat.Title, source.path, attachment.Path, "")
				if err != nil {
					return err
				}
				files[i].Path = location
				continue
			}
			if err := s.Blobs.AttachConversationFile(ctx, tx, account, owner, chat.Title, source.path, attachment.Path, source.scope); err != nil {
				return err
			}
		}
		create := tx.Message.Create().SetKey(result.ID).SetConversationID(owner).SetTurnID(run).
			SetRole("assistant").SetReplyTo(in.ReplyTo).
			SetCreatedAt(now()).SetChannelID(in.Channel).SetChannelLabel(label).SetDeliveryState(result.Status)
		output, err := createMessageBatch(ctx, tx, create, in.Text, files)
		if err != nil {
			return err
		}
		if modelRefs {
			result.reference = messageReference(output)
		}
		if binding != nil {
			if err := s.queueChannelOutput(ctx, tx, binding, output, routeKey, route, in.Text, files); err != nil {
				return err
			}
		}
		if _, err := s.DB.AppendTimeline(ctx, tx, entstore.TimelineEvent{
			ConversationID: owner, TurnID: run, Kind: "message", Body: result.ID, CreatedAt: now(),
		}); err != nil {
			return err
		}
		entstore.MarkChangeAfterCommit(ctx, tx)
		if binding == nil {
			s.DB.NotifyAccountActivityAfterCommit(tx, account)
		}
		return nil
	})
	return result, err
}

func (s *Service) queueChannelOutput(ctx context.Context, tx *ent.Tx, binding *ent.ChannelBinding, output *ent.Message, routeKey string, route *wire.DeliveryMetadata, text string, files []MessageAttachment) error {
	raw, err := json.Marshal(files)
	if err != nil {
		return err
	}
	latest, err := tx.ChannelDelivery.Query().Where(channeldelivery.BindingIDEQ(binding.ID)).
		Order(channeldelivery.BySequence(entsql.OrderDesc())).First(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	next := int64(1)
	if latest != nil {
		next = latest.Sequence + 1
	}
	if err := tx.ChannelDelivery.Create().SetID(output.Key).SetTurnID(output.TurnID).SetMessageID(output.Key).
		SetBindingID(binding.ID).SetCredential(binding.Credential).SetBody(text).
		SetReplyKey(routeKey).SetMetadata(route).SetFiles(raw).SetSequence(next).Exec(ctx); err != nil {
		return err
	}
	s.DB.NotifyChannelOutboxAfterCommit(tx, binding.ID)
	return nil
}

func (r *ResidentRuntime) lockResidentEffect(ctx context.Context, tx *ent.Tx, account, owner, run string) error {
	if _, err := lockOwnedConversation(ctx, r.service.DB, tx, account, owner); err != nil {
		return err
	}
	if _, err := tx.ResidentAgent.Query().Where(residentagent.ConversationIDEQ(owner), residentagent.AccountIDEQ(account)).OnlyID(ctx); err != nil {
		return err
	}
	_, err := tx.Run.Query().Where(runrow.IDEQ(run), runrow.ConversationIDEQ(owner),
		runrow.KindEQ(runrow.KindClara), runrow.StateEQ(runrow.StateRunning)).OnlyID(ctx)
	return err
}

func channelBindingLabel(binding *ent.ChannelBinding) string {
	return string(binding.Platform) + " · " + binding.Peer
}

func channelDeliveryRoute(ctx context.Context, tx *ent.Tx, binding *ent.ChannelBinding, owner, turn, reply string) (string, *wire.DeliveryMetadata, error) {
	inputs := tx.ChannelInput.Query().Where(channelinput.BindingIDEQ(binding.ID),
		channelinput.HasMessageWith(message.ConversationIDEQ(owner)))
	options := &wire.DeliveryMetadata{}
	var target *ent.ChannelInput
	if reply != "" {
		row, err := replyMessage(ctx, tx.Client(), owner, reply)
		if ent.IsNotFound(err) {
			return "", nil, errors.New("Reply target is unavailable on this channel")
		}
		if err != nil {
			return "", nil, err
		}
		target, err = inputs.Clone().Where(channelinput.HasMessageWith(message.KeyEQ(messageBatchKey(row)))).Only(ctx)
		if ent.IsNotFound(err) {
			return "", nil, errors.New("Reply target is unavailable on this channel")
		}
		if err != nil {
			return "", nil, err
		}
	}
	if binding.Platform == channelbinding.PlatformWechat {
		if target != nil {
			if target.Metadata == nil || target.Metadata.NativeMessageID == "" {
				return "", nil, errors.New("This WeChat message has no native message ID for quoting")
			}
			options.QuoteMessageID = target.Metadata.NativeMessageID
		}
		latest, err := inputs.Where(channelinput.ReplyKeyNEQ("")).Order(channelinput.ByMessageID(entsql.OrderDesc())).First(ctx)
		if ent.IsNotFound(err) {
			return "", nil, errors.New("This WeChat channel has no available delivery context")
		}
		if err != nil {
			return "", nil, err
		}
		return latest.ReplyKey, options, nil
	}
	if target != nil {
		if target.ReplyKey == "" {
			return "", nil, errors.New("This Telegram message has no native message ID for quoting")
		}
		setDeliveryTopic(options, target)
		return target.ReplyKey, options, nil
	}
	latest, err := inputs.Where(channelinput.HasMessageWith(message.HasTurnInputsWith(turninput.TurnIDEQ(turn),
		turninput.DeliveredEQ(true)))).Order(channelinput.ByMessageID(entsql.OrderDesc())).First(ctx)
	if ent.IsNotFound(err) {
		return "", options, nil
	}
	if err != nil {
		return "", nil, err
	}
	setDeliveryTopic(options, latest)
	return "", options, nil
}

func setDeliveryTopic(options *wire.DeliveryMetadata, input *ent.ChannelInput) {
	if input.Metadata == nil {
		options.TopicSourceKey = input.ReplyKey
		return
	}
	options.TopicID = input.Metadata.TopicID
}

func readMessageReactionCall(ctx context.Context, client *ent.Client, run, call string) (*ent.ClaraMessageReactionCall, error) {
	return client.ClaraMessageReactionCall.Query().Where(claramessagereactioncall.RunIDEQ(run),
		claramessagereactioncall.CallIDEQ(call)).Only(ctx)
}

func (r *ResidentRuntime) channelsTool(account string) tool.Tool {
	return tool.Func(tool.Definition{
		Name: "channel_list", Description: channelListDescription,
		Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, _ struct{}) (tool.Result, error) {
		type channel struct {
			ID                      string                `json:"channel"`
			Label                   string                `json:"label"`
			DeliveryContextRequired bool                  `json:"delivery_context_required"`
			CanSend                 bool                  `json:"can_send"`
			Attachments             bool                  `json:"attachments"`
			AttachmentTypes         []wire.AttachmentType `json:"attachment_types"`
		}
		items := []channel{{ID: "web", Label: "Web", CanSend: true, Attachments: true, AttachmentTypes: wire.AttachmentTypes("web")}}
		err := r.service.DB.Read(ctx, func(tx *ent.Tx) error {
			bindings := tx.ChannelBinding.Query().Where(channelbinding.AccountIDEQ(account), channelbinding.EnabledEQ(true),
				channelbinding.PlatformIn(channelbinding.PlatformTelegram, channelbinding.PlatformWechat))
			rows, err := bindings.Clone().Order(ent.Asc(channelbinding.FieldPlatform, channelbinding.FieldID)).All(ctx)
			if err != nil {
				return err
			}
			withInputs, err := bindings.Where(channelbinding.HasChannelInputsWith(channelinput.ReplyKeyNEQ(""))).IDs(ctx)
			if err != nil {
				return err
			}
			available := make(map[string]bool, len(withInputs))
			for _, id := range withInputs {
				available[id] = true
			}
			for _, row := range rows {
				telegram := row.Platform == channelbinding.PlatformTelegram
				types := wire.AttachmentTypes(string(row.Platform))
				items = append(items, channel{
					ID: modelChannelReference(row.ID), Label: channelBindingLabel(row), DeliveryContextRequired: !telegram,
					CanSend: telegram || available[row.ID], Attachments: len(types) > 0, AttachmentTypes: types,
				})
			}
			return nil
		})
		if err != nil {
			return tool.Result{}, err
		}
		return resultJSON(items)
	})
}

// Recover committed tool receipts when the process stopped before checkpointing their results.
func recoverDeliveries(ctx context.Context, reader *ent.Client, run string, state *checkpoint) error {
	if err := recoverDispatches(ctx, reader, run, state); err != nil {
		return err
	}
	for _, staged := range state.Staged {
		for _, part := range staged.Content {
			call, ok := model.AsMessagePart[model.ToolCallPart](part)
			if !ok || call.ProviderExecuted {
				continue
			}
			if call.ToolName == "request_user_input" {
				// Questions have no uncertain external side effect when stopped.
				delete(state.Effects, call.ToolCallID)
				continue
			}
			if state.savedToolResult(call.ToolCallID).Output != nil {
				continue
			}
			var receipt any
			var err error
			switch call.ToolName {
			case "message_send":
				short, legacy := outputMessageKeys(run, call.ToolCallID)
				saved, lookupErr := reader.Message.Query().Where(message.KeyIn(short, legacy), message.TurnIDEQ(run)).Only(ctx)
				err = lookupErr
				if err == nil {
					receipt = SentMessage{ID: messageReference(saved), Status: saved.DeliveryState}
				}
			case messageReactionTool:
				callResult, lookupErr := readMessageReactionCall(ctx, reader, run, call.ToolCallID)
				err = lookupErr
				if err == nil {
					refs, lookupErr := loadModelMessageReferences(ctx, reader.Message.Query(), []string{callResult.MessageID})
					if lookupErr != nil {
						return lookupErr
					}
					receipt = messageReactionReceipt{MessageID: refs.reference(callResult.MessageID), Emoji: callResult.Emoji}
				}
			default:
				continue
			}
			if ent.IsNotFound(err) {
				delete(state.Effects, call.ToolCallID)
				continue
			}
			if err != nil {
				return err
			}
			raw, err := json.Marshal(receipt)
			if err != nil {
				return err
			}
			state.saveToolResult(model.ToolResultPart{ToolCallID: call.ToolCallID, Output: model.ToolResultOutputContentText{Text: string(raw)}})
		}
	}
	return nil
}
