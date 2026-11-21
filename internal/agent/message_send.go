package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"

	"clara-cloud/ent"
	"clara-cloud/ent/channelbinding"
	"clara-cloud/ent/channeldelivery"
	"clara-cloud/ent/channelinput"
	"clara-cloud/ent/claramessagereactioncall"
	"clara-cloud/ent/message"
	"clara-cloud/ent/predicate"
	"clara-cloud/ent/residentagent"
	runrow "clara-cloud/ent/run"
	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/db/entstore"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
	entsql "entgo.io/ent/dialect/sql"
)

var (
	messageSendDescription = prompts.MustRender("message-send-tool", nil)
	channelListDescription = prompts.MustRender("channel-list-tool", nil)
)

type SendOutput struct {
	Channel     string   `json:"channel"`
	Text        string   `json:"text"`
	Attachments []string `json:"attachments,omitempty"`
	ReplyTo     string   `json:"reply_to,omitempty"`
}

type SentMessage struct {
	ID     string `json:"message_id"`
	Status string `json:"status"`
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
		if err := json.Unmarshal([]byte(call.Input), &in); err != nil {
			return tool.ErrorResult("消息参数无效"), nil
		}
		for i, name := range in.Attachments {
			target, err := agentfs.ResolveWorkspace(name, cwd(), "")
			if err != nil || target.Scheme != "local" || name == "" {
				return tool.ErrorResult("附件必须是本地资料路径"), nil
			}
			in.Attachments[i] = target.String()
		}
		result, err := r.SendOutput(ctx, j.account, j.conversation, j.turn, call.ID, in)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		return resultJSON(result)
	}}
}

type outputAttachment struct {
	scope blob.Scope
	path  string
}

func outputSource(name string) (outputAttachment, error) {
	target, err := agentfs.ResolveWorkspace(name, agentfs.DefaultCwd, "")
	if err != nil || target.Scheme != "local" || name == "" {
		return outputAttachment{}, ErrInvalid
	}
	if blob.IsConversationFilePath(target.Path) {
		return outputAttachment{blob.ConversationFiles, target.Path}, nil
	}
	workspace := agentfs.Namespace{WorkspaceOptions: agentfs.WorkspaceOptions{ResidentInstructions: true}}
	scope, location, ok := workspace.AccountPath(target.Path)
	if !ok || location == "/" {
		return outputAttachment{}, ErrInvalid
	}
	return outputAttachment{scope, location}, nil
}

func (source outputAttachment) key() string {
	return string(source.scope) + ":" + source.path
}

func matchingOutputAttachments(key string, raw []byte, files []MessageAttachment, sources []outputAttachment) bool {
	var saved []struct {
		MessageAttachment
		LegacyPath string `json:"legacy_path"`
	}
	if err := json.Unmarshal(raw, &saved); err != nil || len(saved) != len(files) {
		return false
	}
	for i, previous := range saved {
		if previous.MessageAttachment == files[i] || previous.Path == files[i].Path && previous.SourcePath == "" ||
			sources[i].scope == blob.Space && previous.SourcePath == sources[i].path ||
			previous.Path == files[i].Path && matchesFormerSnapshot(key, i, sources[i], previous.SourcePath) {
			continue
		}
		legacy, err := outputSource(previous.LegacyPath)
		if err != nil || legacy != sources[i] {
			return false
		}
	}
	return true
}

