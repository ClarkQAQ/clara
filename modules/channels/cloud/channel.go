package channel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/account"
	"clara/ent/cloud/billingsubscription"
	"clara/ent/cloud/channelbinding"
	"clara/ent/cloud/channelinput"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/predicate"
	"clara/internal/config"
	"clara/internal/secret"
	"clara/internal/selected/billing/cloud"
	"clara/internal/selected/channels/cloud/wechat"
	"clara/internal/selected/channels/cloud/wire"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/util/id"
	"clara/pkg/util/transferidle"
	"entgo.io/ent/dialect"
)

type Binding struct {
	ID, Account, Platform, Peer, BotID, Cursor string
	TransferTimeout                            time.Duration
	Credential                                 []byte
	Enabled                                    bool
}

type qrAttempt struct {
	account, code, base string
	status              string
	expires             time.Time
}

type InboundAgent interface {
	Ensure(context.Context, string) (*ent.Conversation, error)
	SendChannel(context.Context, string, string, string, string, string, string, []byte, []chatlog.MessageAttachment, *wire.InboundSource, *wire.InboundMetadata) (string, error)
}

type Service struct {
	database     *store.Store
	blobs        *blob.Store
	inboundAgent InboundAgent
	config       config.Env
	key          *secret.Box
	telegram     telegramBot
	log          *slog.Logger
	mu           sync.Mutex
	attempts     map[string]qrAttempt
}

func New(database *store.Store, blobs *blob.Store, incoming InboundAgent, cfg config.Env, log *slog.Logger) (*Service, error) {
	service := &Service{database: database, blobs: blobs, inboundAgent: incoming, config: cfg, log: log,
		attempts: make(map[string]qrAttempt)}
	var err error
	service.key, err = secret.New(cfg.SecretsConfigKey)
	if err != nil {
		return nil, err
	}
	service.telegram = configureTelegram(cfg, database, service.key, log, blobs)
	return service, nil
}

func (s *Service) seal(binding, value string) ([]byte, error) {
	return s.key.SealText("channel:"+binding, value)
}
func (s *Service) open(binding string, value []byte) (string, error) {
	return s.key.OpenText("channel:"+binding, value)
}

func (s *Service) List(ctx context.Context, account string) ([]Binding, error) {
	rows, err := s.database.ChannelBinding.Query().Where(channelbinding.AccountIDEQ(account), s.availableBindings()).
		Order(channelbinding.ByPlatform(), channelbinding.ByID()).
		Select(channelbinding.FieldID, channelbinding.FieldPlatform, channelbinding.FieldPeer, channelbinding.FieldEnabled, channelbinding.FieldTransferTimeoutNs).All(ctx)
	if err != nil {
		return nil, err
	}
	var output []Binding
	for _, row := range rows {
		output = append(output, Binding{ID: row.ID, Account: account, Platform: string(row.Platform), Peer: row.Peer, Enabled: row.Enabled, TransferTimeout: time.Duration(row.TransferTimeoutNs)})
	}
	return output, nil
}

func (s *Service) availableBindings() predicate.ChannelBinding {
	wechat := channelbinding.PlatformEQ(channelbinding.PlatformWechat)
	if s.telegram.id == "" {
		return wechat
	}
	return channelbinding.Or(wechat, channelbinding.And(channelbinding.PlatformEQ(channelbinding.PlatformTelegram),
		channelbinding.BotIDEQ(s.telegram.id)))
}

func bindingValue(row *ent.ChannelBinding) Binding {
	return Binding{ID: row.ID, Account: row.AccountID, Platform: string(row.Platform), Peer: row.Peer, BotID: row.BotID,
		Enabled: row.Enabled, TransferTimeout: time.Duration(row.TransferTimeoutNs), Credential: row.Credential, Cursor: row.Cursor}
}

