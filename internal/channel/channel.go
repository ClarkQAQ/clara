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
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"clara-cloud/ent"
	"clara-cloud/ent/channelbinding"
	"clara-cloud/ent/channelinput"
	"clara-cloud/ent/predicate"
	"clara-cloud/internal/agent"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/channel/wechat"
	"clara-cloud/internal/channel/wire"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db/entstore"
	"clara-cloud/internal/id"
	"clara-cloud/internal/secret"
	"entgo.io/ent/dialect"
)

type Binding struct {
	ID, Account, Platform, Peer, BotID, Cursor string
	Credential                                 []byte
	Enabled                                    bool
}

type qrAttempt struct {
	account, code, base string
	expires             time.Time
}

type InboundAgent interface {
	Ensure(context.Context, string) (*ent.Conversation, error)
	SendChannel(context.Context, string, string, string, string, string, string, []byte, []agent.MessageAttachment, *wire.InboundSource, *wire.InboundMetadata) (string, error)
}

type Service struct {
	database     *entstore.Store
	blobs        *blob.Store
	inboundAgent InboundAgent
	config       config.Env
	key          *secret.Box
	telegram     telegramBot
	log          *slog.Logger
	mu           sync.Mutex
	attempts     map[string]qrAttempt
}

func New(database *entstore.Store, blobs *blob.Store, incoming InboundAgent, cfg config.Env, log *slog.Logger) (*Service, error) {
	service := &Service{database: database, blobs: blobs, inboundAgent: incoming, config: cfg, log: log,
		attempts: make(map[string]qrAttempt)}
	var err error
	service.key, err = secret.New(cfg.SecretsConfigKey)
	if err != nil {
		return nil, err
	}
	service.telegram = configureTelegram(cfg, database, service.key, log)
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
		Select(channelbinding.FieldID, channelbinding.FieldPlatform, channelbinding.FieldPeer, channelbinding.FieldEnabled).All(ctx)
	if err != nil {
		return nil, err
	}
	var output []Binding
	for _, row := range rows {
		output = append(output, Binding{ID: row.ID, Account: account, Platform: string(row.Platform), Peer: row.Peer, Enabled: row.Enabled})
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
		Enabled: row.Enabled, Credential: row.Credential, Cursor: row.Cursor}
}

