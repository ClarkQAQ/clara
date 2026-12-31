package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"reflect"
	"slices"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/channelbinding"
	"clara/ent/cloud/channeldelivery"
	"clara/ent/cloud/channelinput"
	"clara/ent/cloud/claramessagereactioncall"
	"clara/ent/cloud/message"
	"clara/ent/cloud/residentagent"
	runrow "clara/ent/cloud/run"
	"clara/ent/cloud/turninput"
	"clara/internal/selected/channels/cloud/wire"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	runevents "clara/internal/selected/chat/cloud/events"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/prompts"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	store "clara/internal/store/cloud"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/model/schema"
	"clara/pkg/tool"
	questiontool "clara/pkg/tool/question"
	entsql "entgo.io/ent/dialect/sql"
)

var (
	messageSendDescription = prompts.MustRender("message-send-tool", nil)
	channelListDescription = prompts.MustRender("channel-list-tool", nil)
)

type deliveryResponse struct {
	chatlog.SentMessage
	Types []wire.AttachmentType `json:"delivered_types,omitempty"`
}

// Read confirmed formats from the outbox. The original request stays on
// the message so a retried tool call still compares against the user's intent.
func DeliveryReceipt(ctx context.Context, client *ent.Client, id string, result chatlog.SentMessage) any {
	if result.Status != "delivered" {
		return result
	}
	delivery, err := client.ChannelDelivery.Query().Where(channeldelivery.IDEQ(id)).Select(channeldelivery.FieldFiles).Only(ctx)
	if err != nil {
		return result
	}
	var files []chatlog.MessageAttachment
	if json.Unmarshal(delivery.Files, &files) != nil || len(files) == 0 {
		return result
	}
	types := make([]wire.AttachmentType, len(files))
	for i, item := range files {
		types[i] = item.SendType
		if types[i] == "" {
			types[i] = wire.AttachmentFile
		}
	}
	return deliveryResponse{result, types}
}

var messageSendSchema = func() json.RawMessage {
	input := schema.ToMap(schema.Generate(reflect.TypeFor[chatlog.SendOutput]()))
	input["additionalProperties"] = false
	attachments := input["properties"].(map[string]any)["attachments"].(map[string]any)
	item := attachments["items"].(map[string]any)
	item["additionalProperties"] = false
	attachments["items"] = map[string]any{"anyOf": []any{item, map[string]any{"type": "string", "minLength": 1, "description": "Local path sent as a file."}}}
	raw, err := json.Marshal(input)
	if err != nil {
		panic(err)
	}
	return raw
}()

func (r *Service) SendTool(j turnstate.Job, cwd func() string) tool.Tool {
	return tool.FuncWithCall(tool.Definition{
		Name: "clara__message__send", InputSchema: messageSendSchema, OutputSchema: tool.ResultSchema[deliveryResponse](), Description: messageSendDescription,
		Effects: []tool.Effect{tool.EffectInteraction},
	}, func(ctx context.Context, in chatlog.SendOutput, call model.ToolCall) (tool.Result, error) {
		if strings.TrimSpace(in.Text) == "" && len(in.Attachments) == 0 {
			return tool.ErrorResult("Provide nonempty text or at least one attachment."), nil
		}
		if in.Purpose != "" && len(in.ReportIDs) == 0 {
			return tool.ErrorResult("purpose requires report_ids."), nil
		}
		for i, attachment := range in.Attachments {
			target, err := agentfs.ResolveWorkspace(attachment.Path, cwd(), "")
			if err != nil || target.Scheme != "local" || attachment.Path == "" {
				return tool.ErrorResult("Attachments must use local file paths"), nil
			}
			in.Attachments[i].Path = target.String()
		}
		result, err := r.sendOutput(ctx, j.Account, j.Conversation, j.Turn, core.ScriptRequestID(ctx, call.ID), in, true)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		nativeMedia := slices.ContainsFunc(in.Attachments, func(attachment chatlog.SendAttachment) bool {
			return attachment.Type != "" && attachment.Type != wire.AttachmentFile
		})
		if await := r.AwaitChannelDelivery; await != nil && (in.ReplyTo != "" || nativeMedia) &&
			(result.Status == "pending" || result.Status == "sending") {
			if status := await(ctx, j.Conversation, j.Turn, result.ID); status != "" {
				result.Status = status
			}
		}
		id := result.ID
		result.ID = result.Reference
		return tool.JSONResult(DeliveryReceipt(ctx, r.DB.Client, id, result))
	})
}