func (s *Service) Put(ctx context.Context, account, key, platform, peer, credential string, enabled bool, timeout *time.Duration) (Binding, error) {
	if timeout != nil && *timeout < 0 {
		return Binding{}, host.ErrInvalid
	}
	peer = strings.TrimSpace(peer)
	var saved Binding
	if key != "" && credential == "" {
		err := s.database.Write(ctx, func(tx *ent.Tx) error {
			if _, err := s.database.LockAccount(ctx, tx, account); err != nil {
				return err
			}
			if enabled {
				if err := host.RequirePersonalAgent(ctx, tx.Client(), account); err != nil {
					return err
				}
			}
			row, err := tx.ChannelBinding.UpdateOneID(key).Where(channelbinding.AccountIDEQ(account), s.availableBindings()).
				SetEnabled(enabled).SetNillableTransferTimeoutNs((*int64)(timeout)).Save(ctx)
			if err == nil {
				saved = Binding{ID: key, Account: account, Platform: string(row.Platform), Peer: row.Peer, Enabled: row.Enabled, TransferTimeout: time.Duration(row.TransferTimeoutNs)}
			}
			return err
		})
		return saved, err
	}
	if platform != string(channelbinding.PlatformWechat) || s.key == nil || peer == "" || len(peer) > 256 || credential == "" || len(credential) > 4096 {
		return Binding{}, host.ErrInvalid
	}
	if key == "" {
		key = id.New("binding")
	}
	encrypted, err := s.seal(key, credential)
	if err != nil {
		return Binding{}, err
	}
	hash := sha256.Sum256([]byte(credential))
	credentialHash := hex.EncodeToString(hash[:])
	value := Binding{ID: key, Account: account, Platform: platform, Peer: peer, Enabled: enabled}
	if timeout != nil {
		value.TransferTimeout = *timeout
	}
	err = s.database.Write(ctx, func(tx *ent.Tx) error {
		if err := s.database.LockInstallation(ctx, tx); err != nil {
			return err
		}
		if _, err := s.database.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		if err := host.RequirePersonalAgent(ctx, tx.Client(), account); err != nil {
			return err
		}
		row, err := s.lockRoute(ctx, tx, account, key)
		switch {
		case ent.IsNotFound(err):
			err = tx.ChannelBinding.Create().SetID(key).SetAccountID(account).SetPlatform(channelbinding.Platform(platform)).
				SetPeer(peer).SetCredential(encrypted).SetCredentialHash(credentialHash).SetEnabled(enabled).SetTransferTimeoutNs(int64(value.TransferTimeout)).Exec(ctx)
		case err == nil:
			if row.AccountID != account || row.Platform != channelbinding.PlatformWechat {
				return &ent.NotFoundError{}
			}
			if timeout == nil {
				value.TransferTimeout = time.Duration(row.TransferTimeoutNs)
			}
			err = tx.ChannelBinding.UpdateOneID(key).
				SetTransferTimeoutNs(int64(value.TransferTimeout)).SetPeer(peer).SetCredential(encrypted).SetCredentialHash(credentialHash).SetEnabled(enabled).SetCursor("").Exec(ctx)
		}
		if ent.IsConstraintError(err) {
			return fmt.Errorf("%w: bot credentials are already in use or could not be saved", host.ErrInvalid)
		}
		if err != nil {
			return err
		}
		if _, err := tx.ChannelInput.Delete().Where(channelinput.BindingIDEQ(key)).Exec(ctx); err != nil {
			return err
		}
		s.database.NotifyAccountActivityAfterCommit(tx, account)
		return s.cancelDeliveries(ctx, tx, key, "pending", "interrupted")
	})
	return value, err
}

func (s *Service) Delete(ctx context.Context, account, key string) error {
	return s.database.Write(ctx, func(tx *ent.Tx) error {
		_, err := s.database.LockAccount(ctx, tx, account)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		row, err := s.lockRoute(ctx, tx, account, key)
		if ent.IsNotFound(err) || err == nil && row.AccountID != account {
			return nil
		}
		if err != nil {
			return err
		}
		if err := s.cancelDeliveries(ctx, tx, key, "pending", "interrupted"); err != nil {
			return err
		}
		s.database.NotifyAccountActivityAfterCommit(tx, account)
		return tx.ChannelBinding.DeleteOneID(key).Exec(ctx)
	})
}

