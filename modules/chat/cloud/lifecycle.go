package conversation

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/accountpreference"
	"clara/ent/cloud/channelbinding"
	"clara/ent/cloud/contextoperation"
	conv "clara/ent/cloud/conversation"
	"clara/ent/cloud/conversationcreaterequest"
	"clara/ent/cloud/conversationplan"
	"clara/ent/cloud/conversationtitlejob"
	"clara/ent/cloud/delegation"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/ent/cloud/submission"
	"clara/internal/apperror"
	"clara/internal/logging"
	msgcontract "clara/internal/selected/channels/agent/contract"
	"clara/internal/selected/channels/cloud/wire"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/compaction"
	"clara/internal/selected/chat/cloud/composer"
	runevents "clara/internal/selected/chat/cloud/events"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/terminals"
	"clara/internal/selected/chat/cloud/titles"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/models/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/util/id"
)

func (s *Service) Get(ctx context.Context, account, conversation string) (*ent.Conversation, error) {
	return runevents.OwnedConversation(ctx, s.DB.Client, account, conversation)
}

func (s *Service) Create(ctx context.Context, account, title string, clara bool) (*ent.Conversation, error) {
	return s.CreateInProject(ctx, account, title, clara, "", "")
}

func (s *Service) CreateInProject(ctx context.Context, account, title string, clara bool, project, request string, meta ...json.RawMessage) (*ent.Conversation, error) {
	return s.CreateConversation(ctx, account, title, "", clara, project, request, false, composer.ModelSelection{}, ConversationCreationOptions{}, meta...)
}

type ConversationCreationOptions struct {
	PlanMode                 *bool
	TemporaryPersonalization *bool
}

func (s *Service) CreateConversationWithFallback(ctx context.Context, account, title, fallback string, clara bool, project, request string, temporary bool, meta json.RawMessage, options ...ConversationCreationOptions) (*ent.Conversation, error) {
	var initial ConversationCreationOptions
	if len(options) > 0 {
		initial = options[0]
	}
	return s.CreateConversation(ctx, account, title, fallback, clara, project, request, temporary, composer.ModelSelection{}, initial, meta)
}