func (s *Service) Put(ctx context.Context, account, key, platform, peer, credential string, enabled bool) (Binding, error) {
	peer = strings.TrimSpace(peer)
	if key != "" && credential == "" {
		err := s.database.Write(ctx, func(tx *ent.Tx) error {
			if _, err := s.database.LockAccount(ctx, tx, account); err != nil {
				return err
			}
			return tx.ChannelBinding.UpdateOneID(key).Where(channelbinding.AccountIDEQ(account), s.availableBindings()).SetEnabled(enabled).Exec(ctx)
		})
		return Binding{ID: key, Enabled: enabled}, err
	}
	if platform != string(channelbinding.PlatformWechat) || s.key == nil || peer == "" || len(peer) > 256 || credential == "" || len(credential) > 4096 {
		return Binding{}, agent.ErrInvalid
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
	err = s.database.Write(ctx, func(tx *ent.Tx) error {
		if err := s.database.LockInstallation(ctx, tx); err != nil {
			return err
		}
		if _, err := s.database.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		row, err := s.bindingForUpdate(tx).Where(channelbinding.IDEQ(key)).Only(ctx)
		switch {
		case ent.IsNotFound(err):
			err = tx.ChannelBinding.Create().SetID(key).SetAccountID(account).SetPlatform(channelbinding.Platform(platform)).
				SetPeer(peer).SetCredential(encrypted).SetCredentialHash(credentialHash).SetEnabled(enabled).Exec(ctx)
		case err == nil:
			if row.AccountID != account || row.Platform != channelbinding.PlatformWechat {
				return &ent.NotFoundError{}
			}
			err = tx.ChannelBinding.UpdateOneID(key).
				SetPeer(peer).SetCredential(encrypted).SetCredentialHash(credentialHash).SetEnabled(enabled).SetCursor("").Exec(ctx)
		}
		if ent.IsConstraintError(err) {
			return fmt.Errorf("%w: bot credentials are already in use or could not be saved", agent.ErrInvalid)
		}
		if err != nil {
			return err
		}
		if _, err := tx.ChannelInput.Delete().Where(channelinput.BindingIDEQ(key)).Exec(ctx); err != nil {
			return err
		}
		return cancelDeliveries(ctx, tx, key)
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
		_, err = s.bindingForUpdate(tx).Where(channelbinding.IDEQ(key), channelbinding.AccountIDEQ(account),
			channelbinding.PlatformNEQ(channelbinding.PlatformWecom)).OnlyID(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := cancelDeliveries(ctx, tx, key); err != nil {
			return err
		}
		return tx.ChannelBinding.DeleteOneID(key).Exec(ctx)
	})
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
		return "", "", agent.ErrInvalid
	}
	code, link, err := wechat.QR(ctx, s.config.WeChatAPIBase)
	if err != nil {
		return "", "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, value := range s.attempts {
		if time.Now().After(value.expires) || value.account == account {
			delete(s.attempts, key)
		}
	}
	if len(s.attempts) >= 256 {
		return "", "", agent.ErrBusy
	}
	key := id.New("qr")
	s.attempts[key] = qrAttempt{account: account, code: code, expires: time.Now().Add(4 * time.Minute), base: s.config.WeChatAPIBase}
	return key, link, nil
}

func (s *Service) CheckWeChat(ctx context.Context, account, key, verify string) (string, error) {
	s.mu.Lock()
	value, ok := s.attempts[key]
	s.mu.Unlock()
	if !ok || value.account != account || time.Now().After(value.expires) || len(verify) > 16 {
		return "", agent.ErrInvalid
	}
	result, err := wechat.QRStatus(ctx, value.base, value.code, verify)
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
			return "", agent.ErrInvalid
		}
		if _, err := s.Put(ctx, account, "", "wechat", result.Peer, string(credential), true); err != nil {
			return "", err
		}
	}
	if result.Status == "confirmed" || result.Status == "expired" {
		s.mu.Lock()
		delete(s.attempts, key)
		s.mu.Unlock()
	}
	return result.Status, nil
}

type wechatCredential struct{ Token, Base string }

func trustedWeChatBase(raw, configured string) (string, error) {
	value, err := url.Parse(raw)
	if err != nil || value.User != nil || value.RawQuery != "" || value.Fragment != "" {
		return "", agent.ErrInvalid
	}
	if configured != "" && strings.TrimRight(raw, "/") == strings.TrimRight(configured, "/") {
		return strings.TrimRight(raw, "/"), nil
	}
	if value.Scheme != "https" || !strings.HasSuffix(value.Hostname(), ".weixin.qq.com") {
		return "", agent.ErrInvalid
	}
	return strings.TrimRight(raw, "/"), nil
}

type worker struct {
	binding Binding
	cancel  context.CancelFunc
}