// Deliveries lock the personal conversation before the binding. Keep that
// order when changing a route and publishing canceled batches to the timeline.
func (s *Service) lockRoute(ctx context.Context, tx *ent.Tx, account, key string) (*ent.ChannelBinding, error) {
	if s.database.Dialect() == dialect.Postgres {
		if _, err := tx.Conversation.Query().Where(conversation.AccountIDEQ(account), conversation.KindEQ(conversation.KindClara)).ForUpdate().IDs(ctx); err != nil {
			return nil, err
		}
	}
	return s.bindingForUpdate(tx).Where(channelbinding.IDEQ(key)).Only(ctx)
}

func (s *Service) bindingForUpdate(tx *ent.Tx) *ent.ChannelBindingQuery {
	query := tx.ChannelBinding.Query()
	if s.database.Dialect() == dialect.Postgres {
		query.ForUpdate()
	}
	return query
}

func (s *Service) StartWeChat(ctx context.Context, account string) (string, string, error) {
	if s.key == nil {
		return "", "", host.ErrInvalid
	}
	if err := host.RequirePersonalAgent(ctx, s.database.Client, account); err != nil {
		return "", "", err
	}
	code, link, err := wechat.QR(ctx, s.config.WeChatAPIBase, s.blobs.Limits)
	if err != nil {
		return "", "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	active := 0
	for key, value := range s.attempts {
		if time.Now().After(value.expires) || value.account == account {
			delete(s.attempts, key)
		} else if value.status == "" {
			active++
		}
	}
	if active >= 256 {
		return "", "", host.ErrBusy
	}
	key := id.New("qr")
	s.attempts[key] = qrAttempt{account: account, code: code, expires: time.Now().Add(4 * time.Minute), base: s.config.WeChatAPIBase}
	return key, link, nil
}

func (s *Service) CheckWeChat(ctx context.Context, account, key, verify string) (string, error) {
	s.mu.Lock()
	value, ok := s.attempts[key]
	s.mu.Unlock()
	if !ok || value.account != account || len(verify) > 16 {
		return "", host.ErrInvalid
	}
	if time.Now().After(value.expires) {
		return "expired", nil
	}
	if value.status != "" {
		return value.status, nil
	}
	result, err := wechat.QRStatus(ctx, value.base, value.code, verify, s.blobs.Limits)
	if err != nil {
		return "", err
	}
	if result.Status == "scaned_but_redirect" && result.Redirect != "" {
		base, err := trustedWeChatBase("https://"+strings.TrimPrefix(result.Redirect, "https://"), s.config.WeChatAPIBase)
		if err != nil {
			return "", err
		}
		value.base = base
		s.mu.Lock()
		if current, ok := s.attempts[key]; ok && current.code == value.code {
			s.attempts[key] = value
		}
		s.mu.Unlock()
		return "scaned", nil
	}
	if result.Status == "confirmed" {
		base := value.base
		if result.Base != "" {
			base, err = trustedWeChatBase(result.Base, s.config.WeChatAPIBase)
			if err != nil {
				return "", err
			}
		}
		credential, err := json.Marshal(wechatCredential{Token: result.Token, Base: base})
		if err != nil {
			return "", err
		}
		if result.Token == "" {
			return "", host.ErrInvalid
		}
		if _, err := s.Put(ctx, account, "", "wechat", result.Peer, string(credential), true, nil); err != nil {
			return "", err
		}
	}
	if result.Status == "confirmed" || result.Status == "expired" {
		s.mu.Lock()
		if current, ok := s.attempts[key]; ok {
			current.status = result.Status
			current.code = ""
			s.attempts[key] = current
		}
		s.mu.Unlock()
	}
	return result.Status, nil
}

type wechatCredential struct{ Token, Base string }

func trustedWeChatBase(raw, configured string) (string, error) {
	value, err := url.Parse(raw)
	if err != nil || value.User != nil || value.RawQuery != "" || value.Fragment != "" {
		return "", host.ErrInvalid
	}
	if configured != "" && strings.TrimRight(raw, "/") == strings.TrimRight(configured, "/") {
		return strings.TrimRight(raw, "/"), nil
	}
	if value.Scheme != "https" || !strings.HasSuffix(value.Hostname(), ".weixin.qq.com") {
		return "", host.ErrInvalid
	}
	return strings.TrimRight(raw, "/"), nil
}

type worker struct {
	binding Binding
	cancel  context.CancelFunc
}

const channelOutboxRetryInterval = time.Second

func (s *Service) Run(ctx context.Context) {
	if s.key == nil {
		return
	}
	if err := s.recoverDeliveries(ctx); err != nil {
		if ctx.Err() == nil {
			s.log.ErrorContext(ctx, "channel recovery failed", "error_type", fmt.Sprintf("%T", err))
		}
		return
	}
	workers := map[string]worker{}
	var group sync.WaitGroup
	ctx, stop := context.WithCancel(ctx)
	defer func() {
		stop()
		group.Wait()
	}()
	if s.telegram.adapter != nil {
		group.Go(func() { s.telegram.adapter.Run(ctx, s.botInbound) })
	}
	changes, unwatch := s.database.WatchChannelBindings()
	defer unwatch()
	readCtx := store.WithoutDebugLogging(ctx)
	for {
		now := time.Now().UnixMilli()
		bindings, err := s.enabled(readCtx)
		var deadline <-chan time.Time
		if err == nil {
			deadline, err = s.nextBindingChange(readCtx, now)
		}
		if err == nil {
			for key, item := range workers {
				next, ok := bindings[key]
				if !ok || next.Peer != item.binding.Peer || next.Platform != item.binding.Platform || !bytes.Equal(next.Credential, item.binding.Credential) {
					item.cancel()
					delete(workers, key)
				}
			}
			for key, binding := range bindings {
				if _, ok := workers[key]; ok {
					continue
				}
				lifetime, cancel := context.WithCancel(ctx)
				workers[key] = worker{binding, cancel}
				group.Go(func() {
					if binding.Platform == string(channelbinding.PlatformTelegram) {
						s.outbox(lifetime, binding, s.telegram.adapter.ForPeer(binding.Peer), channelOutboxRetryInterval)
						return
					}
					s.runBinding(lifetime, binding)
				})
			}
		} else if ctx.Err() == nil {
			s.log.Error("channel binding scan failed", "error_type", fmt.Sprintf("%T", err))
			deadline = time.After(2 * time.Second)
		}
		select {
		case <-ctx.Done():
			return
		case <-changes:
		case <-deadline:
		}
	}
}

// An existing subscription can become active or expire without a write.
func (s *Service) nextBindingChange(ctx context.Context, now int64) (<-chan time.Time, error) {
	query := s.database.BillingSubscription.Query().Where(billingsubscription.IsDefaultEQ(false),
		billingsubscription.HasAccountWith(account.HasChannelBindingsWith(channelbinding.EnabledEQ(true), s.availableBindings())))
	start, err := query.Clone().Where(billingsubscription.StartsAtGT(now)).Order(ent.Asc(billingsubscription.FieldStartsAt)).First(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return nil, err
	}
	end, err := query.Where(billingsubscription.EndsAtGT(now)).Order(ent.Asc(billingsubscription.FieldEndsAt)).First(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return nil, err
	}
	if start == nil && end == nil {
		return nil, nil
	}
	if start != nil && (end == nil || start.StartsAt < end.EndsAt) {
		return time.After(time.Until(time.UnixMilli(start.StartsAt))), nil
	}
	return time.After(time.Until(time.UnixMilli(end.EndsAt))), nil
}

func (s *Service) enabled(ctx context.Context) (map[string]Binding, error) {
	allowed, err := billing.PersonalAgentAccounts(ctx, s.database.Client, time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	rows, err := s.database.ChannelBinding.Query().Where(channelbinding.EnabledEQ(true), channelbinding.HasAccountWith(allowed), s.availableBindings()).All(ctx)
	if err != nil {
		return nil, err
	}
	values := make(map[string]Binding, len(rows))
	for _, row := range rows {
		values[row.ID] = bindingValue(row)
	}
	return values, nil
}

func (s *Service) adapter(binding Binding) (wire.Adapter, error) {
	if binding.Platform != string(channelbinding.PlatformWechat) {
		return nil, host.ErrInvalid
	}
	credential, err := s.open(binding.ID, binding.Credential)
	if err != nil {
		return nil, err
	}
	base := s.config.WeChatAPIBase
	if strings.HasPrefix(credential, "{") {
		var login wechatCredential
		if err := json.Unmarshal([]byte(credential), &login); err != nil {
			return nil, err
		}
		if login.Base != "" {
			base, err = trustedWeChatBase(login.Base, s.config.WeChatAPIBase)
			if err != nil {
				return nil, err
			}
		}
		credential = login.Token
	}
	a := wechat.New(base, s.config.WeChatCDNBase, credential, binding.Peer, s.blobs.Limits)
	if s.blobs != nil {
		a.MaxUploadBytes = s.blobs.MaxUploadBytes
	}
	a.DownloadTimeout = func(ctx context.Context) (time.Duration, error) {
		return s.bindingTimeout(ctx, binding)
	}
	return a, nil
}

func (s *Service) runBinding(ctx context.Context, binding Binding) {
	logger := s.log.With("binding_id", binding.ID, "platform", binding.Platform)
	adapter, err := s.adapter(binding)
	if err != nil {
		logger.WarnContext(ctx, "channel adapter unavailable", "error_type", fmt.Sprintf("%T", err))
		return
	}
	logger.DebugContext(ctx, "channel binding started")
	defer logger.DebugContext(ctx, "channel binding stopped")
	defer adapter.Close()
	var group sync.WaitGroup
	group.Go(func() { s.outbox(ctx, binding, adapter, channelOutboxRetryInterval) })
	defer group.Wait()
	s.receive(ctx, logger, binding.Cursor, adapter.Receive, func(message wire.Inbound) error {
		return s.inbound(ctx, binding, message)
	}, func(next string) error {
		_, err := s.database.ChannelBinding.Update().Where(channelbinding.IDEQ(binding.ID), channelbinding.EnabledEQ(true),
			channelbinding.CredentialEQ(binding.Credential)).SetCursor(next).Save(ctx)
		return err
	})
}

func (s *Service) receive(ctx context.Context, logger *slog.Logger, cursor string,
	receive func(context.Context, string, wire.Receiver) (string, error), emit wire.Receiver, save func(string) error,
) {
	for ctx.Err() == nil {
		started := time.Now()
		next, err := receive(ctx, cursor, emit)
		if err == nil && next != cursor {
			err = save(next)
			if err == nil {
				cursor = next
			}
		}
		if err != nil && ctx.Err() == nil {
			logger.WarnContext(ctx, "channel receive failed", "error_type", fmt.Sprintf("%T", err))
		}
		if err != nil || time.Since(started) < time.Second {
			waitBeforeReceive(ctx)
		}
	}
}

func waitBeforeReceive(ctx context.Context) {
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

func (s *Service) bindingTimeout(ctx context.Context, binding Binding) (time.Duration, error) {
	row, err := s.database.ChannelBinding.Query().Where(channelbinding.IDEQ(binding.ID), channelbinding.AccountIDEQ(binding.Account),
		channelbinding.EnabledEQ(true), channelbinding.CredentialEQ(binding.Credential)).Select(channelbinding.FieldTransferTimeoutNs).Only(ctx)
	if err != nil {
		return 0, err
	}
	return time.Duration(row.TransferTimeoutNs), nil
}

func (s *Service) inbound(ctx context.Context, binding Binding, message wire.Inbound) error {
	if message.Peer != binding.Peer || message.ID == "" {
		return nil
	}
	timeout, err := s.bindingTimeout(ctx, binding)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	ctx = transferidle.WithTimeout(ctx, timeout)
	rights, err := billing.ResolveRights(ctx, s.database.Client, binding.Account, time.Now().UnixMilli())
	if err != nil || !rights.PersonalAgent {
		return err
	}
	if message.Collect != nil {
		files, err := message.Collect(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		if err != nil {
			message.Text = noteFileLimit(message.Text, err)
			s.log.WarnContext(ctx, "channel attachment fetch failed", "binding_id", binding.ID, "platform", binding.Platform, "error_type", fmt.Sprintf("%T", err))
		}
		message.Files = append(message.Files, files...)
	}
	if strings.TrimSpace(message.Text) == "" && len(message.Files) == 0 {
		return nil
	}
	clara, err := s.inboundAgent.Ensure(ctx, binding.Account)
	if err != nil {
		return err
	}
	key := sha256.Sum256([]byte(binding.ID + "\x00" + message.ID))
	reply, err := s.seal(binding.ID, message.ReplyKey)
	if err != nil {
		return err
	}
	attachments, err := s.storeInboundFiles(ctx, binding, key, message.Files, false, &message.Text)
	if err != nil {
		return err
	}
	if strings.TrimSpace(message.Text) == "" && len(attachments) == 0 {
		return nil
	}
	source := message.Source
	source.Platform = binding.Platform
	if message.ResolveQuote != nil {
		quote, quoteErr := message.ResolveQuote(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if quoteErr != nil {
			s.log.WarnContext(ctx, "channel quote fetch failed", "binding_id", binding.ID, "platform", binding.Platform, "error_type", fmt.Sprintf("%T", quoteErr))
		}
		source.QuotedText = noteFileLimit(strings.TrimSpace(quote.Text), quoteErr)
		quoted, err := s.storeInboundFiles(ctx, binding, key, quote.Files, true, &source.QuotedText)
		if err != nil {
			return err
		}
		attachments = append(attachments, quoted...)
	}
	runID, err := s.inboundAgent.SendChannel(ctx, binding.Account, clara.ID, message.Text, hex.EncodeToString(key[:]), binding.ID,
		base64.RawStdEncoding.EncodeToString(reply), binding.Credential, attachments, &source, &message.Metadata)
	if err == nil {
		s.log.DebugContext(ctx, "channel input accepted", "binding_id", binding.ID, "platform", binding.Platform,
			"run_id", runID, "attachment_count", len(attachments))
	}
	return err
}

func noteFileLimit(text string, err error) string {
	var limit *wire.FileSizeError
	if errors.As(err, &limit) {
		return strings.TrimSpace(text + "\n[" + limit.Error() + "]")
	}
	return text
}

func (s *Service) storeInboundFiles(ctx context.Context, binding Binding, key [32]byte, files []wire.File, quoted bool, text *string) ([]chatlog.MessageAttachment, error) {
	var attachments []chatlog.MessageAttachment
	for index, file := range files {
		name := path.Base(strings.ReplaceAll(strings.ReplaceAll(file.Name, "\\", "_"), "\x00", "_"))
		if name == "" || name == "." || name == ".." || name == "/" {
			name = "file"
		}
		if err := s.blobs.CheckFile(file.Body); err != nil {
			*text = strings.TrimSpace(*text + "\n[" + err.Error() + "]")
			continue
		}
		attachment := chatlog.MessageAttachment{Name: name, Quoted: quoted}
		identity := fmt.Appendf(nil, "%x/%d", key, index)
		if quoted {
			attachment.MIME = file.Mime
			identity = fmt.Appendf(identity, "/quote/%x", sha256.Sum256(file.Body))
		}
		attachmentKey := sha256.Sum256(identity)
		ref, _, err := s.blobs.CreateChatUpload(ctx, binding.Account, fmt.Sprintf("%x", attachmentKey), name, bytes.NewReader(file.Body))
		if err != nil {
			if !quoted || ctx.Err() != nil {
				return nil, err
			}
			s.log.WarnContext(ctx, "channel quote attachment storage failed", "binding_id", binding.ID, "platform", binding.Platform, "error_type", fmt.Sprintf("%T", err))
			continue
		}
		attachment.Path = ref.Path
		attachments = append(attachments, attachment)
	}
	return attachments, nil
}

func (s *Service) outbox(ctx context.Context, binding Binding, adapter wire.Sender, retryInterval time.Duration) {
	wake, unwatch := s.database.WatchChannelOutbox(binding.ID)
	defer unwatch()
	for ctx.Err() == nil {
		advanced, err := s.deliver(ctx, binding, adapter)
		if err != nil && !errors.Is(err, wire.ErrUnavailable) && ctx.Err() == nil {
			s.log.WarnContext(ctx, "channel delivery failed", "binding_id", binding.ID, "platform", binding.Platform, "error_type", fmt.Sprintf("%T", err))
		}
		if advanced {
			continue
		}
		var retry <-chan time.Time
		if err != nil {
			retry = time.After(retryInterval)
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-retry:
		}
	}
}
