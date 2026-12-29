package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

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
	"clara/ent/cloud/predicate"
	"clara/ent/cloud/questionwait"
	"clara/ent/cloud/run"
	"clara/ent/cloud/submission"
	"clara/internal/apperror"
	"clara/internal/billing"
	"clara/internal/blob"
	"clara/internal/calendar"
	"clara/internal/channel/wire"
	"clara/internal/device"
	"clara/internal/knowledge"
	"clara/internal/logging"
	"clara/internal/relay"
	"clara/internal/runtimesettings"
	"clara/internal/secret"
	store "clara/internal/store/cloud"
	"clara/internal/toolchannel"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/util/id"
	entsql "entgo.io/ent/dialect/sql"
)

var (
	ErrPersonalAgent = apperror.New("personal_agent_unavailable", "The current plan does not include the personal Agent")
	ErrConfirmation  = apperror.New("operation_confirmation_required", "Review the interrupted operation and confirm before continuing")
	ErrInvalid       = errors.New("invalid request")
	ErrArchived      = errors.New("conversation is archived")
	ErrLocked        = apperror.New("conversation_locked", "Unlock this chat first")
	ErrBusy          = errors.New("conversation has an active turn")
	ErrNotOrdinary   = errors.New("operation requires an ordinary conversation")
	ErrStalePlan     = apperror.New("plan_stale", "This plan is stale. Approve the latest plan in this chat.")
)

type Service struct {
	terminals             terminalSessions
	Settings              *runtimesettings.Store
	Clara                 *ResidentRuntime
	AutomationSecrets     *secret.Box
	ImageReferenceSecrets *secret.Box
	ResolveModel          func(context.Context, string, string, string) (model.LanguageModel, error)
	SelectModel           func(context.Context, *ent.Tx, string, string, string) (string, error)
	ListModels            func(context.Context, string) ([]relay.Model, string, error)
	ChannelTyping         func(context.Context, string, string)
	AwaitChannelDelivery  func(context.Context, string, string, string) string
	QuotaConcurrentTurns  int
	runningConversations  map[string]bool
	ToolChannels          *toolchannel.Service
	DB                    *store.Store
	Blobs                 *blob.Store
	Calendar              *calendar.Service
	Knowledge             *knowledge.Service
	Devices               *device.Service
	Model                 model.LanguageModel
	MaxTurns              int
	Log                   *slog.Logger
	wake                  chan struct{}
	tickWake              chan struct{}
	titleWake             chan struct{}
	mu                    sync.Mutex
	active                map[string]context.CancelFunc
	activeAccounts        map[string]string
	stoppingTurns         map[string]job
	stoppingContexts      map[string]string
	workers               sync.WaitGroup
	contextCancels        map[string]context.CancelFunc
	contextWorkers        sync.WaitGroup
	contextClosing        bool
	summaries             map[string]*conversationSummary
	titleConversation     string
	titleCancel           context.CancelFunc
	suggestionCancels     map[string]context.CancelFunc
}

func New(database *store.Store, blobs *blob.Store, devices *device.Service, language model.LanguageModel, limit int, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	s := &Service{DB: database, Blobs: blobs, Devices: devices, Model: language, MaxTurns: limit, Log: logger,
		wake: make(chan struct{}, 1), active: make(map[string]context.CancelFunc), activeAccounts: make(map[string]string), runningConversations: make(map[string]bool)}
	s.titleWake = make(chan struct{}, 1)
	s.tickWake = make(chan struct{}, 1)
	s.Clara = &ResidentRuntime{service: s, wake: make(chan struct{}, 1)}
	s.contextCancels = make(map[string]context.CancelFunc)
	s.suggestionCancels = make(map[string]context.CancelFunc)
	s.stoppingTurns = make(map[string]job)
	s.stoppingContexts = make(map[string]string)
	return s
}

func (s *Service) Limits() runtimesettings.Agent {
	if s.Settings != nil {
		return s.Settings.Agent()
	}
	limits := runtimesettings.Defaults().Agent
	limits.MaxConcurrentTurns = s.MaxTurns
	limits.QuotaConcurrentTurns = s.QuotaConcurrentTurns
	return limits
}

func (s *Service) NotifyLimitsChanged() {
	s.signal()
	s.signalAgentTick()
}

