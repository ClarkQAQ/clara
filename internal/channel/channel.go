package channel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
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
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/channel/telegram"
	"clara-cloud/internal/channel/wechat"
	"clara-cloud/internal/channel/wecom"
	"clara-cloud/internal/channel/wire"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
	"clara-cloud/internal/db/query"
	"clara-cloud/internal/secret"
	"clara-code/pkg/util/id"
)

type Binding struct {
	ID, Account, Platform, Peer, Cursor string
	Credential                          []byte
	Enabled                             bool
}

type qrAttempt struct {
	account, code, base string
	expires             time.Time
}

type InboundAgent interface {
	Ensure(context.Context, string) (query.Conversation, error)
	SendChannel(context.Context, string, string, string, string, string, string, []byte, []agent.MessageAttachment) (string, error)
}

type Service struct {
	database     *db.Store
	blobs        *blob.Store
	inboundAgent InboundAgent
	config       config.Env
	key          *secret.Box
	log          *slog.Logger
	mu           sync.Mutex
	attempts     map[string]qrAttempt
}

func New(database *db.Store, blobs *blob.Store, incoming InboundAgent, cfg config.Env, log *slog.Logger) (*Service, error) {
	service := &Service{database: database.For(db.Conversations), blobs: blobs, inboundAgent: incoming, config: cfg, log: log, attempts: make(map[string]qrAttempt)}
	var err error
	service.key, err = secret.New(cfg.SecretsConfigKey)
	return service, err
}

func (s *Service) seal(binding, value string) ([]byte, error) {
	return s.key.SealText("channel:"+binding, value)
}
func (s *Service) open(binding string, value []byte) (string, error) {
	return s.key.OpenText("channel:"+binding, value)
}

func (s *Service) List(ctx context.Context, account string) ([]Binding, error) {
	rows, err := s.database.Q.ListChannelBindings(ctx, account)
	if err != nil {
		return nil, err
	}
	var output []Binding
	for _, row := range rows {
		output = append(output, Binding{ID: row.ID, Account: account, Platform: row.Platform, Peer: row.Peer, Enabled: row.Enabled != 0})
	}
	return output, nil
}

var telegramToken = regexp.MustCompile(`^[0-9]+:[a-zA-Z0-9_-]{20,}$`)

func (s *Service) Put(ctx context.Context, account, key, platform, peer, credential string, enabled bool) (Binding, error) {
	peer = strings.TrimSpace(peer)
	var enabledFlag int64
	if enabled {
		enabledFlag = 1
	}
	if key != "" && credential == "" {
		n, err := s.database.Q.SetChannelBindingEnabled(ctx, query.SetChannelBindingEnabledParams{Enabled: enabledFlag, AccountID: account, ID: key})
		if err != nil {
			return Binding{}, err
		}
		if n == 0 {
			err = sql.ErrNoRows
		}
		return Binding{ID: key, Enabled: enabled}, err
	}
	if s.key == nil || len(peer) == 0 || len(peer) > 256 || len(credential) > 4096 {
		return Binding{}, agent.ErrInvalid
	}
	switch platform {
	case "telegram":
		if _, err := strconv.ParseInt(peer, 10, 64); err != nil || !telegramToken.MatchString(credential) {
			return Binding{}, agent.ErrInvalid
		}
	case "wecom":
		bot, secret, ok := strings.Cut(credential, ":")
		if !ok || strings.TrimSpace(bot) == "" || strings.TrimSpace(secret) == "" {
			return Binding{}, agent.ErrInvalid
		}
	case "wechat":
		if credential == "" {
			return Binding{}, agent.ErrInvalid
		}
	default:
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
	value := Binding{ID: key, Account: account, Platform: platform, Peer: peer, Enabled: enabled}
	err = s.database.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		n, err := q.PutChannelBinding(ctx, query.PutChannelBindingParams{ID: key, AccountID: account, Platform: platform,
			Peer: peer, Credential: encrypted, CredentialHash: hex.EncodeToString(hash[:]), Enabled: enabledFlag})
		if err != nil {
			return fmt.Errorf("%w: bot credentials are already in use or could not be saved", agent.ErrInvalid)
		}
		if n == 0 {
			return sql.ErrNoRows
		}
		// Route changes invalidate previously accepted reply credentials.
		if err := q.CancelChannelMessages(ctx, query.CancelChannelMessagesParams{BindingID: key, AccountID: account}); err != nil {
			return err
		}
		if err := q.ClearChannelInputs(ctx, key); err != nil {
			return err
		}
		return q.CancelChannelOutbox(ctx, query.CancelChannelOutboxParams{BindingID: key, AccountID: account})
	})
	return value, err
}

