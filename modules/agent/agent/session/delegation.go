package session

import (
	"cmp"
	"context"

	chats "clara/internal/selected/chat/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/storage/cloud/agentfs"
)

func (s *Service) DispatchMessage(ctx context.Context, j turnstate.Job, call string, in Request) (chats.DispatchReceipt, error) {
	source := &chats.DispatchSource{Ordinary: j.Kind == "ordinary", Agent: j.Conversation, Run: j.Turn, Call: call, Approve: in.Action == "approve_plan", Revise: in.Action == "revise_plan"}
	source.Request = chats.AssignmentRequest{Sources: in.Sources, Acceptance: in.Acceptance, Supersedes: in.Supersedes, Rework: in.Rework}
	result := chats.DispatchReceipt{ID: source.ID()}
	if call == "" {
		return result, host.ErrInvalid
	}
	mode := cmp.Or(in.Mode, "queue")
	text, reply := in.Text, in.ReplyTo
	if source.Approve || source.Revise {
		reply, mode = in.MessageID, "steer"
		if reply == "" {
			return result, host.ErrInvalid
		}
		if source.Approve {
			text = chatlog.DefaultApprovalText
		}
	}
	paths := make([]string, len(in.Attachments))
	for i, p := range in.Attachments {
		target, err := agentfs.ResolveWorkspace(p, "local:///mnt", "")
		if err != nil || target.Scheme != "local" {
			return result, host.ErrInvalid
		}
		var ok bool
		paths[i], ok = agentfs.StoragePath("", target.Path)
		if !ok {
			return result, host.ErrInvalid
		}
	}
	value, err := s.Conversations.SubmitFrom(ctx, j.Account, in.ID, chats.SubmitInput{Text: text, ReplyTo: reply, RequestID: source.ID(), Mode: mode, Paths: paths, QueueAction: in.QueueAction, QueueVersion: in.QueueVersion}, source)
	if value.Dispatch != nil {
		return *value.Dispatch, err
	}
	result.MessageID, result.TurnID, result.Status = value.MessageID, value.TurnID, value.Status
	return result, err
}