func (s *Service) signal() {
	select {
	case s.Clara.wake <- struct{}{}:
	default:
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	select {
	case s.titleWake <- struct{}{}:
	default:
	}
}

func now() int64 { return time.Now().UnixMilli() }

func (s *Service) Get(ctx context.Context, account, conversation string) (*ent.Conversation, error) {
	return ownedConversation(ctx, s.DB.Client, account, conversation)
}

func ownedConversation(ctx context.Context, client *ent.Client, account, conversation string) (*ent.Conversation, error) {
	return client.Conversation.Query().Where(conv.AccountIDEQ(account), conv.IDEQ(conversation)).Only(ctx)
}

func (s *Service) Create(ctx context.Context, account, title string, clara bool) (*ent.Conversation, error) {
	return s.CreateInProject(ctx, account, title, clara, "", "")
}

func (s *Service) CreateInProject(ctx context.Context, account, title string, clara bool, project, request string, meta ...json.RawMessage) (*ent.Conversation, error) {
	return s.createConversation(ctx, account, title, "", clara, project, request, false, ModelSelection{}, ConversationCreationOptions{}, meta...)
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
	return s.createConversation(ctx, account, title, fallback, clara, project, request, temporary, ModelSelection{}, initial, meta)
}

func sameOptionalBool(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func (s *Service) createConversation(ctx context.Context, account, title, fallback string, clara bool, project, request string, temporary bool, selection ModelSelection, options ConversationCreationOptions, metadata ...json.RawMessage) (*ent.Conversation, error) {
	var rawMeta json.RawMessage
	if len(metadata) > 0 {
		rawMeta = metadata[0]
	}
	meta, err := normalizeConversationMeta(rawMeta)
	if err != nil {
		return nil, err
	}
	if clara && !equalConversationMeta(meta, nil) {
		return nil, ErrInvalid
	}
	if (clara && (project != "" || request != "" || temporary || options.PlanMode != nil)) ||
		(temporary && project != "") || (!temporary && options.TemporaryPersonalization != nil) || len(request) > 128 {
		return nil, ErrInvalid
	}
	if !validRuntime(selection.RuntimeMode, clara) {
		return nil, ErrInvalid
	}
	if selection.Alias == "" && selection.Effort != "" {
		return nil, apperror.Wrap(ErrInvalid, "reasoning_model_required", "model_alias is required when reasoning_effort is set", nil)
	}
	kind, avatar := conv.KindOrdinary, ""
	fallback = strings.TrimSpace(fallback)
	if fallback == "" {
		fallback = "New chat"
	}
	if clara {
		kind, fallback = conv.KindClara, DefaultPersonalAgentName
		avatar = claraFaceAvatar
	}
	title = strings.TrimSpace(title)
	automaticTitle := !clara && title == ""
	if title == "" {
		title = fallback
	}
	if len([]rune(title)) > 120 {
		return nil, ErrInvalid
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
					!sameOptionalBool(record.TemporaryPersonalization, options.TemporaryPersonalization) || !equalConversationMeta(record.Meta, meta) {
					return ErrInvalid
				}
				value, err = ownedConversation(ctx, tx.Client(), account, record.ConversationID)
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
			if err := RequirePersonalAgent(ctx, tx.Client(), account); err != nil {
				return err
			}
		}
		if project != "" {
			if _, err := readProject(ctx, tx.Client(), account, project); err != nil {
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
		SetGroupID(project).SetUpdatedAt(now()).SetCwd("local:///mnt").SetManualOrder(order - 1)
	if kind == conv.KindOrdinary {
		settings, err := readComposerSettings(ctx, tx.Client(), account)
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

type composerSettings struct {
	DefaultPlanMode           bool `json:"defaultPlanMode"`
	DisablePlanModeOnApproval bool `json:"disablePlanModeOnApproval"`
	PromptSuggestions         bool `json:"promptSuggestions"`
}

func readComposerSettings(ctx context.Context, client *ent.Client, account string) (composerSettings, error) {
	settings := composerSettings{DefaultPlanMode: true, DisablePlanModeOnApproval: true, PromptSuggestions: true}
	row, err := client.AccountPreference.Query().Where(accountpreference.AccountIDEQ(account)).Select(accountpreference.FieldComposer).Only(ctx)
	if ent.IsNotFound(err) {
		return settings, nil
	}
	if err != nil {
		return settings, err
	}
	if len(row.Composer) != 0 {
		err = json.Unmarshal(row.Composer, &settings)
	}
	return settings, err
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
		value, err = mutableConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if manager && value.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if manager && value.Archived && (archived == nil || *archived || title != nil) {
			return ErrArchived
		}
		previous := *value
		if title != nil {
			value.Title = strings.TrimSpace(*title)
			if value.Title == "" || len([]rune(value.Title)) > 120 {
				return ErrInvalid
			}
			if err := cancelConversationTitleJob(ctx, s.DB, tx, conversation); err != nil {
				return err
			}
		}
		if archived != nil {
			if value.Kind != "ordinary" {
				return ErrNotOrdinary
			}
			if value.Temporary {
				return ErrTemporaryConversation
			}
			if *archived {
				if err := retireWindows(ctx, tx, conversation); err != nil {
					return err
				}
				if err := ensureIdle(ctx, tx, conversation); err != nil {
					return err
				}
				if err := cancelDelegations(ctx, s.DB, tx, conversation, "", storedStatus("delegation_target_archived", "The target chat was archived.")); err != nil {
					return err
				}
			}
			value.Archived = *archived
		}
		if hide != nil {
			if value.Kind != "clara" {
				return ErrInvalid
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
		value.UpdatedAt = now()
		if err := tx.Conversation.UpdateOneID(conversation).SetTitle(value.Title).SetArchived(value.Archived).
			SetHideDetails(value.HideDetails).SetUpdatedAt(value.UpdatedAt).SetMeta(value.Meta).Exec(ctx); err != nil {
			return err
		}
		if err := s.recordPersonalAgentNameChange(ctx, tx, value, previous.Title); err != nil {
			return err
		}
		if previous.Title != value.Title || previous.Archived != value.Archived || previous.HideDetails != value.HideDetails ||
			(len(metaPatch) > 0 && !equalConversationMeta(previous.Meta, value.Meta)) {
			store.MarkChangeAfterCommit(ctx, tx)
		}
		if !value.Temporary {
			s.DB.NotifyAccountActivityAfterCommit(tx, account)
		}
		return nil
	})
	if err == nil && archived != nil && *archived {
		s.destroyTerminals(ctx, account, conversation)
	}
	return value, err
}

func setConversationTitleFallback(ctx context.Context, tx *ent.Tx, conversation, text string, files []MessageAttachment) error {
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
	return tx.Conversation.UpdateOneID(conversation).SetTitle(string(chars[:min(conversationTitleLimit, len(chars))])).Exec(ctx)
}

func flag(value bool) int64 {
	if value {
		return 1
	}
	return 0
}

func conversationBusy() predicate.Conversation {
	return conv.Or(
		conv.HasRunsWith(activeRunState()),
		conv.HasContextOperationsWith(activeContextOperationState()),
		conv.HasSubmissionsWith(submission.StatusEQ(submission.StatusPendingEdit)),
	)
}

func ensureIdle(ctx context.Context, tx *ent.Tx, conversation string) error {
	exists, err := tx.Conversation.Query().Where(conv.IDEQ(conversation), conversationBusy()).Exist(ctx)
	if err == nil && exists {
		return ErrBusy
	}
	return err
}

func (s *Service) Delete(ctx context.Context, account, conversation string, manager bool) error {
	return s.deleteConversation(ctx, account, conversation, manager, nil)
}

func (s *Service) DeleteConversation(ctx context.Context, account, conversation string, deleteFiles *bool) error {
	return s.deleteConversation(ctx, account, conversation, false, deleteFiles)
}

func (s *Service) deleteConversation(ctx context.Context, account, conversation string, manager bool, deleteFiles *bool) error {
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		value, err := mutableConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if value.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if manager && value.Archived {
			return ErrArchived
		}
		if err := ensureIdle(ctx, tx, conversation); err != nil {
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
		if err := cancelDelegations(ctx, s.DB, tx, conversation, "", storedStatus("delegation_target_deleted", "The target chat was deleted.")); err != nil {
			return err
		}
		if err := store.DeleteConversationDeliveries(ctx, tx, conversation); err != nil {
			return err
		}
		if err := retireWindows(ctx, tx, conversation); err != nil {
			return err
		}
		s.cancelSuggestionAfterCommit(tx, value.SuggestionTurnID)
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
				if err := insertEvent(ctx, s.DB, tx, source, "", "message", ""); err != nil {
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
		s.cancelConversationTitle(conversation)
		s.destroyTerminals(ctx, account, conversation)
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
			return s.Clara.Enqueue(ctx, account, conversation, role, text, request)
		}
		return "", ErrInvalid
	}
	return s.send(ctx, account, conversation, text, reply, request, role, "", "", nil, nil, nil, false, nil, nil)
}

type MessageAttachment struct {
	LinkID     string              `json:"-"`
	Path       string              `json:"path"`
	Name       string              `json:"name"`
	SourcePath string              `json:"source_path,omitempty"`
	MIME       string              `json:"mime,omitempty"`
	Directory  bool                `json:"directory,omitempty"`
	Quoted     bool                `json:"quoted,omitempty"`
	SendType   wire.AttachmentType `json:"send_type,omitempty"`
}

func (s *Service) SendChannel(ctx context.Context, account, conversation, text, request, binding, replyKey string, version []byte, files []MessageAttachment, source *wire.InboundSource, metadata *wire.InboundMetadata) (string, error) {
	return s.send(ctx, account, conversation, text, "", request, "channel", binding, replyKey, version, files, source, false, nil, metadata)
}

func (s *Service) send(ctx context.Context, account, conversation, text, reply, request, role, binding, replyKey string, version []byte, files []MessageAttachment, source *wire.InboundSource, approve bool, selection *ModelSelection, metadata *wire.InboundMetadata) (string, error) {
	text = strings.TrimSpace(text)
	if err := checkInputBytes(len(text), s.Blobs.Limits().MessageBytes, "message"); err != nil {
		return "", err
	}
	if (text == "" && len(files) == 0) || len(request) > 100 {
		return "", ErrInvalid
	}
	if request == "" {
		request = id.New("msg")
	}
	// A client idempotency key is scoped to this conversation and sender.
	messageID := inputMessageKey(conversation, role, request, reply, approve)
	var turn string
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		value, err := lockOwnedConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if role == "clara" && value.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if value.Temporary && role != "user" {
			return ErrTemporaryConversation
		}
		if value.Kind == "clara" {
			if approve {
				return ErrNotOrdinary
			}
			cleared, err := clearedClaraInput(ctx, tx, conversation, messageID)
			if err != nil || cleared != "" {
				return err
			}
			value.PlanMode = false
		}
		if value.Archived && !approve {
			return ErrArchived
		}
		existing, err := tx.Message.Query().Where(message.ConversationIDEQ(conversation), message.KeyEQ(messageID)).Only(ctx)
		if err == nil {
			previous, err := messageBatchFiles(ctx, tx.Client(), conversation, existing)
			if err != nil {
				return err
			}
			stored, incoming := previous[existing.Key], files
			if role == "channel" {
				stored, incoming = unquotedInputFiles(stored), unquotedInputFiles(incoming)
			}
			if (!approve && existing.Body != text) || existing.ReplyTo != reply || !sameInputFiles(stored, incoming) {
				return ErrInvalid
			}
			turn = existing.TurnID
			return nil
		}
		if !ent.IsNotFound(err) {
			return err
		}
		if value.Locked {
			return ErrLocked
		}
		if value.GroupID != "" {
			if _, err := readProject(ctx, tx.Client(), account, value.GroupID); err != nil {
				return err
			}
		}
		stopping, err := conversationStopping(ctx, tx, conversation)
		if err != nil {
			return err
		}
		queueInput := role == "channel" && (stopping || value.QueuePaused)
		if stopping && !queueInput {
			return ErrBusy
		}
		allowUnconfirmedQueue := queueInput
		pendingEdit, err := pendingTurnEditExists(ctx, tx.Client(), conversation)
		if err != nil {
			return err
		}
		queueInput = queueInput || pendingEdit
		rewriting, err := tx.ContextOperation.Query().Where(manualContextOperation(conversation)...).Exist(ctx)
		if err != nil {
			return err
		}
		deferredInput := queueInput || (rewriting && binding != "" && value.Kind == "clara")
		if rewriting && !deferredInput {
			return ErrBusy
		}
		if approve {
			if pendingEdit {
				return ErrBusy
			}
			if err := requirePendingPlan(ctx, tx, value, reply); err != nil {
				return err
			}
		}
		blocked, err := hasUnconfirmedRun(ctx, tx.Client(), conversation)
		if err != nil {
			return err
		}
		if blocked && !value.Paused && !allowUnconfirmedQueue {
			return ErrConfirmation
		}
		if value.Kind == conv.KindClara {
			if err := RequirePersonalAgent(ctx, tx.Client(), account); err != nil {
				return err
			}
		}
		if reply != "" {
			if _, err := replyMessage(ctx, tx.Client(), conversation, reply); err != nil {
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
			if !validRuntime(selection.RuntimeMode, value.Kind == conv.KindClara) {
				return ErrInvalid
			}
			if err := saveSubmittedSelection(ctx, tx, value, *selection); err != nil {
				return err
			}
			value.ReasoningEffort = selection.Effort
			value.RuntimeMode = selection.RuntimeMode
		}
		if !deferredInput {
			turn, err = activeRunID(ctx, tx.Client(), conversation)
		}
		steeringKey := steeringMessageKey(value, turn, messageID)
		if !deferredInput && ent.IsNotFound(err) {
			if limit := s.Limits().QuotaConcurrentTurns; limit > 0 {
				active, err := activeRunCount(ctx, tx.Client(), account)
				if err != nil {
					return err
				}
				if active >= limit {
					return ErrBusy
				}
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
				if err := planChanged(ctx, s.DB, tx, conversation, turn); err != nil {
					return err
				}
			}
		} else if err != nil {
			return err
		}
		if turn != "" && value.Kind == "clara" {
			tick, err := isBackgroundTickRun(ctx, tx.Client(), turn)
			if err != nil {
				return err
			}
			if tick {
				turn, deferredInput = "", true
				queueInput = role != "channel"
			}
		}
		if deferredInput {
			if err := s.clearPromptSuggestion(ctx, tx, value); err != nil {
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
		knowledgeContext, err := ConversationKnowledgeContext(value)
		if err != nil {
			return err
		}
		createdAt := now()
		create := tx.Message.Create().SetKey(messageID).SetConversationID(conversation).SetTurnID(turn).
			SetRole(role).SetReplyTo(reply).SetKnowledgeContext(encodeKnowledgeContext(knowledgeContext)).SetCreatedAt(createdAt)
		if role == "user" {
			sent := ModelSelection{Alias: alias, Effort: value.ReasoningEffort, RuntimeMode: value.RuntimeMode}
			if err := s.prepareUserMessage(ctx, tx, create, conversation, sent); err != nil {
				return err
			}
		}
		if source != nil {
			create.SetChannelSource(source)
		}
		incoming, err := createMessageBatch(ctx, tx, create, text, captured)
		if err != nil {
			return err
		}
		if queueInput {
			mode := submission.ModeSteer
			if role == "channel" || pendingEdit {
				mode = submission.ModeQueue
			}
			err = tx.Submission.Create().SetKey(messageID).SetConversationID(conversation).SetRole(role).
				SetBody(text).SetDraft(text).SetReplyTo(reply).SetAttachments(attachments).SetKnowledgeContext(incoming.KnowledgeContext).
				SetMode(mode).SetStatus(submission.StatusQueued).SetCreatedAt(createdAt).
				SetModelAlias(alias).SetReasoningEffort(value.ReasoningEffort).SetRuntimeMode(value.RuntimeMode).SetPlanMode(value.PlanMode).Exec(ctx)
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
			if err := tx.Message.Update().Where(messageBatchRows(messageID)).SetChannelID(binding).SetChannelLabel(string(channel.Platform) + " · " + channel.Peer).Exec(ctx); err != nil {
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
			return queueChanged(ctx, s.DB, tx, conversation)
		}
		if err := tx.Conversation.UpdateOneID(conversation).SetUpdatedAt(now()).Exec(ctx); err != nil {
			return err
		}
		if !value.Temporary {
			s.DB.NotifyAccountActivityAfterCommit(tx, account)
		}
		return insertEvent(ctx, s.DB, tx, conversation, turn, "message", steeringKey)
	})
	if err == nil {
		s.Log.DebugContext(logging.WithRunID(ctx, turn), "agent message accepted", "conversation_id", conversation)
		s.signal()
	}
	return turn, err
}

const UserStopEvent = "turn.user_stop"

func (s *Service) Stop(ctx context.Context, account, conversation string, manager bool, expected ...string) error {
	var stopping job
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		c, err := mutableConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if manager && c.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if c.Archived {
			return ErrArchived
		}
		activeRun, err := tx.Run.Query().Where(run.ConversationIDEQ(conversation), activeRunState(), run.BackgroundTickEQ(false)).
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
		j := job{turn: activeRun.ID, conversation: conversation, account: account, kind: string(c.Kind), planID: activeRun.PlanID}
		if activeRun.State != run.StateStopping {
			store.MarkChangeAfterCommit(ctx, tx)
			if !manager {
				if err := returnQueuedInputs(ctx, tx, conversation); err != nil {
					return err
				}
			}
			if !manager && c.Kind == conv.KindOrdinary {
				if err := insertEvent(ctx, s.DB, tx, conversation, j.turn, UserStopEvent, ""); err != nil {
					return err
				}
			}
		}
		if activeRun.State == run.StateQueued {
			return s.stopQueuedTurn(ctx, tx, j)
		}
		stopping = j
		return s.beginTurnStop(ctx, tx, j, activeRun.State)
	})
	if err == nil && stopping.turn != "" {
		s.cancelStoppingTurn(stopping)
	}
	return err
}

func (s *Service) stopQueuedTurn(ctx context.Context, tx *ent.Tx, j job) error {
	if err := tx.Conversation.UpdateOneID(j.conversation).SetQueuePaused(true).Exec(ctx); err != nil {
		return err
	}
	if err := tx.Run.UpdateOneID(j.turn).SetState(run.StateStopped).SetFinishedAt(now()).Exec(ctx); err != nil {
		return err
	}
	if err := finishPlanRun(ctx, s.DB, tx, &ent.Run{ID: j.turn, ConversationID: j.conversation, PlanID: j.planID}, &checkpoint{}, string(run.StateStopped)); err != nil {
		return err
	}
	if err := finishDelegations(ctx, s.DB, tx, j.turn, "stopped", "", "", 0); err != nil {
		return err
	}
	if err := releaseInputs(ctx, s.DB, tx, j); err != nil {
		return err
	}
	return insertEvent(ctx, s.DB, tx, j.conversation, j.turn, "state", "stopped")
}

func (s *Service) beginTurnStop(ctx context.Context, tx *ent.Tx, j job, state run.State) error {
	if state == run.StateStopping {
		return nil
	}
	if err := tx.Conversation.UpdateOneID(j.conversation).SetQueuePaused(true).Exec(ctx); err != nil {
		return err
	}
	if err := tx.Run.UpdateOneID(j.turn).SetState(run.StateStopping).Exec(ctx); err != nil {
		return err
	}
	if err := checkpointPlanClock(ctx, tx, j, now(), true); err != nil {
		return err
	}
	count, err := tx.ContextOperation.Update().Where(contextoperation.ConversationIDEQ(j.conversation), contextoperation.TurnIDEQ(j.turn),
		contextoperation.StateEQ(contextoperation.StateRunning)).SetState(contextoperation.StateStopping).Save(ctx)
	if err != nil {
		return err
	}
	if count != 0 {
		if err := insertEvent(ctx, s.DB, tx, j.conversation, j.turn, contextOperationEvent, ""); err != nil {
			return err
		}
	}
	if err := queueChanged(ctx, s.DB, tx, j.conversation); err != nil {
		return err
	}
	return insertEvent(ctx, s.DB, tx, j.conversation, j.turn, "state", string(run.StateStopping))
}

func (s *Service) cancelStoppingTurn(j job) {
	s.mu.Lock()
	s.stoppingTurns[j.turn] = j
	cancel := s.active[j.turn]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	} else {
		s.settleStoppingTurn(j)
	}
}

func (s *Service) settleStoppingTurn(j job) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wait := time.AfterFunc(5*time.Second, cancel)
	defer wait.Stop()
	if err := s.finalizeStoppedTurn(ctx, j, wait); err != nil {
		s.Log.ErrorContext(logging.WithRunID(ctx, j.turn), "agent stop finalization failed", "conversation_id", j.conversation, "error_type", fmt.Sprintf("%T", err))
		return
	}
	s.mu.Lock()
	delete(s.stoppingTurns, j.turn)
	s.mu.Unlock()
	s.signal()
}

func (s *Service) finalizeStoppedTurn(ctx context.Context, j job, wait *time.Timer) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, j.account); err != nil {
			return ent.MaskNotFound(err)
		}
		if _, err := lockOwnedConversation(ctx, s.DB, tx, j.account, j.conversation); err != nil {
			return ent.MaskNotFound(err)
		}
		// Bound lock contention, but let a large checkpoint finish once we own the conversation.
		if wait != nil {
			wait.Stop()
		}
		current, err := tx.Run.Query().Where(run.IDEQ(j.turn), run.ConversationIDEQ(j.conversation), run.StateEQ(run.StateStopping)).Only(ctx)
		if err != nil {
			return ent.MaskNotFound(err)
		}
		return s.finishStoppedTurn(ctx, tx, j, current)
	})
}

