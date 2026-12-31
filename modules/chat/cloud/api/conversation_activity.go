package chatapi

import (
	"context"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/conversationplan"
	"clara/ent/cloud/conversationtitlejob"
	"clara/ent/cloud/message"
	"clara/ent/cloud/questionwait"
	"clara/ent/cloud/residentagent"
	"clara/ent/cloud/run"
	"clara/internal/apperror"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/cloud/cloud/endpoint"
	device "clara/internal/selected/devices/cloud"
	"connectrpc.com/connect"
	entsql "entgo.io/ent/dialect/sql"
)

func (s ChatAPI) ListConversationActivity(ctx context.Context, req *connect.Request[v1.ListConversationActivityRequest]) (*connect.Response[v1.ListConversationActivityResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result := &v1.ListConversationActivityResponse{}
	err = s.Auth.DB.Read(ctx, func(tx *ent.Tx) error {
		rows, err := tx.Conversation.Query().Where(inConversationWorkspace(account.ID)).
			Order(ent.Asc(conversation.FieldID)).Select(conversation.FieldID, conversation.FieldTitle,
			conversation.FieldLocked, conversation.FieldReadSequence).All(ctx)
		if err != nil {
			return err
		}
		result.Activities, err = readConversationActivity(ctx, tx, account.ID, rows)
		return err
	})
	return endpoint.Response(result, s.RPCError(ctx, err))
}

func readConversationActivity(ctx context.Context, tx *ent.Tx, account string, chats []*ent.Conversation) ([]*v1.ConversationActivity, error) {
	if len(chats) == 0 {
		return nil, nil
	}
	owned := inConversationWorkspace(account)
	result := make([]*v1.ConversationActivity, 0, len(chats))
	byID := make(map[string]*v1.ConversationActivity, len(chats))
	for _, chat := range chats {
		row := &v1.ConversationActivity{Id: chat.ID, Title: chat.Title, Locked: chat.Locked, ReadSequence: chat.ReadSequence}
		byID[chat.ID] = row
		result = append(result, row)
	}
	titleJobs, err := tx.ConversationTitleJob.Query().Where(conversationtitlejob.TurnIDNotNil(),
		conversationtitlejob.HasConversationWith(owned, conversation.Locked(false))).
		Select(conversationtitlejob.FieldConversationID).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range titleJobs {
		byID[row.ConversationID].TitlePending = true
	}

	runs, err := tx.Run.Query().Where(run.HasConversationWith(owned),
		run.Or(run.And(run.BackgroundTickEQ(false), run.StateIn(run.StateQueued, run.StateRunning, run.StateStopping)),
			run.And(run.BackgroundTickEQ(false), run.StateEQ(run.StateFailed), latestForegroundRun),
			run.And(run.StateEQ(run.StateInterrupted), run.Acknowledged(false)))).
		Select(run.FieldID, run.FieldConversationID, run.FieldState, run.FieldWaitingDeviceID, run.FieldError).
		Order(run.ByID()).All(ctx)
	if err != nil {
		return nil, err
	}
	running := make(map[string]string)
	for _, row := range runs {
		chat := byID[row.ConversationID]
		if row.State == run.StateFailed {
			chat.FailedTurnId = row.ID
			continue
		}
		if row.State == run.StateInterrupted {
			if uncertainDeviceOutcome(row) {
				chat.UncertainDeviceTurns = append(chat.UncertainDeviceTurns, row.ID)
			}
			continue
		}
		if row.State == run.StateRunning && row.WaitingDeviceID != "" {
			chat.State = "waiting_for_device"
			continue
		}
		if row.State == run.StateRunning {
			running[row.ConversationID] = row.ID
		}
		byID[row.ConversationID].State = string(row.State)
	}
	plans, err := tx.ConversationPlan.Query().Where(conversationplan.HasConversationWith(owned), conversationplan.StateEQ("pending")).
		Select(conversationplan.FieldID, conversationplan.FieldConversationID).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, plan := range plans {
		byID[plan.ConversationID].PendingPlanId = plan.ID
	}
	interrupted, err := tx.Message.Query().Where(message.HasConversationWith(owned), message.RoleEQ("assistant"),
		message.SendKeyEQ(""), message.DeliveryStateEQ("interrupted")).
		Select(message.FieldConversationID, message.FieldKey).Order(message.ByID()).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, batch := range interrupted {
		chat := byID[batch.ConversationID]
		chat.InterruptedDeliveries = append(chat.InterruptedDeliveries, batch.Key)
	}
	waits, err := tx.QuestionWait.Query().Where(questionwait.HasConversationWith(owned), questionwait.ResolvedAtEQ(0)).
		Order(questionwait.ByEventSequence()).Select(questionwait.FieldConversationID, questionwait.FieldTurnID,
		questionwait.FieldEventSequence, questionwait.FieldAsynchronous, questionwait.FieldDeadlineMs).All(ctx)
	if err != nil {
		return nil, err
	}
	var previousSequence int64
	for _, row := range waits {
		if row.EventSequence == previousSequence {
			continue
		}
		previousSequence = row.EventSequence
		chat := byID[row.ConversationID]
		if row.Asynchronous || row.DeadlineMs > 0 {
			chat.AsyncQuestions = append(chat.AsyncQuestions, row.EventSequence)
			continue
		}
		chat.BlockingQuestions = append(chat.BlockingQuestions, row.EventSequence)
		if chat.State == "" || running[row.ConversationID] == row.TurnID {
			chat.State = "waiting_for_input"
		}
	}

	replies, err := tx.Message.Query().Where(message.RoleEQ("assistant"), message.HasConversationWith(owned, conversation.Archived(false)),
		latestSidebarReply).Select(message.FieldID, message.FieldConversationID, message.FieldBody, message.FieldAttachment, message.FieldChannelID, message.FieldDeliveryState).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, reply := range replies {
		row := byID[reply.ConversationID]
		row.LatestReplySequence = reply.ID
		row.ExplicitReply = reply.ChannelID == "web" && reply.DeliveryState != ""
		if !row.Locked && reply.ID > row.ReadSequence {
			text := reply.Body
			if len(reply.Attachment) != 0 {
				text = "Sent a file"
				row.PreviewIsAttachment = true
			}
			preview := []rune(strings.Trim(text, " "))
			row.Preview = string(preview[:min(len(preview), 160)])
		}
	}
	return result, nil
}

func uncertainDeviceOutcome(row *ent.Run) bool {
	_, detail := apperror.Decode(row.Error)
	return detail.Reason == device.DesktopOutcomeUnknown
}

func latestForegroundRun(s *entsql.Selector) {
	candidate := entsql.Dialect(s.Dialect()).Table(run.Table).As("latest")
	later := s.New().Select(candidate.C(run.FieldID)).From(candidate)
	later.Where(entsql.And(
		entsql.ColumnsEQ(candidate.C(run.FieldConversationID), s.C(run.FieldConversationID)),
		entsql.EQ(candidate.C(run.FieldBackgroundTick), false),
		entsql.ColumnsGT(candidate.C(run.FieldSequence), s.C(run.FieldSequence)),
	))
	s.Where(entsql.NotExists(later))
}

func latestSidebarReply(s *entsql.Selector) {
	candidate := entsql.Dialect(s.Dialect()).Table(message.Table).As("reply")
	scope := s.New().Select(entsql.Max(candidate.C(message.FieldID))).From(candidate)
	scope.Where(entsql.And(
		entsql.ColumnsEQ(candidate.C(message.FieldConversationID), s.C(message.FieldConversationID)),
		entsql.EQ(candidate.C(message.FieldRole), "assistant"),
		sidebarReplyEligibility(scope, candidate),
	))
	s.Where(entsql.EQ(s.C(message.FieldID), scope))
}

func sidebarReplyEligibility(s *entsql.Selector, row interface{ C(string) string }) *entsql.Predicate {
	dialect := entsql.Dialect(s.Dialect())
	completed := dialect.Table(run.Table).As("completed_run")
	resident := dialect.Table(residentagent.Table).As("reply_resident")
	return entsql.Or(
		entsql.Exists(s.New().Select(completed.C(run.FieldID)).From(completed).Where(entsql.And(
			entsql.ColumnsEQ(completed.C(run.FieldID), row.C(message.FieldTurnID)),
			entsql.ColumnsEQ(completed.C(run.FieldConversationID), row.C(message.FieldConversationID)),
			entsql.EQ(completed.C(run.FieldState), run.StateCompleted),
		))),
		entsql.And(entsql.EQ(row.C(message.FieldChannelID), "web"),
			entsql.Exists(s.New().Select(resident.C(residentagent.FieldID)).From(resident).Where(
				entsql.ColumnsEQ(resident.C(residentagent.FieldConversationID), row.C(message.FieldConversationID)),
			))),
	)
}

func (s ChatAPI) RecordConversationRead(ctx context.Context, account, id string, through int64) (int64, error) {
	var sequence int64
	err := s.Auth.DB.Write(ctx, func(tx *ent.Tx) error {
		row, err := s.lockOwnedConversation(ctx, tx, account, id)
		if err != nil {
			return err
		}
		found, err := tx.Message.Query().Where(message.ConversationIDEQ(id), message.IDEQ(through), message.RoleEQ("assistant"),
			func(s *entsql.Selector) { s.Where(sidebarReplyEligibility(s, s)) }).Exist(ctx)
		if err != nil {
			return err
		}
		if !found {
			return &ent.NotFoundError{}
		}
		sequence = max(row.ReadSequence, through)
		if sequence == row.ReadSequence {
			return nil
		}
		if err := tx.Conversation.UpdateOneID(id).SetReadSequence(sequence).Exec(ctx); err != nil {
			return err
		}
		s.Auth.DB.NotifyAccountActivityAfterCommit(tx, account)
		return nil
	})
	return sequence, err
}

func (s ChatAPI) MarkConversationRead(ctx context.Context, req *connect.Request[v1.MarkConversationReadRequest]) (*connect.Response[v1.MarkConversationReadResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	if msg.Id == "" || msg.ThroughMessageSequence <= 0 {
		return nil, s.RPCError(ctx, host.ErrInvalid)
	}
	sequence, err := s.RecordConversationRead(ctx, account.ID, msg.Id, msg.ThroughMessageSequence)
	return endpoint.Response(&v1.MarkConversationReadResponse{ReadSequence: sequence}, s.RPCError(ctx, err))
}

func (s ChatAPI) SetConversationLocked(ctx context.Context, req *connect.Request[v1.SetConversationLockedRequest]) (*connect.Response[v1.SetConversationLockedResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.SetConversationLockedResponse, error) {
		value, err := s.Agents.Conversations.SetLocked(ctx, accountID, req.Msg.Id, req.Msg.Locked)
		return &v1.SetConversationLockedResponse{Conversation: AsConversation(value)}, err
	})
}
