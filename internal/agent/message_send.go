package agent

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"

	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/db"
	"clara-cloud/internal/db/query"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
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
	scope, location, ok := agentfs.AccountPath("", target.Path)
	if !ok || location == "/" {
		return outputAttachment{}, ErrInvalid
	}
	return outputAttachment{scope, location}, nil
}

func matchingOutputAttachments(raw []byte, files []MessageAttachment, sources []outputAttachment) bool {
	var saved []struct {
		MessageAttachment
		LegacyPath string `json:"legacy_path"`
	}
	if err := json.Unmarshal(raw, &saved); err != nil || len(saved) != len(files) {
		return false
	}
	for i, previous := range saved {
		if previous.MessageAttachment == files[i] {
			continue
		}
		legacy, err := outputSource(previous.LegacyPath)
		if err != nil || legacy != sources[i] {
			return false
		}
	}
	return true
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
		location := source.path
		if source.scope != blob.Space {
			key := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d\x00%s\x00%s", result.ID, i, source.scope, source.path))
			location = fmt.Sprintf("/.agents/outputs/%x/%s", key, path.Base(source.path))
		}
		files = append(files, MessageAttachment{Path: location, Name: path.Base(source.path)})
		sources = append(sources, source)
	}
	raw, err := json.Marshal(files)
	if err != nil {
		return result, err
	}
	write := s.DB.Transaction
	if len(files) > 0 {
		write = func(ctx context.Context, f func(*sql.Tx) error) error {
			return s.DB.Atomic(ctx, []db.Module{db.Files}, f)
		}
	}
	err = write(ctx, func(tx *sql.Tx) error {
		if _, err := query.New(tx).AgentResidentRunAuthorized(ctx, query.AgentResidentRunAuthorizedParams{RunID: run, AgentID: owner, AccountID: account}); err != nil {
			return err
		}
		var previous, channel, reply string
		var attachments []byte
		saved, err := query.New(tx).AgentSentMessage(ctx, result.ID)
		if err == nil {
			previous, channel, reply, attachments, result.Status = saved.Body, saved.ChannelID, saved.ReplyTo, []byte(saved.Attachments), saved.DeliveryState
		}
		if err == nil {
			if previous != in.Text || channel != in.Channel || reply != in.ReplyTo || !matchingOutputAttachments(attachments, files, sources) {
				return ErrInvalid
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		for i, file := range files {
			source := sources[i]
			if source.scope != blob.Space {
				if err := s.Blobs.SnapshotSpecial(ctx, tx, account, source.scope, source.path, file.Path); err != nil {
					return err
				}
				continue
			}
			digest, err := query.New(tx).AgentAttachmentDigest(ctx, query.AgentAttachmentDigestParams{AccountID: account, Path: file.Path})
			if err != nil {
				return err
			}
			if !digest.Valid {
				return ErrInvalid
			}
		}
		var credential []byte
		label, replyKey := "Web", ""
		result.Status = "delivered"
		if in.Channel != "web" {
			var platform string
			binding, err := query.New(tx).AgentSendBinding(ctx, query.AgentSendBindingParams{ID: in.Channel, AccountID: account})
			if err != nil {
				return err
			}
			platform, label, credential = binding.Platform, binding.Label, binding.Credential
			replyKey, err = query.New(tx).AgentChannelReplyKey(ctx, query.AgentChannelReplyKeyParams{
				BindingID: in.Channel, ConversationID: owner, ReplyTo: in.ReplyTo,
			})
			if err != nil && (!errors.Is(err, sql.ErrNoRows) || in.ReplyTo != "" || platform == "wechat" || platform == "wecom") {
				return errors.New("该渠道没有可用的回复上下文")
			}
			result.Status = "pending"
		} else if in.ReplyTo != "" {
			if _, err := query.New(tx).AgentWebReply(ctx, query.AgentWebReplyParams{ID: in.ReplyTo, ConversationID: owner}); err != nil {
				return err
			}
		}
		if err := query.New(tx).InsertAgentSentMessage(ctx, query.InsertAgentSentMessageParams{
			MessageID: result.ID, ConversationID: owner, RunID: run,
			Body: in.Text, ReplyTo: in.ReplyTo, Attachments: string(raw),
			CreatedAt: now(), ChannelID: in.Channel, ChannelLabel: label,
			DeliveryState: result.Status,
		}); err != nil {
			return err
		}
		if in.Channel != "web" {
			if err := query.New(tx).InsertAgentOutboxMessage(ctx, query.InsertAgentOutboxMessageParams{
				ID: result.ID, TurnID: run, MessageID: result.ID,
				BindingID: in.Channel, Credential: credential, Body: in.Text,
				ReplyKey: replyKey, Files: string(raw),
			}); err != nil {
				return err
			}
		}
		return insertEvent(ctx, tx, owner, run, "message", result.ID)
	})
	return result, err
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
		rows, err := r.service.DB.Q.AgentSendBindings(ctx, account)
		if err != nil {
			return tool.Result{}, err
		}
		for _, row := range rows {
			var c channel
			c.ID, c.Label, c.ReplyRequired, c.CanSend, c.Attachments = row.ID, row.Label, row.ReplyRequired != 0, row.CanSend != 0, row.Attachments != 0
			items = append(items, c)
		}
		return resultJSON(items)
	})
}

// Recover committed tool receipts when the process stopped before checkpointing their results.
func recoverDeliveries(ctx context.Context, reader query.DBTX, run string, state *checkpoint) error {
	if err := recoverDispatches(ctx, reader, run, state); err != nil {
		return err
	}
	q := query.New(reader)
	for _, message := range state.Staged {
		for _, part := range message.Content {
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
				status, lookupErr := q.AgentSentMessageStatus(ctx, query.AgentSentMessageStatusParams{ID: messageID, TurnID: run})
				receipt, err = SentMessage{ID: messageID, Status: status}, lookupErr
			case messageReactionTool:
				callResult, lookupErr := q.ClaraMessageReactionCall(ctx, query.ClaraMessageReactionCallParams{RunID: run, CallID: call.ToolCallID})
				receipt, err = messageReactionReceipt{MessageID: callResult.MessageID, Emoji: callResult.Emoji}, lookupErr
			default:
				continue
			}
			if errors.Is(err, sql.ErrNoRows) {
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