func (s *Service) Delete(ctx context.Context, account, key string) error {
	return s.database.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		if err := q.CancelChannelMessages(ctx, query.CancelChannelMessagesParams{BindingID: key, AccountID: account}); err != nil {
			return err
		}
		if err := q.CancelChannelOutbox(ctx, query.CancelChannelOutboxParams{BindingID: key, AccountID: account}); err != nil {
			return err
		}
		return q.DeleteChannelBinding(ctx, query.DeleteChannelBindingParams{ID: key, AccountID: account})
	})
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

func (s *Service) Run(ctx context.Context) {
	if s.key == nil {
		return
	}
	if err := s.database.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		if err := q.InsertChannelRecoveryEvents(ctx, query.InsertChannelRecoveryEventsParams{
			Body: "外部渠道发送结果未知，请先核对渠道状态。", CreatedAt: time.Now().UnixMilli(),
		}); err != nil {
			return err
		}
		if err := q.InterruptSendingChannelMessages(ctx); err != nil {
			return err
		}
		return q.InterruptSendingChannelOutbox(ctx)
	}); err != nil {
		if ctx.Err() == nil {
			s.log.ErrorContext(ctx, "channel recovery failed", "error_type", fmt.Sprintf("%T", err))
		}
		return
	}
	workers := map[string]worker{}
	var group sync.WaitGroup
	defer func() {
		for _, item := range workers {
			item.cancel()
		}
		group.Wait()
	}()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		bindings, err := s.enabled(ctx)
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
				group.Go(func() { s.runBinding(lifetime, binding) })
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
	rows, err := s.database.Q.ListEnabledChannelBindings(ctx)
	if err != nil {
		return nil, err
	}
	values := make(map[string]Binding, len(rows))
	for _, row := range rows {
		values[row.ID] = Binding{ID: row.ID, Account: row.AccountID, Platform: row.Platform, Peer: row.Peer,
			Credential: row.Credential, Cursor: row.Cursor}
	}
	return values, nil
}

func (s *Service) adapter(binding Binding) (wire.Adapter, error) {
	credential, err := s.open(binding.ID, binding.Credential)
	if err != nil {
		return nil, err
	}
	switch binding.Platform {
	case "telegram":
		return telegram.New(s.config.TelegramAPIBase, credential, binding.Peer), nil
	case "wechat":
		base := s.config.WeChatAPIBase
		if strings.HasPrefix(credential, "{") {
			var login wechatCredential
			if err := json.Unmarshal([]byte(credential), &login); err != nil {
				return nil, err
			}
			if login.Base != "" {
				var err error
				base, err = trustedWeChatBase(login.Base, s.config.WeChatAPIBase)
				if err != nil {
					return nil, err
				}
			}
			credential = login.Token
		}
		return wechat.New(base, s.config.WeChatCDNBase, credential, binding.Peer), nil
	case "wecom":
		bot, secret, _ := strings.Cut(credential, ":")
		return wecom.New(s.config.WeComSocketURL, bot, secret, binding.Peer), nil
	default:
		return nil, agent.ErrInvalid
	}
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
	group.Go(func() { s.outbox(ctx, binding, adapter) })
	defer group.Wait()
	cursor := binding.Cursor
	for ctx.Err() == nil {
		started := time.Now()
		next, err := adapter.Receive(ctx, cursor, func(message wire.Inbound) error {
			return s.inbound(ctx, binding, message)
		})
		if err == nil && next != cursor {
			err = s.database.Q.UpdateChannelCursor(ctx, query.UpdateChannelCursorParams{Cursor: next, ID: binding.ID, Credential: binding.Credential})
			if err == nil {
				cursor = next
			}
		}
		if err != nil && ctx.Err() == nil {
			logger.WarnContext(ctx, "channel receive failed", "error_type", fmt.Sprintf("%T", err))
		}
		if err != nil || time.Since(started) < time.Second {
			timer := time.NewTimer(2 * time.Second)
			select {
			case <-ctx.Done():
			case <-timer.C:
			}
			timer.Stop()
		}
	}
}