func sameOptionalBool(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func (s *Service) CreateConversation(ctx context.Context, account, title, fallback string, clara bool, project, request string, temporary bool, selection composer.ModelSelection, options ConversationCreationOptions, metadata ...json.RawMessage) (*ent.Conversation, error) {
	var rawMeta json.RawMessage
	if len(metadata) > 0 {
		rawMeta = metadata[0]
	}
	meta, err := normalizeConversationMeta(rawMeta)
	if err != nil {
		return nil, err
	}
	if clara && !EqualConversationMeta(meta, nil) {
		return nil, host.ErrInvalid
	}
	if (clara && (project != "" || request != "" || temporary || options.PlanMode != nil)) ||
		(temporary && project != "") || (!temporary && options.TemporaryPersonalization != nil) || len(request) > 128 {
		return nil, host.ErrInvalid
	}
	if !host.ValidRuntime(selection.RuntimeMode, clara) {
		return nil, host.ErrInvalid
	}
	if selection.Alias == "" && selection.Effort != "" {
		return nil, apperror.Wrap(host.ErrInvalid, "reasoning_model_required", "model_alias is required when reasoning_effort is set", nil)
	}
	kind, avatar := conv.KindOrdinary, ""
	fallback = cmp.Or(strings.TrimSpace(fallback), "New chat")
	if clara {
		kind, fallback = conv.KindClara, DefaultPersonalAgentName
		avatar = msgcontract.ClaraFaceAvatar
	}
	title = strings.TrimSpace(title)
	automaticTitle := !clara && title == ""
	title = cmp.Or(title, fallback)
	if len([]rune(title)) > 120 {
		return nil, host.ErrInvalid
	}
	var value *ent.Conversation
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		if request != "" {
			record, err := tx.ConversationCreateRequest.Query().Where(conversationcreaterequest.AccountIDEQ(account),
				conversationcreaterequest.RequestIDEQ(request)).Only(ctx)
			if err == nil {
				titleMatches := record.Title == "" || record.Title == title
				if record.Temporary != temporary || record.ProjectID != project || !titleMatches ||
					!sameOptionalBool(record.PlanMode, options.PlanMode) ||
					!sameOptionalBool(record.TemporaryPersonalization, options.TemporaryPersonalization) || !EqualConversationMeta(record.Meta, meta) {
					return host.ErrInvalid
				}
				value, err = runevents.OwnedConversation(ctx, tx.Client(), account, record.ConversationID)
				return err
			}
			if !ent.IsNotFound(err) {
				return err
			}
		}
		if clara {
			var err error
			value, err = tx.Conversation.Query().Where(conv.AccountIDEQ(account), conv.KindEQ(conv.KindClara)).Only(ctx)
			if err == nil || !ent.IsNotFound(err) {
				return err
			}
			if err := host.RequirePersonalAgent(ctx, tx.Client(), account); err != nil {
				return err
			}
		}
		if project != "" {
			if _, err := turnstate.ReadProject(ctx, tx.Client(), account, project); err != nil {
				return err
			}
		}
		if selection.Alias != "" {
			if s.SelectModel == nil {
				return relay.ErrModel
			}
			if _, err := s.SelectModel(ctx, tx, account, selection.Alias, selection.Effort); err != nil {
				return err
			}
		}
		if err := s.validateConversationMeta(ctx, tx.Client(), &ent.Conversation{
			AccountID: account, Kind: kind, Temporary: temporary, GroupID: project, Meta: meta,
		}); err != nil {
			return err
		}
		var err error
		value, err = createConversationRecord(ctx, tx, id.New("chat"), account, title, kind, project, func(create *ent.ConversationCreate) {
			create.SetTemporary(temporary).SetAvatarPath(avatar).SetModelAlias(selection.Alias).SetReasoningEffort(selection.Effort).SetRuntimeMode(selection.RuntimeMode).SetMeta(meta)
			create.SetNillablePlanMode(options.PlanMode).SetNillableTemporaryPersonalization(options.TemporaryPersonalization)
		})
		if err != nil {
			return err
		}
		if automaticTitle {
			if err := tx.ConversationTitleJob.Create().SetConversationID(value.ID).SetPrivate(temporary).Exec(ctx); err != nil {
				return err
			}
		}
		if request != "" {
			if err := tx.ConversationCreateRequest.Create().SetAccountID(account).SetRequestID(request).SetConversationID(value.ID).
				SetProjectID(project).SetTitle(title).SetTemporary(temporary).SetMeta(meta).SetNillablePlanMode(options.PlanMode).
				SetNillableTemporaryPersonalization(options.TemporaryPersonalization).Exec(ctx); err != nil {
				return err
			}
		}
		if !temporary {
			s.DB.NotifyAccountActivityAfterCommit(tx, account)
		}
		return nil
	})
	return value, err
}

func createConversationRecord(ctx context.Context, tx *ent.Tx, key, account, title string, kind conv.Kind, project string,
	configure func(*ent.ConversationCreate),
) (*ent.Conversation, error) {
	var order int64
	first, err := tx.Conversation.Query().Where(conv.AccountIDEQ(account)).Order(ent.Asc(conv.FieldManualOrder)).First(ctx)
	if err == nil {
		order = min(first.ManualOrder, 0)
	} else if !ent.IsNotFound(err) {
		return nil, err
	}
	create := tx.Conversation.Create().SetID(key).SetAccountID(account).SetTitle(title).SetKind(kind).
		SetGroupID(project).SetUpdatedAt(host.Now()).SetCwd("local:///mnt").SetManualOrder(order - 1)
	if kind == conv.KindOrdinary {
		settings, err := runevents.ReadComposerSettings(ctx, tx.Client(), account)
		if err != nil {
			return nil, err
		}
		create.SetPlanMode(settings.DefaultPlanMode)
	}
	configure(create)
	value, err := create.Save(ctx)
	if err != nil {
		return nil, err
	}
	history := tx.AgentContext.Create().SetConversationID(value.ID)
	if len(value.Seed) > 0 {
		history.SetHistory(value.Seed)
	}
	if err := history.Exec(ctx); err != nil {
		return nil, err
	}
	if kind == conv.KindClara {
		if err := tx.ResidentAgent.Create().SetConversationID(value.ID).SetAccountID(account).Exec(ctx); err != nil {
			return nil, err
		}
	}
	store.MarkChangeAfterCommit(ctx, tx)
	return value, nil
}