func (s *Service) RecoverStoppingTurns(ctx context.Context) error {
	rows, err := s.DB.Run.Query().Where(run.StateEQ(run.StateStopping)).WithConversation().All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		j := job{turn: row.ID, conversation: row.ConversationID, account: row.Edges.Conversation.AccountID, kind: string(row.Kind)}
		if err := s.finalizeStoppedTurn(ctx, j, nil); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) retryStoppingWork() {
	s.mu.Lock()
	var ready []job
	for turn, j := range s.stoppingTurns {
		if s.active[turn] == nil {
			ready = append(ready, j)
		}
	}
	readyContexts := make(map[string]string)
	for operation, conversation := range s.stoppingContexts {
		if s.contextCancels[operation] == nil {
			readyContexts[operation] = conversation
		}
	}
	s.mu.Unlock()
	for _, j := range ready {
		s.settleStoppingTurn(j)
	}
	for operation, conversation := range readyContexts {
		s.settleStoppingContext(conversation, operation)
	}
}

func insertEvent(ctx context.Context, db *store.Store, tx *ent.Tx, conversation, turn, kind, body string) error {
	if kind == "team" {
		var record tool.TaskEvent
		if json.Unmarshal([]byte(body), &record) == nil && record.At != 0 {
			if err := tx.Event.Create().SetConversationID(conversation).SetTurnID(turn).SetTaskID(record.ID).
				SetKind("team.detail").SetBody(body).SetCreatedAt(record.At).Exec(ctx); err != nil {
				return err
			}
			summary, visible := record.Summary()
			if !visible {
				return nil
			}
			body = promptJSON(summary)
		}
	}
	_, err := db.AppendTimeline(ctx, tx, store.TimelineEvent{
		ConversationID: conversation, TurnID: turn, Kind: kind, Body: body, CreatedAt: now(),
	})
	return err
}

