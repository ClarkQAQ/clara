package agent

import (
	"cmp"
	"fmt"

	ent "clara/ent/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/util/id"
)

func inputMessageKey(conversation, role, request, reply string, approve bool) string {
	if approve {
		return approvalMessageKey(conversation, reply)
	}
	return id.Derive("msg", "input", conversation+":"+role+":"+request)
}

func approvalMessageKey(conversation, reply string) string {
	return id.Derive("msg", "approval", conversation+"\x00"+reply)
}

func isApprovalMessage(conversation, key, reply string) bool {
	return reply != "" && key == approvalMessageKey(conversation, reply)
}

// VisibleReplyTo excludes the link used internally to identify a plan approval.
func VisibleReplyTo(row *ent.Message) string {
	if isApprovalMessage(row.ConversationID, row.Key, row.ReplyTo) {
		return ""
	}
	return row.ReplyTo
}

func outputMessageKey(run, call string) string {
	return id.Derive("msg", "send", run+":send:"+call)
}

func messageAttachmentKey(anchor string, index int) string {
	return id.Derive("msg", "attachment", fmt.Sprintf("%s\x00%d", anchor, index))
}

func answerMessageKey(run string) string {
	return id.Derive("msg", "answer", run)
}

func branchMessageKey(branch, original string) string {
	return store.BranchMessageKey(branch, original)
}

func branchDisplayGroup(branch string, row *ent.Message) string {
	source := cmp.Or(row.TurnID, row.DisplayGroupID, messageBatchKey(row))
	return id.Derive("group", "branch", branch+"\x00"+source)
}
