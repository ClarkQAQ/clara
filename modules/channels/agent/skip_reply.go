package messaging

import (
	"context"
	"encoding/json"
	"regexp"

	ent "clara/ent/cloud"
	"clara/ent/cloud/message"
	"clara/ent/cloud/residentagent"
	"clara/ent/cloud/residentevent"
	msgcontract "clara/internal/selected/channels/agent/contract"
	"clara/internal/selected/chat/cloud/checkpoint"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/prompts"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/model"
	"clara/pkg/tool"
)

// A model can request separate immediate actions in the same tool round.
// Check those calls together before either delivery is authorized.
var immediateDelivery = regexp.MustCompile(`^\s*(?:return\s+)?(?:await\s+)?tools(?:\.(?:clara\.)?|\[["'])(clara__message__send|clara__message__skip_reply)(?:["']\])?\s*\(`)

func DeliveryName(call model.ToolCallPart) string {
	if call.ToolName != "codemode" {
		return call.ToolName
	}
	var input struct{ Code string }
	if json.Unmarshal([]byte(call.Input), &input) == nil {
		if found := immediateDelivery.FindStringSubmatch(input.Code); found != nil {
			return found[1]
		}
	}
	return ""
}

type SkipReplyInput struct {
	MessageID string `json:"message_id" description:"The exact #ID of the latest incoming chat message."`
}

func SkipReplyTool() tool.Tool {
	return tool.Func(tool.Definition{
		Name: msgcontract.SkipReplyToolName, OutputSchema: tool.TextSchema(),
		Description: prompts.MustRender("skip-reply-tool", nil),
		Effects:     []tool.Effect{tool.EffectRead},
	}, func(context.Context, SkipReplyInput) (tool.Result, error) {
		result := tool.TextResult("Skipped replying.")
		result.StopTurn = true
		return result, nil
	})
}

func (r *Service) LatestReplyInput(ctx context.Context, j turnstate.Job) (*ent.Message, error) {
	client := r.DB.Client
	keys, err := client.ResidentEvent.Query().Where(residentevent.RunIDEQ(j.Turn), residentevent.DeliveredEQ(true),
		residentevent.KindIn("user", "channel"), residentevent.MessageIDNEQ(""),
		residentevent.HasAgentWith(residentagent.ConversationIDEQ(j.Conversation))).
		Order(ent.Desc(residentevent.FieldID)).Select(residentevent.FieldMessageID).Strings(ctx)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		row, err := chatlog.ReplyMessage(ctx, client, j.Conversation, key)
		if !ent.IsNotFound(err) {
			return row, err
		}
	}
	return nil, nil
}

func (r *Service) ReplyAccepted(ctx context.Context, j turnstate.Job, state *checkpoint.State, input *ent.Message) (bool, error) {
	if input == nil {
		return false, nil
	}
	if state.ReplyAcceptedFor != nil {
		return *state.ReplyAcceptedFor == input.ID, nil
	}
	// Older checkpoints lack the input observed by the sending step.
	return r.DB.Message.Query().Where(message.ConversationIDEQ(j.Conversation), message.IDGT(input.ID),
		message.TurnIDEQ(j.Turn), message.RoleEQ("assistant"), message.DeliveryStateIn(checkpoint.AcceptedReplyStates...)).Exist(ctx)
}
