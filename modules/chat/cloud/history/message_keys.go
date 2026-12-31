package history

import (
	"cmp"
	"fmt"

	ent "clara/ent/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/util/id"
)

func InputMessageKey(conversation, role, request, reply string, approve bool) string {
	if approve {
		return ApprovalMessageKey(conversation, reply)
	}
	return id.Derive("msg", "input", conversation+":"+role+":"+request)
}

func ApprovalMessageKey(conversation, reply string) string {
	return id.Derive("msg", "approval", conversation+"\x00"+reply)
}

func IsApprovalMessage(conversation, key, reply string) bool {
	return reply != "" && key == ApprovalMessageKey(conversation, reply)
}

// VisibleReplyTo excludes the link used internally to identify a plan approval.
func VisibleReplyTo(row *ent.Message) string {
	if IsApprovalMessage(row.ConversationID, row.Key, row.ReplyTo) {
		return ""
	}
	return row.ReplyTo
}

func OutputMessageKey(run, call string) string {
	return id.Derive("msg", "send", run+":send:"+call)
}

func MessageAttachmentKey(anchor string, index int) string {
	return id.Derive("msg", "attachment", fmt.Sprintf("%s\x00%d", anchor, index))
}

func AnswerMessageKey(run string) string {
	return id.Derive("msg", "answer", run)
}

func BranchMessageKey(branch, original string) string {
	return store.BranchMessageKey(branch, original)
}

func BranchDisplayGroup(branch string, row *ent.Message) string {
	source := cmp.Or(row.TurnID, row.DisplayGroupID, MessageBatchKey(row))
	return id.Derive("group", "branch", branch+"\x00"+source)
}