func (s *Service) inbound(ctx context.Context, binding Binding, message wire.Inbound) error {
	if message.Peer != binding.Peer || message.ID == "" {
		return nil
	}
	_, err := s.database.Q.AgentInboundBindingAuthorized(ctx, query.AgentInboundBindingAuthorizedParams{ID: binding.ID, AccountID: binding.Account, Credential: binding.Credential})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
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
		location := fmt.Sprintf("/uploads/channels/%s/%d/%s", hex.EncodeToString(key[:]), index, name)
		err := s.blobs.Write(ctx, binding.Account, location, file.Body, 0600, true, false)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		attachments = append(attachments, agent.MessageAttachment{Path: location, Name: name})
	}
	if strings.TrimSpace(message.Text) == "" && len(attachments) == 0 {
		return nil
	}
	runID, err := s.inboundAgent.SendChannel(ctx, binding.Account, clara.ID, message.Text, hex.EncodeToString(key[:]), binding.ID,
		base64.RawStdEncoding.EncodeToString(reply), binding.Credential, attachments)
	if err == nil {
		s.log.DebugContext(ctx, "channel input accepted", "binding_id", binding.ID, "platform", binding.Platform,
			"run_id", runID, "attachment_count", len(attachments))
	}
	return err
}

func (s *Service) outbox(ctx context.Context, binding Binding, adapter wire.Adapter) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if err := s.deliver(ctx, binding, adapter); err != nil && ctx.Err() == nil {
			s.log.WarnContext(ctx, "channel delivery failed", "binding_id", binding.ID, "platform", binding.Platform, "error_type", fmt.Sprintf("%T", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) deliver(ctx context.Context, binding Binding, adapter wire.Adapter) error {
	var delivery query.NextChannelDeliveryRow
	err := s.database.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		var err error
		delivery, err = q.NextChannelDelivery(ctx, query.NextChannelDeliveryParams{BindingID: binding.ID, Credential: binding.Credential})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := q.SetChannelMessageDeliveryState(ctx, query.SetChannelMessageDeliveryStateParams{DeliveryState: "sending", ID: delivery.MessageID}); err != nil {
			return err
		}
		return q.SetChannelOutboxState(ctx, query.SetChannelOutboxStateParams{State: "sending", ID: delivery.ID})
	})
	if err != nil || delivery.TurnID == "" {
		return err
	}
	started := time.Now()
	reply := delivery.ReplyKey
	raw, err := base64.RawStdEncoding.DecodeString(reply)
	if err == nil && reply != "" {
		reply, err = s.open(binding.ID, raw)
	}
	if err == nil {
		send, cancel := context.WithTimeout(ctx, 30*time.Second)
		err = s.sendOutput(send, binding, adapter, delivery.ID, reply, delivery.Body, delivery.Files, int(delivery.Progress))
		cancel()
	}
	status := "delivered"
	if errors.Is(err, wire.ErrUnavailable) {
		status = "pending"
	} else if err != nil {
		status = "interrupted"
	}
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if saveErr := s.database.Transaction(persist, func(tx *sql.Tx) error {
		q := query.New(tx)
		if err := q.SetChannelOutboxState(persist, query.SetChannelOutboxStateParams{State: status, ID: delivery.ID}); err != nil {
			return err
		}
		if err := q.SetChannelMessageDeliveryState(persist, query.SetChannelMessageDeliveryStateParams{DeliveryState: status, ID: delivery.MessageID}); err != nil {
			return err
		}
		return q.InsertAgentEvent(persist, query.InsertAgentEventParams{ConversationID: delivery.ConversationID, TurnID: delivery.TurnID,
			Kind: "message", Body: delivery.MessageID, CreatedAt: time.Now().UnixMilli()})
	}); saveErr != nil {
		return errors.Join(err, saveErr)
	}
	if status == "interrupted" {
		_ = s.emit(persist, delivery.ConversationID, delivery.TurnID, "channel.interrupted", delivery.ID)
	}
	s.log.DebugContext(persist, "channel delivery saved", "binding_id", binding.ID, "platform", binding.Platform,
		"run_id", delivery.TurnID, "status", status, "duration", time.Since(started))
	if status == "pending" {
		return nil
	}
	return err
}