func (s *Service) Update(ctx context.Context, account, conversation string, title *string, archived, hide *bool, manager bool, metaPatch ...json.RawMessage) (*ent.Conversation, error) {
	var value *ent.Conversation
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if archived != nil && *archived {
			if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
				return err
			}
		}
		var err error
		value, err = runevents.MutableConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if manager && value.Kind != "ordinary" {
			return host.ErrNotOrdinary
		}
		if manager && value.Archived && (archived == nil || *archived || title != nil) {
			return host.ErrArchived
		}
		previous := *value
		if title != nil {
			value.Title = strings.TrimSpace(*title)
			if value.Title == "" || len([]rune(value.Title)) > 120 {
				return host.ErrInvalid
			}
			if err := titles.CancelConversationTitleJob(ctx, s.DB, tx, conversation); err != nil {
				return err
			}
		}
		if archived != nil {
			if value.Kind != "ordinary" {
				return host.ErrNotOrdinary
			}
			if value.Temporary {
				return ErrTemporaryConversation
			}
			if *archived {
				if err := terminals.RetireWindows(ctx, tx, conversation); err != nil {
					return err
				}
				if err := runevents.EnsureIdle(ctx, tx, conversation); err != nil {
					return err
				}
				if err := cancelDelegations(ctx, s.DB, tx, conversation, "", host.StoredStatus("delegation_target_archived", "The target chat was archived.")); err != nil {
					return err
				}
			}
			value.Archived = *archived
		}
		if hide != nil {
			if value.Kind != "clara" {
				return host.ErrInvalid
			}
			value.HideDetails = *hide
		}
		if len(metaPatch) > 0 && len(metaPatch[0]) > 0 {
			value.Meta, err = mergeConversationMeta(value.Meta, metaPatch[0])
			if err != nil {
				return err
			}
			if err := s.validateConversationMeta(ctx, tx.Client(), value); err != nil {
				return err
			}
		}
		if len(value.Meta) == 0 {
			value.Meta = json.RawMessage("{}")
		}
		value.UpdatedAt = host.Now()
		if err := tx.Conversation.UpdateOneID(conversation).SetTitle(value.Title).SetArchived(value.Archived).
			SetHideDetails(value.HideDetails).SetUpdatedAt(value.UpdatedAt).SetMeta(value.Meta).Exec(ctx); err != nil {
			return err
		}
		if err := s.recordPersonalAgentNameChange(ctx, tx, value, previous.Title); err != nil {
			return err
		}
		if previous.Title != value.Title || previous.Archived != value.Archived || previous.HideDetails != value.HideDetails ||
			(len(metaPatch) > 0 && !EqualConversationMeta(previous.Meta, value.Meta)) {
			store.MarkChangeAfterCommit(ctx, tx)
		}
		if !value.Temporary {
			s.DB.NotifyAccountActivityAfterCommit(tx, account)
		}
		return nil
	})
	if err == nil && archived != nil && *archived {
		s.Terminals.Destroy(ctx, account, conversation)
	}
	return value, err
}

func setConversationTitleFallback(ctx context.Context, tx *ent.Tx, conversation, text string, files []chatlog.MessageAttachment) error {
	line, _, _ := strings.Cut(text, "\n")
	if line == "" && len(files) > 0 {
		line = files[0].Name
	}
	if line == "" {
		return nil
	}
	count, err := tx.ConversationTitleJob.Update().Where(conversationtitlejob.ConversationIDEQ(conversation),
		conversationtitlejob.FallbackSetEQ(false)).SetFallbackSet(true).Save(ctx)
	if err != nil || count == 0 {
		return err
	}
	chars := []rune(line)
	return tx.Conversation.UpdateOneID(conversation).SetTitle(string(chars[:min(titles.ConversationTitleLimit, len(chars))])).Exec(ctx)
}

func (s *Service) Delete(ctx context.Context, account, conversation string, manager bool) error {
	return s.deleteConversation(ctx, account, conversation, manager, nil)
}

func (s *Service) DeleteConversation(ctx context.Context, account, conversation string, deleteFiles *bool) error {
	return s.deleteConversation(ctx, account, conversation, false, deleteFiles)
}

