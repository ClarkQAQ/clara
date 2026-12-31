package messaging

import (
	automations "clara/internal/selected/automation/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/tool"
)

func (r *Service) MessagingTools(j turnstate.Job, cwd func() string) []tool.Tool {
	mailbox := Tools(r.DB.Client, j.Account, j.Conversation, automations.AutomationMessagePageSize, References{
		Message: chatlog.MessageReference, Match: chatlog.MessageReferenceFilter, Channel: chatlog.ModelChannelReference, Attachments: chatlog.MessageBatchJSON,
	})
	return append(mailbox,
		r.SendTool(j, cwd), r.ReactionTool(j), r.ChannelsTool(j.Account),
		r.InboxReadTool(j.Account),
		r.TickTools.TickSubscriptionsTool(j.Account),
	)
}