func (s *Service) Emit(ctx context.Context, conversation, turn, kind, body string) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		return insertEvent(ctx, s.DB, tx, conversation, turn, kind, body)
	})
}

func (s *Service) emitRunning(ctx context.Context, j job, kind, body string) error {
	if j.tick != nil {
		return ctx.Err()
	}
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockConversation(ctx, tx, j.conversation); err != nil {
			return ent.MaskNotFound(err)
		}
		states := run.StateEQ(run.StateRunning)
		if kind == "tool.output" {
			states = run.StateIn(run.StateRunning, run.StateStopping)
		}
		running, err := tx.Run.Query().Where(run.IDEQ(j.turn), run.ConversationIDEQ(j.conversation), states).Exist(ctx)
		if err != nil || !running {
			return err
		}
		return insertEvent(ctx, s.DB, tx, j.conversation, j.turn, kind, body)
	})
}

func activeRunState() predicate.Run {
	return run.StateIn(run.StateQueued, run.StateRunning, run.StateStopping)
}

func dispatchableRunState() predicate.Run {
	return run.StateIn(run.StateQueued, run.StateRunning)
}

func activeRunID(ctx context.Context, client *ent.Client, conversation string) (string, error) {
	return client.Run.Query().Where(run.ConversationIDEQ(conversation), dispatchableRunState()).OnlyID(ctx)
}