func (s *Service) deleteConversation(ctx context.Context, account, conversation string, manager bool, deleteFiles *bool) error {
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		value, err := s.lockAccountForEdit(ctx, tx, account, conversation)
		if err != nil {
			return err
		}
		if value.Kind != "ordinary" {
			return host.ErrNotOrdinary
		}
		if manager && value.Archived {
			return host.ErrArchived
		}
		if err := runevents.EnsureIdle(ctx, tx, conversation); err != nil {
			return err
		}
		if s.Blobs != nil {
			err = s.Blobs.ReleaseChatFiles(ctx, tx, account, conversation, value.Temporary || deleteFiles != nil && *deleteFiles)
			if err != nil {
				return err
			}
		}
		if deleteFiles != nil && !value.Temporary {
			if err := tx.AccountPreference.Create().SetAccountID(account).SetDeleteConversationFiles(*deleteFiles).
				OnConflictColumns(accountpreference.FieldAccountID).SetDeleteConversationFiles(*deleteFiles).Exec(ctx); err != nil {
				return err
			}
		}
		if err := cancelDelegations(ctx, s.DB, tx, conversation, "", host.StoredStatus("delegation_target_deleted", "The target chat was deleted.")); err != nil {
			return err
		}
		if err := store.DeleteConversationDeliveries(ctx, tx, conversation); err != nil {
			return err
		}
		if err := terminals.RetireWindows(ctx, tx, conversation); err != nil {
			return err
		}
		s.Suggestions.CancelSuggestionAfterCommit(tx, value.SuggestionTurnID)
		if err := tx.Conversation.DeleteOneID(conversation).Exec(ctx); err != nil {
			return err
		}
		store.MarkChangeAfterCommit(ctx, tx)
		if value.Temporary {
			if err := tx.ConversationCreateRequest.Update().Where(conversationcreaterequest.AccountIDEQ(account),
				conversationcreaterequest.ConversationIDEQ(conversation), conversationcreaterequest.TemporaryEQ(true)).
				SetTitle("").Exec(ctx); err != nil {
				return err
			}
		}
		sources, err := tx.Delegation.Query().Where(delegation.TargetIDEQ(conversation)).
			Select(delegation.FieldSourceAgentID).Strings(ctx)
		if err != nil {
			return err
		}
		seen := make(map[string]bool)
		for _, source := range sources {
			if !seen[source] {
				if err := runevents.InsertEvent(ctx, s.DB, tx, source, "", "message", ""); err != nil {
					return err
				}
				seen[source] = true
			}
		}
		s.DB.NotifyTimelineAfterCommit(tx, conversation)
		s.DB.NotifyAccountActivityAfterCommit(tx, account)
		return nil
	})
	if err == nil {
		s.Titles.CancelConversationTitle(conversation)
		s.Terminals.Destroy(ctx, account, conversation)
	}
	return err
}

func (s *Service) Send(ctx context.Context, account, conversation, text, reply, request, role string) (string, error) {
	if role == "automation" {
		c, err := s.Get(ctx, account, conversation)
		if err != nil {
			return "", err
		}
		if c.Kind == "clara" {
			return s.Enqueue(ctx, account, conversation, role, text, request)
		}
		return "", host.ErrInvalid
	}
	return s.send(ctx, account, conversation, text, reply, request, role, "", "", nil, nil, nil, false, nil, nil)
}

func (s *Service) SendChannel(ctx context.Context, account, conversation, text, request, binding, replyKey string, version []byte, files []chatlog.MessageAttachment, source *wire.InboundSource, metadata *wire.InboundMetadata) (string, error) {
	return s.send(ctx, account, conversation, text, "", request, "channel", binding, replyKey, version, files, source, false, nil, metadata)
}

