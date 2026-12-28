package code

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	ent "clara/ent/code"
	"clara/ent/code/transcriptmessage"
	entturn "clara/ent/code/turn"
	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
)

// Keep the published stream only until its authoritative step is staged.
// The Core replay buffer can evict deltas before a failed run is checkpointed.
func (s *Store) ObserveReply(part model.StreamPart) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch part.Type {
	case model.StreamPartTypeReasoningStart, model.StreamPartTypeReasoningDelta, model.StreamPartTypeReasoningEnd:
		event := core.Event{At: time.Now().UTC(), Kind: string(part.Type)}
		if cell := s.observedThoughts.Observe(event, part); cell.Text != "" {
			s.pendingThoughts = append(s.pendingThoughts, cell)
		}
	case model.StreamPartTypeTextDelta:
		s.reply.WriteString(part.Delta)
	case model.StreamPartTypeFinish:
		s.replyTruncated = part.FinishReason == model.FinishReasonLength
	}
}

func (s *Store) ResetReply() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.observedThoughts = nil
	s.pendingThoughts = nil
	s.reply.Reset()
	s.replyTruncated = false
}

func (a Attachment) Reference() appwire.Attachment {
	return appwire.Attachment{Hash: a.Hash, Filename: a.Filename, MediaType: a.MediaType, Width: a.Width, Height: a.Height, Size: a.Size}
}

func (c *turnChanges) addMessage(turnID, role, kind, text string) *ent.TranscriptMessage {
	m := &ent.TranscriptMessage{TurnID: turnID, Role: role, Kind: kind, Body: text, Coverage: "complete"}
	c.messages = append(c.messages, m)
	return m
}

func (turn *Turn) appendAttachments(attachments []Attachment) {
	if len(attachments) > 0 {
		turn.Cells = append(turn.Cells, Cell{Kind: "attachments", Attachments: attachments})
	}
}

func (c *turnChanges) recordInput(home string, data *sessionData, turn *Turn, input model.Message, first, approval bool) error {
	attachments, err := attachmentsFrom(home, input)
	if err != nil {
		return err
	}
	// Continuations can carry images for replay without a visible user prompt.
	if input.Metadata != nil && input.Metadata.Kind == GoalContinuationKind {
		if first {
			turn.Internal = true
			turn.Attachments = append(turn.Attachments, attachments...)
		} else {
			turn.appendAttachments(attachments)
		}
		return nil
	}
	display, err := data.inputText(input)
	if err != nil {
		return err
	}
	if approval {
		// Keep the legacy ACP transcript while attributing only the approval action.
		c.addMessage(turn.ID, "user", "plan_approval", appwire.PlanApprovalPrompt)
	} else {
		c.addInput(turn.ID, display, input, attachments)
	}
	if first {
		data.recordSentSelection()
		turn.Internal = false
		turn.appendAttachments(turn.Attachments)
		turn.Attachments = attachments
		turn.Prompt = excerpt(display, 256<<10)
		if turn.Prompt == "" {
			turn.Prompt = "[attachment]"
		}
	} else {
		start := len(turn.Cells)
		turn.append("user", display)
		turn.appendAttachments(attachments)
		if meta := input.Metadata; meta != nil && meta.SubmissionID != "" {
			for i := start; i < len(turn.Cells); i++ {
				turn.Cells[i].SubmissionID = meta.SubmissionID
				turn.Cells[i].SubmissionMode = meta.SubmissionMode
				turn.Cells[i].InputTurnID = meta.TurnID
			}
		}
	}
	return nil
}

func (c *turnChanges) addInput(turnID, display string, input model.Message, attachments []Attachment) {
	m := c.addMessage(turnID, "user", "text", display)
	if input.Metadata != nil && input.Metadata.QuestionID != "" {
		m.Kind = "answer"
		for _, reply := range tool.ParseQuestionReplies(Text(input)) {
			m.QuestionItemIds = append(m.QuestionItemIds, reply.QuestionItemID)
		}
	}
	for _, file := range attachments {
		m.Attachments = append(m.Attachments, file.Reference())
	}
}

func (c *turnChanges) addInterrupted(turn *Turn, stream, recovered string) {
	if stream == "" {
		stream = recovered
	}
	c.addReply(turn, stream, "partial")
}

func (c *turnChanges) addReply(turn *Turn, body, coverage string) {
	if body == "" {
		return
	}
	if turn.Planning {
		cells := PlanCells(body, false)
		if len(cells) == 1 && cells[0].Kind == "assistant" {
			cells[0].Text = body
		}
		for _, cell := range cells {
			kind := "text"
			if cell.Kind == ProposedPlanKind {
				kind = ProposedPlanKind
			}
			c.addMessage(turn.ID, "assistant", kind, cell.Text).Coverage = coverage
		}
		return
	}
	c.addMessage(turn.ID, "assistant", "text", body).Coverage = coverage
}