type outputAttachment struct {
	scope    blob.Scope
	path     string
	share    string
	revision string
}

// Inspect the image before acquiring the account write locks. The transaction
// rechecks the digest after resolving the live reference and its permissions.
func (s *Service) inspectSticker(ctx context.Context, account, owner string, source *outputAttachment, file *chatlog.MessageAttachment) error {
	var content blob.DownloadContent
	var err error
	switch {
	case source.share != "":
		content, err = s.Blobs.SharedDownloadMetadata(ctx, account, source.share, source.path)
	case blob.ChatFileID(source.path) != "":
		err = s.DB.Read(ctx, func(tx *ent.Tx) error {
			var err error
			content, err = s.Blobs.ChatFileContentTx(ctx, tx, account, owner, source.path)
			return err
		})
	case source.scope == blob.Space:
		content, err = s.Blobs.ChatWorkspace(owner).DownloadMetadata(ctx, account, source.path)
	case source.scope == blob.ChatOutputs(owner):
		content, err = s.Blobs.Scope(source.scope).DownloadMetadata(ctx, account, source.path)
	default:
		return host.ErrInvalid
	}
	if err != nil {
		return err
	}
	prefix, err := s.Blobs.ReadScanRange(ctx, content, 0, 512)
	if err != nil {
		return err
	}
	if blob.FileKind(prefix) != "image" {
		return fmt.Errorf("%w: sticker source must be an image", host.ErrInvalid)
	}
	file.MIME = http.DetectContentType(prefix)
	source.revision = content.Revision
	return nil
}

func outputSource(owner, name string) (outputAttachment, error) {
	target, err := agentfs.ResolveWorkspace(name, agentfs.DefaultCwd, "")
	if err != nil || target.Scheme != "local" || name == "" {
		return outputAttachment{}, host.ErrInvalid
	}
	if blob.ChatFileID(target.Path) != "" {
		return outputAttachment{scope: blob.Space, path: target.Path}, nil
	}
	if share, relative, ok := agentfs.SharedPath(target.Path); ok {
		return outputAttachment{scope: blob.Space, path: relative, share: share}, nil
	}
	workspace := agentfs.Namespace{WorkspaceOptions: agentfs.WorkspaceOptions{
		ResidentInstructions: true, ConversationFiles: &agentfs.ConversationFileAccess{ConversationID: owner},
	}}
	scope, location, ok := workspace.AccountPath(target.Path)
	if !ok || location == "/" {
		return outputAttachment{}, host.ErrInvalid
	}
	return outputAttachment{scope: scope, path: location}, nil
}

func (source outputAttachment) key() string {
	if source.share != "" {
		return "shared:" + source.share + ":" + source.path
	}
	return string(source.scope) + ":" + source.path
}