func (s *Service) send(ctx context.Context, account, conversation, text, reply, request, role, binding, replyKey string, version []byte, files []chatlog.MessageAttachment, source *wire.InboundSource, approve bool, selection *composer.ModelSelection, metadata *wire.InboundMetadata) (string, error) {
	text = strings.TrimSpace(text)
	if err := chatlog.CheckInputBytes(len(text), s.Blobs.Limits().MessageBytes, "message"); err != nil {
		return "", err
	}
	if (text == "" && len(files) == 0) || len(request) > 100 {
		return "", host.ErrInvalid
	}
	if request == "" {
		request = id.New("msg")
	}
	// A client idempotency key is scoped to this conversation and sender.
	messageID := chatlog.InputMessageKey(conversation, role, request, reply, approve)
	var turn string
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		value, err := s.lockAccountAndConversation(ctx, tx, account, conversation)
		if err != nil {
			return err
		}
		if role == "clara" && value.Kind != "ordinary" {
			return host.ErrNotOrdinary
		}
		if value.Temporary && role != "user" {
			return ErrTemporaryConversation
		}
		if value.Kind == "clara" {
			if approve {
				return host.ErrNotOrdinary
			}
			cleared, err := clearedClaraInput(ctx, tx, conversation, messageID)
			if err != nil || cleared != "" {
				return err
			}
			value.PlanMode = false
		}
		if value.Archived && !approve {
			return host.ErrArchived
		}
		existing, err := tx.Message.Query().Where(message.ConversationIDEQ(conversation), message.KeyEQ(messageID)).Only(ctx)
		if err == nil {
			previous, err := chatlog.MessageBatchFiles(ctx, tx.Client(), conversation, existing)
			if err != nil {
				return err
			}
			stored, incoming := previous[existing.Key], files
			if role == "channel" {
				stored, incoming = unquotedInputFiles(stored), unquotedInputFiles(incoming)
			}
			if (!approve && existing.Body != text) || existing.ReplyTo != reply || !sameInputFiles(stored, incoming) {
				return host.ErrInvalid
			}
			if err := authorizeFrozenRecord(ctx, tx.Client(), account, existing.KnowledgeContext); err != nil {
				return err
			}
			turn = existing.TurnID
			return nil
		}
		if !ent.IsNotFound(err) {
			return err
		}
		if value.Locked {
			return host.ErrLocked
		}
		if value.GroupID != "" {
			if _, err := turnstate.ReadProject(ctx, tx.Client(), account, value.GroupID); err != nil {
				return err
			}
		}
		stopping, err := runevents.ConversationStopping(ctx, tx, conversation)
		if err != nil {
			return err
		}
		queueInput := role == "channel" && (stopping || value.QueuePaused)
		if stopping && !queueInput {
			return host.ErrBusy
		}
		allowUnconfirmedQueue := queueInput
		pendingEdit, err := PendingTurnEditExists(ctx, tx.Client(), conversation)
		if err != nil {
			return err
		}
		queueInput = queueInput || pendingEdit
		rewriting, err := tx.ContextOperation.Query().Where(runevents.ManualContextOperation(conversation)...).Exist(ctx)
		if err != nil {
			return err
		}
		deferredInput := queueInput || (rewriting && binding != "" && value.Kind == "clara")
		if rewriting && !deferredInput {
			return host.ErrBusy
		}
		if approve {
			if pendingEdit {
				return host.ErrBusy
			}
			if err := requirePendingPlan(ctx, tx, value, reply); err != nil {
				return err
			}
		}
		blocked, err := runevents.HasUnconfirmedRun(ctx, tx.Client(), conversation)
		if err != nil {
			return err
		}
		if blocked && !value.Paused && !allowUnconfirmedQueue {
			return host.ErrConfirmation
		}
		if value.Kind == conv.KindClara {
			if err := host.RequirePersonalAgent(ctx, tx.Client(), account); err != nil {
				return err
			}
		}
		if reply != "" {
			if _, err := chatlog.ReplyMessage(ctx, tx.Client(), conversation, reply); err != nil {
				return err
			}
		}
		alias := value.ModelAlias
		if selection != nil {
			alias = selection.Alias
			if s.SelectModel != nil {
				alias, err = s.SelectModel(ctx, tx, account, alias, selection.Effort)
				if err != nil {
					return err
				}
			}
			if !host.ValidRuntime(selection.RuntimeMode, value.Kind == conv.KindClara) {
				return host.ErrInvalid
			}
			if err := saveSubmittedSelection(ctx, tx, value, *selection); err != nil {
				return err
			}
			value.ReasoningEffort = selection.Effort
			value.RuntimeMode = selection.RuntimeMode
		}
		if !deferredInput {
			turn, err = runevents.ActiveRunID(ctx, tx.Client(), conversation)
		}
		steeringKey := SteeringMessageKey(value, turn, messageID)
		if !deferredInput && ent.IsNotFound(err) {
			if err := s.checkTurnQuota(ctx, tx, account); err != nil {
				return err
			}
			if selection == nil && s.SelectModel != nil {
				var selectionErr error
				alias, selectionErr = s.SelectModel(ctx, tx, account, alias, value.ReasoningEffort)
				if value.ReasoningEffort != "" && errors.Is(selectionErr, relay.ErrModel) {
					alias, selectionErr = s.SelectModel(ctx, tx, account, value.ModelAlias, "")
					if selectionErr == nil {
						value.ReasoningEffort = ""
						if err := tx.Conversation.UpdateOneID(conversation).SetReasoningEffort("").Exec(ctx); err != nil {
							return err
						}
					}
				}
				if selectionErr != nil {
					return selectionErr
				}
			}
			turn = id.New("turn")
			var planID string
			if approve {
				planID = reply
			}
			if _, err := s.createQueuedRun(ctx, tx, value, turn, alias, value.ReasoningEffort, value.PlanMode && !approve, planID); err != nil {
				return err
			}
			if approve {
				if err := PlanChanged(ctx, s.DB, tx, conversation, turn); err != nil {
					return err
				}
			}
		} else if err != nil {
			return err
		}
		if turn != "" && value.Kind == "clara" {
			tick, err := runevents.IsBackgroundTickRun(ctx, tx.Client(), turn)
			if err != nil {
				return err
			}
			if tick {
				turn, deferredInput = "", true
				queueInput = role != "channel"
			}
		}
		if deferredInput {
			if err := s.Suggestions.ClearPromptSuggestion(ctx, tx, value); err != nil {
				return err
			}
		}
		captured, err := s.captureInputFiles(ctx, tx, value, "", "", files)
		if err != nil {
			return err
		}
		attachments, err := json.Marshal(captured)
		if err != nil {
			return err
		}
		knowledgeContext, err := chatlog.ConversationKnowledgeContext(value)
		if err != nil {
			return err
		}
		recordFields, err := authorizeRecord(ctx, tx.Client(), account, knowledgeContext)
		if err != nil {
			return err
		}
		frozen, err := encodeKnowledgeContext(knowledgeContext)
		if err != nil {
			return err
		}
		createdAt := host.Now()
		create := tx.Message.Create().SetKey(messageID).SetConversationID(conversation).SetTurnID(turn).
			SetRole(role).SetReplyTo(reply).SetKnowledgeContext(frozen).SetCreatedAt(createdAt)
		if role == "user" {
			sent := composer.ModelSelection{Alias: alias, Effort: value.ReasoningEffort, RuntimeMode: value.RuntimeMode}
			if err := s.prepareUserMessage(ctx, tx, create, conversation, sent); err != nil {
				return err
			}
		}
		if source != nil {
			create.SetChannelSource(source)
		}
		incoming, err := chatlog.CreateMessageBatch(ctx, tx, create, text, captured)
		if err != nil {
			return err
		}
		if queueInput {
			mode := submission.ModeSteer
			if role == "channel" || pendingEdit {
				mode = submission.ModeQueue
			}
			item, saveErr := tx.Submission.Create().SetKey(messageID).SetConversationID(conversation).SetRole(role).
				SetBody(text).SetDraft(text).SetReplyTo(reply).SetAttachments(attachments).SetKnowledgeContext(incoming.KnowledgeContext).
				SetMode(mode).SetStatus(submission.StatusQueued).SetCreatedAt(createdAt).
				SetModelAlias(alias).SetReasoningEffort(value.ReasoningEffort).SetRuntimeMode(value.RuntimeMode).SetPlanMode(value.PlanMode).Save(ctx)
			if saveErr != nil {
				return saveErr
			}
			err = linkRecord(ctx, tx, value, item, recordFields)
		} else if deferredInput {
			err = addResidentInput(ctx, tx, incoming, "")
		} else {
			err = addRunInput(ctx, tx, incoming, turn)
		}
		if err != nil {
			return err
		}
		if binding != "" {
			channel, err := tx.ChannelBinding.Query().Where(channelbinding.IDEQ(binding), channelbinding.AccountIDEQ(account),
				channelbinding.EnabledEQ(true), channelbinding.CredentialEQ(version)).Only(ctx)
			if err != nil {
				return err
			}
			if err := tx.Message.Update().Where(chatlog.MessageBatchRows(messageID)).SetChannelID(binding).SetChannelLabel(string(channel.Platform) + " · " + channel.Peer).Exec(ctx); err != nil {
				return err
			}
			input := tx.ChannelInput.Create().SetMessageID(incoming.ID).SetBindingID(binding).SetReplyKey(replyKey)
			if metadata != nil {
				input.SetMetadata(metadata)
			}
			if err := input.Exec(ctx); err != nil {
				return err
			}
		}
		if err := setConversationTitleFallback(ctx, tx, conversation, text, files); err != nil {
			return err
		}
		if queueInput {
			return runevents.QueueChanged(ctx, s.DB, tx, conversation)
		}
		if err := tx.Conversation.UpdateOneID(conversation).SetUpdatedAt(host.Now()).Exec(ctx); err != nil {
			return err
		}
		if !value.Temporary {
			s.DB.NotifyAccountActivityAfterCommit(tx, account)
		}
		return runevents.InsertEvent(ctx, s.DB, tx, conversation, turn, "message", steeringKey)
	})
	if err == nil {
		s.Log.DebugContext(logging.WithRunID(ctx, turn), "agent message accepted", "conversation_id", conversation)
		s.Signal()
	}
	return turn, err
}