func (c *turnChanges) collectEvents(turn *Turn, events []core.Event) {
	for _, event := range events {
		if event.Sequence <= turn.Cursor || (event.RunID != turn.ID && event.RunID != "") {
			continue
		}
		switch event.Kind {
		case "input.steering", "input.follow":
			var text string
			if json.Unmarshal(event.Data, &text) == nil && text != "" {
				c.addMessage(turn.ID, "user", "text", text)
			}
		case "step.completed":
			var response struct {
				FinishReason model.FinishReason `json:"finish_reason"`
			}
			if turn.ReplySaved && json.Unmarshal(event.Data, &response) == nil && response.FinishReason == model.FinishReasonLength {
				c.truncated = turn.ID
			}
		}
	}
}

func (c *turnChanges) saveMessages(ctx context.Context, tx *ent.Tx) error {
	// The staged response is already persisted. A question added by this
	// checkpoint is a separate message and must keep its own coverage.
	if c.truncated != "" {
		last, err := tx.TranscriptMessage.Query().Where(transcriptmessage.TurnIDEQ(c.truncated), transcriptmessage.RoleEQ("assistant")).
			Order(ent.Desc(transcriptmessage.FieldID)).FirstID(ctx)
		if err == nil {
			if err := tx.TranscriptMessage.UpdateOneID(last).SetCoverage("partial").Exec(ctx); err != nil {
				return err
			}
		} else if !ent.IsNotFound(err) {
			return err
		}
	}
	for _, m := range c.messages {
		create := tx.TranscriptMessage.Create().SetTurnID(m.TurnID).SetRole(m.Role).SetKind(m.Kind).
			SetBody(m.Body).SetCoverage(m.Coverage)
		if len(m.Attachments) != 0 {
			create.SetAttachments(m.Attachments)
		}
		if len(m.QuestionItemIds) != 0 {
			create.SetQuestionItemIds(m.QuestionItemIds)
		}
		if err := create.Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (c *turnChanges) importActive(turn *Turn) {
	if turn.Archived {
		return
	}
	snapshot := *turn
	if !snapshot.Staged && len(snapshot.StreamedCells) > 0 {
		// Recovery archives the published stream once as a partial response.
		snapshot.Cells = slices.Clone(turn.Cells)
		snapshot.discardStreamedCells()
	}
	c.legacy(snapshot)
	turn.Archived = true
}

// Legacy display records may have lost text even when no marker was written.
func (c *turnChanges) legacy(turn Turn) {
	if !turn.Internal && (turn.Prompt != "" || len(turn.Attachments) > 0) {
		if turn.PlanID != "" && strings.HasPrefix(turn.Prompt, "Implement the approved plan and verify its acceptance criteria.\n\n") {
			c.addMessage(turn.ID, "user", "plan_approval", appwire.PlanApprovalPrompt).Coverage = "unknown"
		} else {
			c.addInput(turn.ID, turn.Prompt, model.Message{}, turn.Attachments)
			c.messages[len(c.messages)-1].Coverage = "unknown"
		}
	}
	candidate, original := turn.planCandidate()
	for i, cell := range turn.Cells {
		switch cell.Kind {
		case "assistant", "user", ProposedPlanKind:
		default:
			continue
		}
		role, kind := cell.Kind, "text"
		if role == ProposedPlanKind {
			role, kind = "assistant", ProposedPlanKind
		}
		text, clipped := strings.CutSuffix(cell.Text, displayTruncatedSuffix)
		m := c.addMessage(turn.ID, role, kind, text)
		m.Coverage = "unknown"
		if clipped {
			m.Coverage = "truncated"
		}
		if kind == ProposedPlanKind && turn.PlanDocument != "" && strings.HasPrefix(turn.PlanDocument, text) {
			m.Body, m.Coverage = turn.PlanDocument, "complete"
		}
		if turn.PlanCandidate != nil && candidate == i && original != "" {
			m.Body, m.Coverage = original, "complete"
		}
		if cell.QuestionItemID != "" {
			m.Kind = "question"
			m.QuestionItemIds = []string{cell.QuestionItemID}
		}
		if i+1 < len(turn.Cells) && turn.Cells[i+1].Kind == "attachments" {
			for _, file := range turn.Cells[i+1].Attachments {
				m.Attachments = append(m.Attachments, file.Reference())
			}
		}
	}
}

// The migration selects only completed turns that lack archive rows.
func importTranscript(ctx context.Context, tx *ent.Tx, turnID string) error {
	body, err := tx.Turn.Query().Where(entturn.IDEQ(turnID)).Select(entturn.FieldTranscript).Only(ctx)
	if err != nil {
		return err
	}
	var turn Turn
	if err := json.Unmarshal(body.Transcript, &turn); err != nil {
		// Keep the original transcript for display diagnostics. Discard any
		// fields decoded before the error and record only unknown coverage.
		turn = Turn{}
	}
	turn.ID = turnID
	var changes turnChanges
	changes.legacy(turn)
	if len(changes.messages) == 0 {
		m := changes.addMessage(turnID, "", "empty", "")
		if !turn.Archived {
			m.Coverage = "unknown"
		}
	}
	return changes.saveMessages(ctx, tx)
}