func (s *Service) lockAttachmentAccounts(ctx context.Context, tx *ent.Tx, account string, shares []string) error {
	accounts := []string{account}
	if len(shares) != 0 {
		owners, err := s.Blobs.SharedFileOwners(ctx, tx, shares)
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

func matchingOutputAttachments(saved, requested []chatlog.MessageAttachment) bool {
	return slices.EqualFunc(saved, requested, func(previous, input chatlog.MessageAttachment) bool {
		return previous.SourcePath == input.SourcePath && previous.SendType == input.SendType
	})
}

func (r *Service) SendOutput(ctx context.Context, account, owner, run, call string, in chatlog.SendOutput) (chatlog.SentMessage, error) {
	return r.sendOutput(ctx, account, owner, run, call, in, false)
}

func (r *Service) sendOutput(ctx context.Context, account, owner, run, call string, in chatlog.SendOutput, modelRefs bool) (chatlog.SentMessage, error) {
	messageID := chatlog.OutputMessageKey(run, call)
	result := chatlog.SentMessage{ID: messageID}
	if err := chatlog.CheckInputBytes(len(in.Text), r.Blobs.Limits().MessageBytes, "message"); err != nil {
		return result, err
	}
	if strings.TrimSpace(in.Text) == "" {
		in.Text = ""
	}
	if call == "" || in.Channel == "" || in.Text == "" && len(in.Attachments) == 0 {
		return result, host.ErrInvalid
	}
	s := r
	files := make([]chatlog.MessageAttachment, 0, len(in.Attachments))
	sources := make([]outputAttachment, 0, len(in.Attachments))
	var shares []string
	for _, attachment := range in.Attachments {
		source, err := outputSource(owner, attachment.Path)
		if err != nil {
			return result, err
		}
		filename := path.Base(source.path)
		files = append(files, chatlog.MessageAttachment{Name: filename, SourcePath: source.key(), SendType: attachment.Type})
		sources = append(sources, source)
		if source.share != "" {
			shares = append(shares, source.share)
		}
	}
	var inspectErr error
	for i := range files {
		if files[i].SendType == wire.AttachmentSticker {
			if inspectErr = s.inspectSticker(ctx, account, owner, &sources[i], &files[i]); inspectErr != nil {
				break
			}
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
			if err := chatlog.NormalizeSendReferences(ctx, tx.Client(), account, owner, &in); err != nil {
				return err
			}
		}
		saved, err := tx.Message.Query().Where(message.KeyEQ(messageID), message.ConversationIDEQ(owner),
			message.TurnIDEQ(run)).Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		if saved != nil {
			result.ID = saved.Key
		}

		if err == nil {
			attached, err := chatlog.MessageBatchFiles(ctx, tx.Client(), owner, saved)
			if err != nil {
				return err
			}
			if saved.Body != in.Text || saved.ChannelID != in.Channel || saved.ReplyTo != in.ReplyTo ||
				!matchingOutputAttachments(attached[result.ID], files) || !matchingReportReceipt(saved.DelegationReceipt, in) {
				return host.ErrInvalid
			}
			result.Status = saved.DeliveryState
			if modelRefs {
				result.Reference = chatlog.MessageReference(saved)
			}
			return nil
		}
		if err := linkReportDeliveries(ctx, tx, owner, messageID, in); err != nil {
			return err
		}
		// A previously published message remains replayable after source deletion.
		if inspectErr != nil {
			return inspectErr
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
				return fmt.Errorf("%w: attachment type %q is unavailable on this channel", host.ErrInvalid, file.SendType)
			}
		}
		label, routeKey := "Web", ""
		var route *wire.DeliveryMetadata
		result.Status = "delivered"
		if binding != nil {
			label = channelBindingLabel(binding)
			routeKey, route, err = ChannelDeliveryRoute(ctx, tx, binding, owner, run, in.ReplyTo)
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
		for i, source := range sources {
			location := source.path
			if source.share != "" {
				location, err = s.Blobs.SharedChatPath(ctx, tx, account, source.share, source.path)
				if err != nil {
					return err
				}
			}
			ref, err := s.Blobs.ReferenceChatFile(ctx, tx, chat, source.scope, location, "")
			if err != nil {
				return err
			}
			files[i].Path = ref.Path
			if source.scope == blob.ChatOutputs(owner) {
				files[i].Name = ref.Name
			}
			if files[i].SendType == wire.AttachmentSticker {
				if ref.Directory {
					return fmt.Errorf("%w: sticker source must be an image", host.ErrInvalid)
				}
				content, err := s.Blobs.ChatFileContentTx(ctx, tx, account, owner, ref.Path)
				if err != nil {
					return err
				}
				if content.Revision != source.revision {
					return blob.ErrVersionConflict
				}
				files[i].Name = ref.Name
			}
		}
		create := tx.Message.Create().SetKey(result.ID).SetConversationID(owner).SetTurnID(run).
			SetRole("assistant").SetReplyTo(in.ReplyTo).
			SetCreatedAt(host.Now()).SetChannelID(in.Channel).SetChannelLabel(label).SetDeliveryState(result.Status)
		if len(in.ReportIDs) > 0 {
			create.SetDelegationReceipt([]byte(host.PromptJSON(in.ReportReceipt())))
		}
		output, err := chatlog.CreateMessageBatch(ctx, tx, create, in.Text, files)
		if err != nil {
			return err
		}
		if modelRefs {
			result.Reference = chatlog.MessageReference(output)
		}
		if binding != nil {
			if err := s.queueChannelOutput(ctx, tx, binding, output, routeKey, route, in.Text, files); err != nil {
				return err
			}
		}
		if _, err := s.DB.AppendTimeline(ctx, tx, store.TimelineEvent{
			ConversationID: owner, TurnID: run, Kind: "message", Body: result.ID, CreatedAt: host.Now(),
		}); err != nil {
			return err
		}
		store.MarkChangeAfterCommit(ctx, tx)
		if binding == nil {
			s.DB.NotifyAccountActivityAfterCommit(tx, account)
		}
		return nil
	})
	return result, err
}

func (s *Service) queueChannelOutput(ctx context.Context, tx *ent.Tx, binding *ent.ChannelBinding, output *ent.Message, routeKey string, route *wire.DeliveryMetadata, text string, files []chatlog.MessageAttachment) error {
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
	return tx.ChannelDelivery.Create().SetID(output.Key).SetTurnID(output.TurnID).SetMessageID(output.Key).
		SetBindingID(binding.ID).SetCredential(binding.Credential).SetBody(text).
		SetReplyKey(routeKey).SetMetadata(route).SetFiles(raw).SetSequence(next).Exec(ctx)
}

func (r *Service) lockResidentEffect(ctx context.Context, tx *ent.Tx, account, owner, run string) error {
	if _, err := runevents.LockOwnedConversation(ctx, r.DB, tx, account, owner); err != nil {
		return err
	}
	if err := host.RequirePersonalAgent(ctx, tx.Client(), account); err != nil {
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

func ChannelDeliveryRoute(ctx context.Context, tx *ent.Tx, binding *ent.ChannelBinding, owner, turn, reply string) (string, *wire.DeliveryMetadata, error) {
	unavailable := func(reason string) (string, *wire.DeliveryMetadata, error) {
		return "", nil, errors.New(reason)
	}
	inputs := tx.ChannelInput.Query().Where(channelinput.BindingIDEQ(binding.ID),
		channelinput.HasMessageWith(message.ConversationIDEQ(owner)))
	options := &wire.DeliveryMetadata{}
	var target *ent.ChannelInput
	if reply != "" {
		row, err := chatlog.ReplyMessage(ctx, tx.Client(), owner, reply)
		if err == nil {
			target, err = inputs.Clone().Where(channelinput.HasMessageWith(message.KeyEQ(chatlog.MessageBatchKey(row)))).Only(ctx)
		}
		if ent.IsNotFound(err) {
			return unavailable("Reply target is unavailable on this channel")
		}
		if err != nil {
			return "", nil, err
		}
	}
	if binding.Platform == channelbinding.PlatformWechat {
		if target != nil {
			if target.Metadata == nil || target.Metadata.NativeMessageID == "" {
				return unavailable("This WeChat message has no native message ID for quoting")
			}
			options.QuoteMessageID = target.Metadata.NativeMessageID
		}
		latest, err := inputs.Where(channelinput.ReplyKeyNEQ("")).Order(channelinput.ByMessageID(entsql.OrderDesc())).First(ctx)
		if ent.IsNotFound(err) {
			return unavailable("This WeChat channel has no available delivery context")
		}
		if err != nil {
			return "", nil, err
		}
		return latest.ReplyKey, options, nil
	}
	if target != nil {
		if target.ReplyKey == "" {
			return unavailable("This Telegram message has no native message ID for quoting")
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

func ReadMessageReactionCall(ctx context.Context, client *ent.Client, run, call string) (*ent.ClaraMessageReactionCall, error) {
	return client.ClaraMessageReactionCall.Query().Where(claramessagereactioncall.RunIDEQ(run),
		claramessagereactioncall.CallIDEQ(call)).Only(ctx)
}

func (r *Service) ChannelsTool(account string) tool.Tool {
	type channel struct {
		ID                      string                `json:"channel"`
		Label                   string                `json:"label"`
		DeliveryContextRequired bool                  `json:"delivery_context_required"`
		CanSend                 bool                  `json:"can_send"`
		Attachments             bool                  `json:"attachments"`
		AttachmentTypes         []wire.AttachmentType `json:"attachment_types"`
	}
	return tool.Func(tool.Definition{
		Name: "clara__channel__list", OutputSchema: tool.ResultSchema[[]channel](), Description: channelListDescription,
		Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, _ struct{}) (tool.Result, error) {
		items := []channel{{ID: "web", Label: "Web", CanSend: true, Attachments: true, AttachmentTypes: wire.AttachmentTypes("web")}}
		err := r.DB.Read(ctx, func(tx *ent.Tx) error {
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
					ID: chatlog.ModelChannelReference(row.ID), Label: channelBindingLabel(row), DeliveryContextRequired: !telegram,
					CanSend: telegram || available[row.ID], Attachments: len(types) > 0, AttachmentTypes: types,
				})
			}
			return nil
		})
		if err != nil {
			return tool.Result{}, err
		}
		return tool.JSONResult(items)
	})
}

// Recover committed tool receipts when the process stopped before checkpointing their results.
func RecoverDeliveries(ctx context.Context, reader *ent.Client, run string, state *checkpoint.State) error {
	if err := chats.RecoverDispatches(ctx, reader, run, state); err != nil {
		return err
	}
	for _, staged := range state.Staged {
		for _, part := range staged.Content {
			call, ok := model.AsMessagePart[model.ToolCallPart](part)
			if !ok || call.ProviderExecuted {
				continue
			}
			if questiontool.IsTool(call.ToolName) {
				// Questions have no uncertain external side effect when stopped.
				delete(state.Effects, call.ToolCallID)
				continue
			}
			if state.SavedToolResult(call.ToolCallID).Output != nil {
				continue
			}
			var receipt any
			var err error
			switch call.ToolName {
			case "clara__message__send":
				key := chatlog.OutputMessageKey(run, call.ToolCallID)
				saved, lookupErr := reader.Message.Query().Where(message.KeyEQ(key), message.TurnIDEQ(run)).Only(ctx)
				err = lookupErr
				if err == nil {
					receipt = DeliveryReceipt(ctx, reader, saved.Key, chatlog.SentMessage{ID: chatlog.MessageReference(saved), Status: saved.DeliveryState})
				}
			case MessageReactionTool:
				callResult, lookupErr := ReadMessageReactionCall(ctx, reader, run, call.ToolCallID)
				err = lookupErr
				if err == nil {
					refs, lookupErr := chatlog.LoadModelMessageReferences(ctx, reader.Message.Query(), []string{callResult.MessageID})
					if lookupErr != nil {
						return lookupErr
					}
					receipt = MessageReactionReceipt{MessageID: refs.Reference(callResult.MessageID), Emoji: callResult.Emoji}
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
			state.SaveToolResult(model.ToolResultPart{ToolCallID: call.ToolCallID, Output: model.ToolResultOutputContentText{Text: string(raw)}})
		}
	}
	return nil
}