func (s *Service) Retry(ctx context.Context, account, conversation, turn string, message ...string) error {
	target := ""
	if len(message) > 0 {
		target = message[0]
	}
	return s.database.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		value, err := q.Conversation(ctx, query.ConversationParams{AccountID: account, ID: conversation})
		if err != nil {
			return err
		}
		if value.Locked != 0 {
			return agent.ErrLocked
		}
		n, err := q.RetryChannelOutbox(ctx, query.RetryChannelOutboxParams{TurnID: turn, MessageID: target, AccountID: account, ConversationID: conversation})
		if err != nil {
			return err
		}
		if n == 0 {
			return sql.ErrNoRows
		}
		if err := q.MarkRetriedChannelMessagesPending(ctx, query.MarkRetriedChannelMessagesPendingParams{TurnID: turn, MessageID: target}); err != nil {
			return err
		}
		if err := q.InsertAgentEvent(ctx, query.InsertAgentEventParams{ConversationID: conversation, TurnID: turn,
			Kind: "message", Body: target, CreatedAt: time.Now().UnixMilli()}); err != nil {
			return err
		}
		return q.InsertAgentEvent(ctx, query.InsertAgentEventParams{ConversationID: conversation, TurnID: turn,
			Kind: "channel.retry", CreatedAt: time.Now().UnixMilli()})
	})
}

func (s *Service) emit(ctx context.Context, owner, run, kind, body string) error {
	return s.database.Q.InsertAgentEvent(ctx, query.InsertAgentEventParams{ConversationID: owner, TurnID: run, Kind: kind, Body: body, CreatedAt: time.Now().UnixMilli()})
}

func (s *Service) sendOutput(ctx context.Context, binding Binding, adapter wire.Adapter, turn, reply, body, raw string, progress int) error {
	var files []struct{ Path, Name, Mime string }
	if err := json.Unmarshal([]byte(raw), &files); err != nil {
		return err
	}
	fileSender, canSendFiles := adapter.(wire.FileSender)
	if !canSendFiles && len(files) > 0 {
		for _, item := range files {
			body += "\n附件：" + item.Name
		}
		files = nil
	}
	mark := func(position int) error {
		persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		return s.database.Q.UpdateChannelDeliveryProgress(persist, query.UpdateChannelDeliveryProgressParams{Progress: int64(position), ID: turn})
	}
	if progress == 0 {
		if body != "" {
			if err := adapter.Send(ctx, reply, body); err != nil {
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
		bytes, err := s.blobs.Read(ctx, binding.Account, item.Path)
		if err != nil {
			return err
		}
		if item.Mime == "" {
			item.Mime = http.DetectContentType(bytes)
		}
		if err := fileSender.SendFile(ctx, reply, wire.File{Name: item.Name, Mime: item.Mime, Body: bytes}); err != nil {
			return err
		}
		if err := mark(index + 2); err != nil {
			return err
		}
	}
	return nil
}