const channelOutboxPollInterval = time.Second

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
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	pollCtx := entstore.WithoutDebugLogging(ctx)
	for {
		bindings, err := s.enabled(pollCtx)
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
						s.outbox(lifetime, binding, s.telegram.adapter.ForPeer(binding.Peer), channelOutboxPollInterval)
						return
					}
					s.runBinding(lifetime, binding)
				})
			}
		} else if ctx.Err() == nil {
			s.log.Error("channel binding scan failed", "error_type", fmt.Sprintf("%T", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) enabled(ctx context.Context) (map[string]Binding, error) {
	rows, err := s.database.ChannelBinding.Query().Where(channelbinding.EnabledEQ(true), s.availableBindings()).All(ctx)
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
		return nil, agent.ErrInvalid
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
	return wechat.New(base, s.config.WeChatCDNBase, credential, binding.Peer), nil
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
	group.Go(func() { s.outbox(ctx, binding, adapter, channelOutboxPollInterval) })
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

func (s *Service) inbound(ctx context.Context, binding Binding, message wire.Inbound) error {
	if message.Peer != binding.Peer || message.ID == "" {
		return nil
	}
	authorized, err := s.database.ChannelBinding.Query().Where(channelbinding.IDEQ(binding.ID), channelbinding.AccountIDEQ(binding.Account),
		channelbinding.EnabledEQ(true), channelbinding.CredentialEQ(binding.Credential)).Exist(ctx)
	if err != nil || !authorized {
		return err
	}
	if message.Collect != nil {
		files, err := message.Collect(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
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
	var attachments []agent.MessageAttachment
	for index, file := range message.Files {
		name := path.Base(strings.ReplaceAll(strings.ReplaceAll(file.Name, "\\", "_"), "\x00", "_"))
		if name == "" || name == "." || name == ".." || name == "/" {
			name = "file"
		}
		if int64(len(file.Body)) > s.blobs.MaxFileBytes() {
			continue
		}
		attachmentKey := sha256.Sum256(fmt.Appendf(nil, "%x/%d", key, index))
		location := fmt.Sprintf("%s/%x/%s", blob.ConversationFileRoot, attachmentKey, name)
		err := s.blobs.Scope(blob.ConversationFiles).Write(ctx, binding.Account, location, file.Body, 0600, true, false)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		attachments = append(attachments, agent.MessageAttachment{Path: location, Name: name})
	}
	if strings.TrimSpace(message.Text) == "" && len(attachments) == 0 {
		return nil
	}
	source := message.Source
	source.Platform = binding.Platform
	runID, err := s.inboundAgent.SendChannel(ctx, binding.Account, clara.ID, message.Text, hex.EncodeToString(key[:]), binding.ID,
		base64.RawStdEncoding.EncodeToString(reply), binding.Credential, attachments, &source, &message.Metadata)
	if err == nil {
		s.log.DebugContext(ctx, "channel input accepted", "binding_id", binding.ID, "platform", binding.Platform,
			"run_id", runID, "attachment_count", len(attachments))
	}
	return err
}

func (s *Service) outbox(ctx context.Context, binding Binding, adapter wire.Sender, pollInterval time.Duration) {
	wake, unwatch := s.database.WatchChannelOutbox(binding.ID)
	defer unwatch()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		advanced, err := s.deliver(ctx, binding, adapter)
		if err != nil && ctx.Err() == nil {
			s.log.WarnContext(ctx, "channel delivery failed", "binding_id", binding.ID, "platform", binding.Platform, "error_type", fmt.Sprintf("%T", err))
		}
		if advanced {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-ticker.C:
		}
	}
}

func (s *Service) sendOutput(ctx context.Context, binding Binding, adapter wire.Sender, deliveryID string, options wire.SendOptions, body string, raw json.RawMessage, progress int) error {
	var files []struct{ Path, Name, Mime string }
	if err := json.Unmarshal(raw, &files); err != nil {
		return err
	}
	fileSender, canSendFiles := adapter.(wire.FileSender)
	if !canSendFiles && len(files) > 0 {
		for _, item := range files {
			body += "\nAttachment: " + item.Name
		}
		files = nil
	}
	mark := func(position int) error {
		persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		return s.markDeliveryProgress(persist, deliveryID, position)
	}
	if progress == 0 {
		if body != "" {
			if err := adapter.Send(ctx, options, body); err != nil {
				return err
			}
		}
		if err := mark(1); err != nil {
			return err
		}
		progress = 1
	}
	for index := progress - 1; index < len(files); index++ {
		item := files[index]
		if body != "" || index > 0 {
			options.ReplyKey, options.QuoteMessageID = "", ""
		}
		store := s.blobs.ScopedStore
		if blob.IsConversationFilePath(item.Path) {
			store = s.blobs.Scope(blob.ConversationFiles)
		}
		bytes, err := store.Read(ctx, binding.Account, item.Path)
		if err != nil {
			return err
		}
		if item.Mime == "" {
			item.Mime = http.DetectContentType(bytes)
		}
		if err := fileSender.SendFile(ctx, options, wire.File{Name: item.Name, Mime: item.Mime, Body: bytes}); err != nil {
			return err
		}
		if err := mark(index + 2); err != nil {
			return err
		}
	}
	return nil
}