const UserStopEvent = "turn.user_stop"

func (s *Service) Stop(ctx context.Context, account, conversation string, manager bool, expected ...string) error {
	var stopping turnstate.Job
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		c, err := s.lockAccountForEdit(ctx, tx, account, conversation)
		if err != nil {
			return err
		}
		if manager && c.Kind != "ordinary" {
			return host.ErrNotOrdinary
		}
		if c.Archived {
			return host.ErrArchived
		}
		activeRun, err := tx.Run.Query().Where(run.ConversationIDEQ(conversation), runevents.ActiveRunState(), run.BackgroundTickEQ(false)).
			Select(run.FieldID, run.FieldState, run.FieldPlanID).Only(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if len(expected) > 0 && expected[0] != "" && expected[0] != activeRun.ID {
			return nil
		}
		j := turnstate.Job{
			Identity: turnstate.Identity{Turn: activeRun.ID, Conversation: conversation, Account: account, Kind: string(c.Kind), PlanID: activeRun.PlanID},
		}
		if activeRun.State != run.StateStopping {
			store.MarkChangeAfterCommit(ctx, tx)
			if !manager {
				if err := returnQueuedInputs(ctx, tx, conversation); err != nil {
					return err
				}
			}
			if !manager && c.Kind == conv.KindOrdinary {
				if err := runevents.InsertEvent(ctx, s.DB, tx, conversation, j.Turn, UserStopEvent, ""); err != nil {
					return err
				}
			}
		}
		if activeRun.State == run.StateQueued {
			return s.stopQueuedTurn(ctx, tx, j)
		}
		stopping = j
		return s.BeginTurnStop(ctx, tx, j, activeRun.State)
	})
	if err == nil && stopping.Turn != "" {
		s.Scheduler.CancelStoppingTurn(stopping.Identity)
	}
	return err
}

