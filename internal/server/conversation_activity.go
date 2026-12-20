package server

import (
	"context"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/conversationtitlejob"
	"clara/ent/cloud/message"
	"clara/ent/cloud/questionwait"
	"clara/ent/cloud/residentagent"
	"clara/ent/cloud/run"
	"clara/internal/agent"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
	entsql "entgo.io/ent/dialect/sql"
)

func (s *Server) ListConversationActivity(ctx context.Context, req *connect.Request[v1.ListConversationActivityRequest]) (*connect.Response[v1.ListConversationActivityResponse], error) {
	account, err := s.account(ctx, req.Header())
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
	return response(result, s.rpcError(ctx, err))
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

	runs, err := tx.Run.Query().Where(run.HasConversationWith(owned), run.BackgroundTickEQ(false),
		run.StateIn(run.StateQueued, run.StateRunning, run.StateStopping)).
		Select(run.FieldID, run.FieldConversationID, run.FieldState).All(ctx)
	if err != nil {
		return nil, err
	}
	running := make(map[string]string)
	for _, row := range runs {
		if row.State == run.StateRunning {
			running[row.ConversationID] = row.ID
		}
		byID[row.ConversationID].State = string(row.State)
	}
	waits, err := tx.QuestionWait.Query().Where(questionwait.HasConversationWith(owned), questionwait.Asynchronous(false),
		questionwait.DeadlineMsEQ(0), questionwait.ResolvedAtEQ(0)).Select(questionwait.FieldConversationID, questionwait.FieldTurnID).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range waits {
		chat := byID[row.ConversationID]
		if chat.State == "" || running[row.ConversationID] == row.TurnID {
			chat.State = "waiting_for_input"
		}
	}

	replies, err := tx.Message.Query().Where(message.RoleEQ("assistant"), message.HasConversationWith(owned, conversation.Archived(false)),
		latestSidebarReply).Select(message.FieldID, message.FieldConversationID, message.FieldBody, message.FieldAttachment).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, reply := range replies {
		row := byID[reply.ConversationID]
		row.LatestReplySequence = reply.ID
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

func (s *Server) markConversationRead(ctx context.Context, account, id string, through int64) (int64, error) {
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

func (s *Server) MarkConversationRead(ctx context.Context, req *connect.Request[v1.MarkConversationReadRequest]) (*connect.Response[v1.MarkConversationReadResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	if msg.Id == "" || msg.ThroughMessageSequence <= 0 {
		return nil, s.rpcError(ctx, agent.ErrInvalid)
	}
	sequence, err := s.markConversationRead(ctx, account.ID, msg.Id, msg.ThroughMessageSequence)
	return response(&v1.MarkConversationReadResponse{ReadSequence: sequence}, s.rpcError(ctx, err))
}

func (s *Server) SetConversationLocked(ctx context.Context, req *connect.Request[v1.SetConversationLockedRequest]) (*connect.Response[v1.SetConversationLockedResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	value, err := s.Agents.SetLocked(ctx, account.ID, req.Msg.Id, req.Msg.Locked)
	return response(&v1.SetConversationLockedResponse{Conversation: asConversation(value)}, s.rpcError(ctx, err))
}