func matchesFormerSnapshot(key string, index int, source outputAttachment, oldPath string) bool {
	if source.scope == blob.Space || source.scope == blob.ConversationFiles || oldPath == "" {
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
	result := SentMessage{ID: run + ":send:" + call}
	if call == "" || in.Channel == "" || len(in.Text) > 65536 || len(in.Attachments) > 10 || strings.TrimSpace(in.Text) == "" && len(in.Attachments) == 0 {
		return result, ErrInvalid
	}
	s := r.service
	files := make([]MessageAttachment, 0, len(in.Attachments))
	sources := make([]outputAttachment, 0, len(in.Attachments))
	for i, name := range in.Attachments {
		source, err := outputSource(name)
		if err != nil {
			return result, err
		}
		filename := path.Base(source.path)
		location := conversationAttachmentPath(result.ID, i, filename)
		if source.scope == blob.ConversationFiles {
			location = source.path
		}
		files = append(files, MessageAttachment{Path: location, Name: filename, SourcePath: source.key()})
		sources = append(sources, source)
	}
	raw, err := json.Marshal(files)
	if err != nil {
		return result, err
	}
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		if err := r.lockResidentEffect(ctx, tx, account, owner, run); err != nil {
			return err
		}
		saved, err := tx.Message.Query().Where(message.KeyEQ(result.ID)).Only(ctx)
		if err == nil {
			if saved.Body != in.Text || saved.ChannelID != in.Channel || saved.ReplyTo != in.ReplyTo ||
				!matchingOutputAttachments(result.ID, saved.Attachments, files, sources) {
				return ErrInvalid
			}
			result.Status = saved.DeliveryState
			return nil
		}
		if !ent.IsNotFound(err) {
			return err
		}
		chat, err := tx.Conversation.Get(ctx, owner)
		if err != nil {
			return err
		}
		for i, attachment := range files {
			source := sources[i]
			if err := s.Blobs.AttachConversationFile(ctx, tx, account, owner, chat.Title, source.path, attachment.Path, source.scope); err != nil {
				return err
			}
		}
		label, replyKey := "Web", ""
		result.Status = "delivered"
		var binding *ent.ChannelBinding
		if in.Channel != "web" {
			binding, err = tx.ChannelBinding.Query().Where(channelbinding.IDEQ(in.Channel),
				channelbinding.AccountIDEQ(account), channelbinding.EnabledEQ(true)).Only(ctx)
			if err != nil {
				return err
			}
			label = channelBindingLabel(binding)
			replyKey, err = channelReplyKey(ctx, tx, binding.ID, owner, in.ReplyTo)
			if err != nil && (!ent.IsNotFound(err) || in.ReplyTo != "" || binding.Platform != channelbinding.PlatformTelegram) {
				return errors.New("该渠道没有可用的回复上下文")
			}
			result.Status = "pending"
		} else if in.ReplyTo != "" {
			if _, err := tx.Message.Query().Where(message.KeyEQ(in.ReplyTo), message.ConversationIDEQ(owner),
				message.ChannelIDEQ("web")).OnlyID(ctx); err != nil {
				return err
			}
		}
		if err := tx.Message.Create().SetKey(result.ID).SetConversationID(owner).SetTurnID(run).
			SetRole("assistant").SetBody(in.Text).SetReplyTo(in.ReplyTo).SetAttachments(raw).
			SetCreatedAt(now()).SetChannelID(in.Channel).SetChannelLabel(label).SetDeliveryState(result.Status).Exec(ctx); err != nil {
			return err
		}
		if binding != nil {
			latest, err := tx.ChannelDelivery.Query().Where(channeldelivery.BindingIDEQ(binding.ID)).
				Order(channeldelivery.BySequence(entsql.OrderDesc())).First(ctx)
			if err != nil && !ent.IsNotFound(err) {
				return err
			}
			next := int64(1)
			if latest != nil {
				next = latest.Sequence + 1
			}
			if err := tx.ChannelDelivery.Create().SetID(result.ID).SetTurnID(run).SetMessageID(result.ID).
				SetBindingID(binding.ID).SetCredential(binding.Credential).SetBody(in.Text).
				SetReplyKey(replyKey).SetFiles(raw).SetSequence(next).Exec(ctx); err != nil {
				return err
			}
		}
		_, err = s.DB.AppendTimeline(ctx, tx, entstore.TimelineEvent{
			ConversationID: owner, TurnID: run, Kind: "message", Body: result.ID, CreatedAt: now(),
		})
		if err == nil && binding == nil {
			s.DB.NotifyAccountActivityAfterCommit(tx, account)
		}
		return err
	})
	return result, err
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

func channelReplyKey(ctx context.Context, tx *ent.Tx, binding, owner, reply string) (string, error) {
	matches := []predicate.Message{message.ConversationIDEQ(owner)}
	if reply != "" {
		matches = append(matches, message.KeyEQ(reply))
	}
	row, err := tx.ChannelInput.Query().Where(channelinput.BindingIDEQ(binding), channelinput.HasMessageWith(matches...)).
		Order(channelinput.ByMessageID(entsql.OrderDesc())).First(ctx)
	if err != nil {
		return "", err
	}
	return row.ReplyKey, nil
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
			ID            string `json:"channel"`
			Label         string `json:"label"`
			ReplyRequired bool   `json:"reply_context_required"`
			CanSend       bool   `json:"can_send"`
			Attachments   bool   `json:"attachments"`
		}
		items := []channel{{ID: "web", Label: "Web", CanSend: true, Attachments: true}}
		err := r.service.DB.Read(ctx, func(tx *ent.Tx) error {
			bindings := tx.ChannelBinding.Query().Where(channelbinding.AccountIDEQ(account), channelbinding.EnabledEQ(true))
			rows, err := bindings.Clone().Order(ent.Asc(channelbinding.FieldPlatform, channelbinding.FieldID)).All(ctx)
			if err != nil {
				return err
			}
			withInputs, err := bindings.Where(channelbinding.HasChannelInputs()).IDs(ctx)
			if err != nil {
				return err
			}
			available := make(map[string]bool, len(withInputs))
			for _, id := range withInputs {
				available[id] = true
			}
			for _, row := range rows {
				telegram := row.Platform == channelbinding.PlatformTelegram
				items = append(items, channel{
					ID: row.ID, Label: channelBindingLabel(row), ReplyRequired: !telegram,
					CanSend: telegram || available[row.ID], Attachments: telegram || row.Platform == channelbinding.PlatformWechat,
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
			if !ok {
				continue
			}
			if call.ToolName == "request_user_input" {
				// Questions have no uncertain external side effect when stopped.
				delete(state.Effects, call.ToolCallID)
				continue
			}
			if _, exists := state.Results[call.ToolCallID]; exists {
				continue
			}
			var receipt any
			var err error
			switch call.ToolName {
			case "message_send":
				messageID := run + ":send:" + call.ToolCallID
				saved, lookupErr := reader.Message.Query().Where(message.KeyEQ(messageID), message.TurnIDEQ(run)).Only(ctx)
				err = lookupErr
				if err == nil {
					receipt = SentMessage{ID: messageID, Status: saved.DeliveryState}
				}
			case messageReactionTool:
				callResult, lookupErr := readMessageReactionCall(ctx, reader, run, call.ToolCallID)
				err = lookupErr
				if err == nil {
					receipt = messageReactionReceipt{MessageID: callResult.MessageID, Emoji: callResult.Emoji}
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
			if state.Results == nil {
				state.Results = map[string]model.Message{}
			}
			state.Results[call.ToolCallID] = model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ToolCallID: call.ToolCallID, Output: model.ToolResultOutputContentText{Text: string(raw)}}}}
		}
	}
	return nil
}