func (s *Service) stopQueuedTurn(ctx context.Context, tx *ent.Tx, j turnstate.Job) error {
	if err := tx.Conversation.UpdateOneID(j.Conversation).SetQueuePaused(true).Exec(ctx); err != nil {
		return err
	}
	if err := tx.Run.UpdateOneID(j.Turn).SetState(run.StateStopped).SetFinishedAt(host.Now()).Exec(ctx); err != nil {
		return err
	}
	if err := FinishPlanRun(ctx, s.DB, tx, &ent.Run{ID: j.Turn, ConversationID: j.Conversation, PlanID: j.PlanID}, &checkpoint.State{}, string(run.StateStopped)); err != nil {
		return err
	}
	if err := FinishDelegations(ctx, s.DB, tx, j.Turn, "stopped", "", "", 0); err != nil {
		return err
	}
	if err := ReleaseInputs(ctx, s.DB, tx, j); err != nil {
		return err
	}
	return runevents.InsertEvent(ctx, s.DB, tx, j.Conversation, j.Turn, "state", "stopped")
}

func (s *Service) BeginTurnStop(ctx context.Context, tx *ent.Tx, j turnstate.Job, state run.State) error {
	if state == run.StateStopping {
		return nil
	}
	if err := tx.Conversation.UpdateOneID(j.Conversation).SetQueuePaused(true).Exec(ctx); err != nil {
		return err
	}
	if err := tx.Run.UpdateOneID(j.Turn).SetState(run.StateStopping).Exec(ctx); err != nil {
		return err
	}
	if err := checkpoint.CheckpointPlanClock(ctx, tx, j, host.Now(), true); err != nil {
		return err
	}
	count, err := tx.ContextOperation.Update().Where(contextoperation.ConversationIDEQ(j.Conversation), contextoperation.TurnIDEQ(j.Turn),
		contextoperation.StateEQ(contextoperation.StateRunning)).SetState(contextoperation.StateStopping).Save(ctx)
	if err != nil {
		return err
	}
	if count != 0 {
		if err := runevents.InsertEvent(ctx, s.DB, tx, j.Conversation, j.Turn, compaction.ContextOperationEvent, ""); err != nil {
			return err
		}
	}
	if err := runevents.QueueChanged(ctx, s.DB, tx, j.Conversation); err != nil {
		return err
	}
	return runevents.InsertEvent(ctx, s.DB, tx, j.Conversation, j.Turn, "state", string(run.StateStopping))
}