func isBackgroundTickRun(ctx context.Context, client *ent.Client, turn string) (bool, error) {
	return client.Run.Query().Where(run.IDEQ(turn), run.BackgroundTickEQ(true)).Exist(ctx)
}

func conversationStopping(ctx context.Context, tx *ent.Tx, conversation string) (bool, error) {
	return tx.Conversation.Query().Where(conv.IDEQ(conversation), conv.Or(
		conv.HasRunsWith(run.StateEQ(run.StateStopping)),
		conv.HasContextOperationsWith(contextoperation.StateEQ(contextoperation.StateStopping)),
	)).Exist(ctx)
}

func ensureNotStopping(ctx context.Context, tx *ent.Tx, conversation string) error {
	stopping, err := conversationStopping(ctx, tx, conversation)
	if err == nil && stopping {
		return ErrBusy
	}
	return err
}

func activeRunCount(ctx context.Context, client *ent.Client, account string) (int, error) {
	allowed, err := billing.PersonalAgentAccounts(ctx, client, now())
	if err != nil {
		return 0, err
	}
	return client.Run.Query().Where(run.HasConversationWith(conv.AccountIDEQ(account), conv.Or(
		conv.KindEQ(conv.KindOrdinary), conv.HasAccountWith(allowed))), activeRunState(),
		run.Or(run.StateEQ(run.StateStopping), run.And(run.WakeAtLTE(now()), run.WaitingDeviceIDEQ(""), withoutSynchronousQuestion()))).Count(ctx)
}

