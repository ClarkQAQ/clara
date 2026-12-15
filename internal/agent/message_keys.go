package agent

import (
	"fmt"

	"clara/internal/db/ent"
	"clara/internal/id"
)

func inputMessageKeys(conversation, role, request, reply string, approve bool) (short, legacy string) {
	if approve {
		return approvalMessageKeys(conversation, reply)
	}
	legacy = conversation + ":" + role + ":" + request
	return id.Derive("msg", "input", legacy), legacy
}

func approvalMessageKeys(conversation, reply string) (short, legacy string) {
	legacy = legacyApprovalMessageID(conversation, reply)
	return id.Derive("msg", "approval", legacy), legacy
}

func isApprovalMessage(conversation, key, reply string) bool {
	if reply == "" {
		return false
	}
	short, legacy := approvalMessageKeys(conversation, reply)
	return key == short || key == legacy
}

// VisibleReplyTo excludes the link used internally to identify a plan approval.
func VisibleReplyTo(row *ent.Message) string {
	if isApprovalMessage(row.ConversationID, row.Key, row.ReplyTo) {
		return ""
	}
	return row.ReplyTo
}

func outputMessageKeys(run, call string) (short, legacy string) {
	legacy = run + ":send:" + call
	return id.Derive("msg", "send", legacy), legacy
}

func messageAttachmentKey(anchor string, index int) string {
	return id.Derive("msg", "attachment", fmt.Sprintf("%s\x00%d", anchor, index))
}

func answerMessageKey(run string) string {
	return id.Derive("msg", "answer", run)
}

func branchMessageKey(branch, original string) string {
	return id.Derive("msg", "branch", branch+"\x00"+original)
}
