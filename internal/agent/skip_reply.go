package agent

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"

	ent "clara/ent/cloud"
	"clara/ent/cloud/message"
	"clara/ent/cloud/residentagent"
	"clara/ent/cloud/residentevent"
	"clara/internal/agent/prompts"
	"clara/pkg/model"
	"clara/pkg/tool"
)

const skipReplyToolName = "skip_reply"

// A model can request separate immediate actions in the same tool round.
// Check those calls together before either delivery is authorized.
var immediateDelivery = regexp.MustCompile(`^\s*(?:return\s+)?(?:await\s+)?tools(?:\.(?:clara\.)?|\[["'])(message_send|skip_reply)(?:["']\])?\s*\(`)

func deliveryName(call model.ToolCallPart) string {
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

type skipReplyInput struct {
	MessageID string `json:"message_id" description:"The exact #ID of the latest incoming chat message."`
}

func skipReplyTool() tool.Tool {
	return tool.Func(tool.Definition{
		Name: skipReplyToolName, OutputSchema: tool.TextSchema(),
		Description: prompts.MustRender("skip-reply-tool", nil),
		Effects:     []tool.Effect{tool.EffectRead},
	}, func(context.Context, skipReplyInput) (tool.Result, error) {
		result := tool.TextResult("Skipped replying.")
		result.StopTurn = true
		return result, nil
	})
}

func (r *ResidentRuntime) latestReplyInput(ctx context.Context, j job) (*ent.Message, error) {
	client := r.service.DB.Client
	keys, err := client.ResidentEvent.Query().Where(residentevent.RunIDEQ(j.turn), residentevent.DeliveredEQ(true),
		residentevent.KindIn("user", "channel"), residentevent.MessageIDNEQ(""),
		residentevent.HasAgentWith(residentagent.ConversationIDEQ(j.conversation))).
		Order(ent.Desc(residentevent.FieldID)).Select(residentevent.FieldMessageID).Strings(ctx)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		row, err := replyMessage(ctx, client, j.conversation, key)
		if !ent.IsNotFound(err) {
			return row, err
		}
	}
	return nil, nil
}

var acceptedReplyStates = []string{"delivered", "confirmed", "pending", "sending", "interrupted"}

func acceptedReplyStatus(status string) bool {
	return slices.Contains(acceptedReplyStates, status)
}

func (r *ResidentRuntime) replyAccepted(ctx context.Context, j job, state *checkpoint, input *ent.Message) (bool, error) {
	if input == nil {
		return false, nil
	}
	if state.ReplyAcceptedFor != nil {
		return *state.ReplyAcceptedFor == input.ID, nil
	}
	// Older checkpoints lack the input observed by the sending step.
	return r.service.DB.Message.Query().Where(message.ConversationIDEQ(j.conversation), message.IDGT(input.ID),
		message.TurnIDEQ(j.turn), message.RoleEQ("assistant"), message.DeliveryStateIn(acceptedReplyStates...)).Exist(ctx)
}

func (state *checkpoint) recordAcceptedReply(result model.ToolResultPart) {
	if state.StagedReplyInputID == 0 || result.ProviderExecuted {
		return
	}
	output, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](result.Output)
	if !ok {
		return
	}
	var receipt SentMessage
	if json.Unmarshal([]byte(output.Text), &receipt) == nil && acceptedReplyStatus(receipt.Status) {
		state.ReplyAcceptedFor = new(state.StagedReplyInputID)
	}
}