func withoutSynchronousQuestion() predicate.Run {
	return func(selector *entsql.Selector) {
		wait := entsql.Table(questionwait.Table)
		pending := entsql.Dialect(selector.Dialect()).Select(wait.C(questionwait.FieldID)).From(wait).
			Where(entsql.And(entsql.ColumnsEQ(wait.C(questionwait.FieldTurnID), selector.C(run.FieldID)),
				entsql.EQ(wait.C(questionwait.FieldAsynchronous), false), entsql.EQ(wait.C(questionwait.FieldDeadlineMs), 0), entsql.EQ(wait.C(questionwait.FieldResolvedAt), 0)))
		selector.Where(entsql.NotExists(pending))
	}
}

func unconfirmedRun() predicate.Run {
	return run.And(run.StateEQ(run.StateInterrupted), run.AcknowledgedEQ(false))
}

func hasUnconfirmedRun(ctx context.Context, client *ent.Client, conversation string) (bool, error) {
	return client.Run.Query().Where(run.ConversationIDEQ(conversation), unconfirmedRun()).Exist(ctx)
}

func nextRunSequence(ctx context.Context, tx *ent.Tx, chat *ent.Conversation) (int64, error) {
	sequence := chat.ContextFloor
	latest, err := tx.Run.Query().Where(run.ConversationIDEQ(chat.ID)).Order(ent.Desc(run.FieldSequence)).First(ctx)
	if err == nil {
		sequence = max(sequence, latest.Sequence)
	} else if !ent.IsNotFound(err) {
		return 0, err
	}
	return sequence + 1, nil
}