// The caller holds the conversation lock.
func (s *Service) createQueuedRun(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, key, alias, effort string, plan bool, tracked ...string) (*ent.Run, error) {
	if err := s.Suggestions.ClearPromptSuggestion(ctx, tx, chat); err != nil {
		return nil, err
	}
	sequence, err := runevents.NextRunSequence(ctx, tx, chat)
	if err != nil {
		return nil, err
	}
	var planID string
	if len(tracked) > 0 {
		planID = tracked[0]
	}
	if planID != "" {
		if err := bindPlanRun(ctx, tx, chat, planID, key); err != nil {
			return nil, err
		}
	} else if plan && chat.Kind == conv.KindOrdinary {
		if _, err := DiscardPendingPlans(ctx, tx, chat.ID); err != nil {
			return nil, err
		}
		if err := tx.ConversationPlan.Update().Where(conversationplan.ConversationIDEQ(chat.ID), conversationplan.StateEQ(checkpoint.PlanRunning)).
			SetState(checkpoint.PlanPaused).SetRunningSince(0).Exec(ctx); err != nil {
			return nil, err
		}
	}
	return tx.Run.Create().SetID(key).SetConversationID(chat.ID).SetKind(run.Kind(chat.Kind)).SetSequence(sequence).
		SetState(run.StateQueued).SetStartedAt(host.Now()).SetModelAlias(alias).SetReasoningEffort(effort).SetRuntimeMode(chat.RuntimeMode).SetPlanMode(plan).SetPlanID(planID).Save(ctx)
}

func (s *Service) ConfirmInterrupted(ctx context.Context, account, conversation, turn string) error {
	return s.ConfirmInterruptedAt(ctx, account, conversation, turn, nil)
}

func (s *Service) ConfirmInterruptedAt(ctx context.Context, account, conversation, turn string, sequence *int64) error {
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		value, err := runevents.MutableConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		// A continued turn keeps its ID but starts a new execution.
		if sequence != nil {
			latest, err := tx.Event.Query().Where(event.ConversationIDEQ(conversation), event.TurnIDEQ(turn),
				event.KindEQ("state"), event.BodyEQ("running")).Order(ent.Desc(event.FieldID)).FirstID(ctx)
			if err != nil && !ent.IsNotFound(err) {
				return err
			}
			if *sequence != latest {
				return apperror.Wrap(host.ErrBusy, "interruption_changed", "Review the current interruption before confirming", nil)
			}
		}
		row, err := tx.Run.Query().Where(run.IDEQ(turn), run.ConversationIDEQ(conversation), run.KindEQ(run.Kind(value.Kind)),
			run.StateEQ(run.StateInterrupted)).Select(run.FieldAcknowledged).Only(ctx)
		if err != nil || row.Acknowledged {
			return err
		}
		if err := tx.Run.UpdateOneID(turn).SetAcknowledged(true).Exec(ctx); err != nil {
			return err
		}
		s.DB.NotifyAccountActivityAfterCommit(tx, account)
		return runevents.InsertEvent(ctx, s.DB, tx, conversation, turn, "state", "interrupted")
	})
	if err == nil {
		s.Signal()
	}
	return err
}

func (s *Service) lockAccountForEdit(ctx context.Context, tx *ent.Tx, account, conversation string) (*ent.Conversation, error) {
	if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
		return nil, err
	}
	return runevents.MutableConversation(ctx, s.DB, tx, account, conversation)
}

func (s *Service) lockAccountAndConversation(ctx context.Context, tx *ent.Tx, account, conversation string) (*ent.Conversation, error) {
	if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
		return nil, err
	}
	return runevents.LockOwnedConversation(ctx, s.DB, tx, account, conversation)
}

func (s *Service) checkTurnQuota(ctx context.Context, tx *ent.Tx, account string) error {
	if limit := s.Limits().QuotaConcurrentTurns; limit > 0 {
		count, err := runevents.ActiveRunCount(ctx, tx.Client(), account)
		if err != nil {
			return err
		}
		if count >= limit {
			return host.ErrBusy
		}
	}
	return nil
}