// The caller holds the conversation lock.
func (s *Service) createQueuedRun(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, key, alias, effort string, plan bool, tracked ...string) (*ent.Run, error) {
	if err := s.clearPromptSuggestion(ctx, tx, chat); err != nil {
		return nil, err
	}
	sequence, err := nextRunSequence(ctx, tx, chat)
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
		if _, err := discardPendingPlans(ctx, tx, chat.ID); err != nil {
			return nil, err
		}
		if err := tx.ConversationPlan.Update().Where(conversationplan.ConversationIDEQ(chat.ID), conversationplan.StateEQ(planRunning)).
			SetState(planPaused).SetRunningSince(0).Exec(ctx); err != nil {
			return nil, err
		}
	}
	return tx.Run.Create().SetID(key).SetConversationID(chat.ID).SetKind(run.Kind(chat.Kind)).SetSequence(sequence).
		SetState(run.StateQueued).SetStartedAt(now()).SetModelAlias(alias).SetReasoningEffort(effort).SetRuntimeMode(chat.RuntimeMode).SetPlanMode(plan).SetPlanID(planID).Save(ctx)
}

func replyMessage(ctx context.Context, client *ent.Client, conversation, key string) (*ent.Message, error) {
	return client.Message.Query().Where(message.ConversationIDEQ(conversation), message.KeyEQ(key)).Only(ctx)
}

func (s *Service) Run(ctx context.Context) {
	defer s.closeTerminals()
	s.workers.Go(func() { s.retryTerminalClosures(ctx) })
	defer s.closeContextWork()
	titlesDone := make(chan struct{})
	go func() {
		defer close(titlesDone)
		s.runConversationTitles(ctx)
	}()
	defer func() { <-titlesDone }()
	done := make(chan struct{})
	go func() { defer close(done); s.Clara.Run(ctx) }()
	defer func() { <-done }()
	defer s.workers.Wait()
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		s.retryStoppingWork()
		if err := s.dispatch(ctx); err != nil && ctx.Err() == nil {
			s.Log.ErrorContext(ctx, "agent dispatch failed", "kind", "ordinary", "error_type", fmt.Sprintf("%T", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-ticker.C:
		}
	}
}

func (s *Service) dispatch(ctx context.Context) error {
	pendingEditErr := s.applyPendingTurnEdits(ctx)
	if err := s.promoteQueues(ctx, conv.KindEQ(conv.KindOrdinary)); err != nil {
		return errors.Join(pendingEditErr, err)
	}
	s.mu.Lock()
	available := s.Limits().MaxConcurrentTurns - len(s.active)
	s.mu.Unlock()
	if available < 1 {
		return pendingEditErr
	}
	rows, err := s.DB.Client.Run.Query().Where(run.KindEQ(run.KindOrdinary), dispatchableRunState(), run.WakeAtLTE(now()), withoutSynchronousQuestion(),
		run.HasConversationWith(conv.PausedEQ(false), conv.Not(conv.HasRunsWith(unconfirmedRun())))).
		WithConversation().Order(ent.Asc(run.FieldStartedAt, run.FieldID)).All(store.WithoutDebugLogging(ctx))
	if err != nil {
		return errors.Join(pendingEditErr, err)
	}
	for _, row := range rows {
		chat := row.Edges.Conversation
		if chat == nil {
			continue
		}
		if row.WaitingDeviceID != "" {
			ready, _, err := s.desktopWake(ctx, s.DB.Client, chat.AccountID, row)
			if err != nil {
				return errors.Join(pendingEditErr, err)
			}
			if !ready {
				continue
			}
		}
		plan := chat.PlanMode
		if row.PlanMode != nil {
			plan = *row.PlanMode
		}
		j := job{
			turn: row.ID, conversation: row.ConversationID, account: chat.AccountID,
			title: chat.Title, kind: string(row.Kind), cwd: chat.Cwd, plan: plan,
			modelAlias: row.ModelAlias, effort: row.ReasoningEffort, runtimeMode: row.RuntimeMode, planID: row.PlanID,
		}
		if available == 0 {
			break
		}
		run, cancel, ok := s.acquire(ctx, j)
		if !ok {
			continue
		}
		available--
		s.workers.Go(func() {
			defer s.release(j, cancel)
			if settings, err := readComposerSettings(run, s.DB.Client, j.account); err == nil && settings.PromptSuggestions {
				j.suggest = s.suggestionWorker(ctx, j)
			}
			if err := s.run(run, j); err != nil && run.Err() == nil {
				s.Log.ErrorContext(logging.WithRunID(run, j.turn), "agent run failed", "conversation_id", j.conversation,
					"kind", j.kind, "error_type", fmt.Sprintf("%T", err))
			}
		})
	}
	return pendingEditErr
}

func (s *Service) languageModel(ctx context.Context, account, alias, effort string) (model.LanguageModel, error) {
	if s.ResolveModel != nil {
		return s.ResolveModel(ctx, account, alias, effort)
	}
	return s.Model, nil
}

func (s *Service) ConfirmInterrupted(ctx context.Context, account, conversation, turn string) error {
	return s.ConfirmInterruptedAt(ctx, account, conversation, turn, nil)
}

func (s *Service) ConfirmInterruptedAt(ctx context.Context, account, conversation, turn string, sequence *int64) error {
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		value, err := mutableConversation(ctx, s.DB, tx, account, conversation)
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
				return apperror.Wrap(ErrBusy, "interruption_changed", "Review the current interruption before confirming", nil)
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
		return insertEvent(ctx, s.DB, tx, conversation, turn, "state", "interrupted")
	})
	if err == nil {
		s.signal()
	}
	return err
}
