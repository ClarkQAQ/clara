package telegram

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"clara/internal/selected/channels/cloud/wire"
	"clara/internal/selected/settings/cloud"
	"github.com/cenkalti/backoff/v4"
	"github.com/gotd/td/clock"
	"github.com/gotd/td/constant"
	"github.com/gotd/td/crypto"
	gotd "github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/dcs"
	"github.com/gotd/td/telegram/updates"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

const (
	reconnectStart = 2 * time.Second
	reconnectMax   = time.Minute
	inboundRetry   = 2 * time.Second
)

var (
	errSessionLost = errors.New("Telegram session authorization lost")
	errIdentity    = errors.New("Telegram session does not belong to the configured bot")
	errInvalidPeer = errors.New("invalid Telegram chat ID")
)

type Options struct {
	Limits            func() runtimesettings.Limits
	MaxUploadBytes    func() int64
	APIID             int
	APIHash, BotToken string
	BotID             int64
}

func (o Options) limits() runtimesettings.Limits {
	if o.Limits != nil {
		return o.Limits()
	}
	return runtimesettings.DefaultLimits()
}

func (o Options) maxUploadBytes() int64 {
	if o.MaxUploadBytes != nil {
		return o.MaxUploadBytes()
	}
	return runtimesettings.Defaults().Storage.MaxFileBytes
}

type Adapter struct {
	options Options
	state   *State
	log     *slog.Logger

	mu       sync.RWMutex
	username string
	active   *connection
}

func New(options Options, state *State, log *slog.Logger) *Adapter {
	return &Adapter{options: options, state: state, log: log}
}

func (a *Adapter) Username() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.username
}

func (a *Adapter) ForPeer(peer string) wire.Sender {
	return &peerSender{adapter: a, peer: peer}
}

func (a *Adapter) Run(ctx context.Context, emit func(context.Context, wire.Inbound) error) {
	newClient := func(options gotd.Options) *gotd.Client {
		return gotd.NewClient(a.options.APIID, a.options.APIHash, options)
	}
	wait := reconnectStart
	for ctx.Err() == nil {
		started := time.Now()
		err := a.connect(ctx, emit, newClient)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errIdentity) || errors.Is(err, errSessionLost) || sessionLost(err) {
			a.mu.Lock()
			a.username = ""
			a.mu.Unlock()
			if resetErr := a.state.Reset(ctx); resetErr != nil {
				a.log.LogAttrs(ctx, slog.LevelWarn, "Telegram session reset failed", telegramErrorAttrs(resetErr)...)
			}
		}
		if time.Since(started) >= reconnectMax {
			wait = reconnectStart
		}
		delay := retryDelay(err, wait)
		a.log.LogAttrs(ctx, slog.LevelWarn, "Telegram connection ended", append(telegramErrorAttrs(err), slog.Duration("retry_in", delay))...)
		if !waitFor(ctx, delay) {
			return
		}
		wait = min(wait*2, reconnectMax)
	}
}

func (a *Adapter) connect(ctx context.Context, emit func(context.Context, wire.Inbound) error, newClient func(gotd.Options) *gotd.Client) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	state := a.state.ForRun(ctx)
	storage := &sessionReady{State: state, stored: make(chan struct{})}

	var started atomic.Bool
	dispatcher := tg.NewUpdateDispatcher()
	manager := updates.New(updates.Config{
		Handler:          dispatcher,
		Storage:          state,
		AccessHasher:     state,
		UserAccessHasher: state,
		OnTooLong: func() {
			a.log.WarnContext(ctx, "Telegram update history exceeds the recovery window")
		},
		OnChannelTooLong: func(channelID int64) {
			a.log.WarnContext(ctx, "Telegram group update history exceeds the recovery window", "group_id", channelID)
		},
		OnLoadChannelStateFailed: func(channelID int64) {
			a.log.WarnContext(ctx, "Telegram group update state could not be recovered", "group_id", channelID)
		},
		OnChannelInaccessible: func(channelID int64) {
			a.log.WarnContext(ctx, "Telegram group is inaccessible", "group_id", channelID)
		},
	})
	conn := &connection{options: a.options, context: ctx, cancel: cancel, hashes: state}
	startup := a.options.limits().HTTPTimeout
	// gotd interprets zero as its own timeout. Let the startup context, each
	// request and each DC transfer control cancellation, including on changes
	// made after the shared client was connected.
	client := newClient(gotd.Options{
		SessionStorage:   storage,
		MaxRetries:       math.MaxInt,
		DialTimeout:      math.MaxInt64,
		ExchangeTimeout:  math.MaxInt64,
		MigrationTimeout: math.MaxInt64,
		Resolver:         cancelResolver{dcs.DefaultResolver()},
		Clock:            telegramClock{clock.System},
		Middlewares:      []gotd.Middleware{gotd.MiddlewareFunc(conn.request)},
		ReconnectionBackoff: func() backoff.BackOff {
			return startupBackoff{BackOff: backoff.NewExponentialBackOff(
				backoff.WithInitialInterval(100*time.Millisecond),
				backoff.WithMaxInterval(5*time.Second),
				backoff.WithMaxElapsedTime(startup),
			), started: &started}
		},
		UpdateHandler: gotd.UpdateHandlerFunc(func(updateCtx context.Context, update tg.UpdatesClass) error {
			// Before Run starts, the manager passes raw updates straight to its handler.
			// Its startup difference recovers updates from the persisted checkpoint.
			if !started.Load() {
				return nil
			}
			return manager.Handle(updateCtx, update)
		}),
		OnConnectionState: func(connectionState gotd.ConnectionState) {
			if connectionState == gotd.ConnectionStateConnecting {
				storage.begin()
			}
		},
	})
	conn.api = client.API()
	conn.download = downloadWith(client)
	defer func() {
		a.mu.Lock()
		if a.active == conn {
			a.active = nil
		}
		a.mu.Unlock()
	}()
	dispatcher.OnNewMessage(func(ctx context.Context, entities tg.Entities, update *tg.UpdateNewMessage) error {
		return a.receive(ctx, conn, entities, update.Message, emit)
	})
	dispatcher.OnNewChannelMessage(func(ctx context.Context, entities tg.Entities, update *tg.UpdateNewChannelMessage) error {
		return a.receive(ctx, conn, entities, update.Message, emit)
	})

	startupTimer := time.AfterFunc(startup, func() { cancel(context.DeadlineExceeded) })
	defer startupTimer.Stop()
	err := client.Run(ctx, func(ctx context.Context) error {
		startupTimer.Stop()
		// gotd marks the connection ready before it saves the MTProto auth key.
		if err := storage.wait(ctx); err != nil {
			return err
		}
		status, err := client.Auth().Status(ctx)
		if err != nil {
			return err
		}
		self := status.User
		if !status.Authorized {
			if err := state.ClearPeers(ctx); err != nil {
				return err
			}
			authorized, err := client.Auth().Bot(ctx, a.options.BotToken)
			if err != nil {
				return err
			}
			self, _ = authorized.User.(*tg.User)
		}
		if !validIdentity(self, a.options.BotID) {
			return errIdentity
		}
		// Bot authorization may have migrated to a different DC.
		if err := storage.wait(ctx); err != nil {
			return err
		}
		conn.self = self
		heartbeat, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			conn.heartbeat(heartbeat, client.Ping)
		}()
		defer func() { stop(); <-done }()
		return manager.Run(ctx, client.API(), self.ID, updates.AuthOptions{
			IsBot: true,
			OnStart: func(ctx context.Context) {
				a.mu.Lock()
				a.active, a.username = conn, self.Username
				a.mu.Unlock()
				started.Store(true)
				a.log.InfoContext(ctx, "Telegram connection ready")
			},
		})
	})
	if conn.authLost.Load() {
		return errors.Join(errSessionLost, context.Cause(ctx))
	}
	if err != nil {
		return err
	}
	return context.Cause(ctx)
}

// The client must reconnect internally for DC redirects during login.
// Once updates are running, let the adapter reconnect and recover from its checkpoint.
type startupBackoff struct {
	backoff.BackOff
	started *atomic.Bool
}

func (b startupBackoff) NextBackOff() time.Duration {
	if b.started.Load() {
		return backoff.Stop
	}
	return b.BackOff.NextBackOff()
}

type sessionReady struct {
	*State
	mu     sync.Mutex
	stored chan struct{}
}

func (s *sessionReady) begin() {
	s.mu.Lock()
	defer s.mu.Unlock()
	signalStored(s.stored)
	s.stored = make(chan struct{})
}

func (s *sessionReady) wait(ctx context.Context) error {
	for {
		s.mu.Lock()
		stored := s.stored
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-stored:
		}
		s.mu.Lock()
		current := stored == s.stored
		s.mu.Unlock()
		if current {
			return nil
		}
	}
}

func (s *sessionReady) StoreSession(ctx context.Context, data []byte) error {
	s.mu.Lock()
	stored := s.stored
	s.mu.Unlock()
	if err := s.State.StoreSession(ctx, data); err != nil {
		return err
	}
	s.mu.Lock()
	signalStored(stored)
	s.mu.Unlock()
	return nil
}

func signalStored(stored chan struct{}) {
	select {
	case <-stored:
	default:
		close(stored)
	}
}

func sessionLost(err error) bool {
	return auth.IsUnauthorized(err) || tgerr.Is(err, "AUTH_KEY_UNREGISTERED", "AUTH_KEY_DUPLICATED", "SESSION_REVOKED", "SESSION_EXPIRED")
}

func retryDelay(err error, delay time.Duration) time.Duration {
	if wait, ok := tgerr.AsFloodWait(err); ok {
		return max(wait, delay)
	}
	return delay
}

func validIdentity(user *tg.User, botID int64) bool {
	return user != nil && user.Bot && user.ID == botID && botID > 0 && user.Username != ""
}

func waitFor(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (a *Adapter) receive(ctx context.Context, conn *connection, entities tg.Entities, raw tg.MessageClass, emit func(context.Context, wire.Inbound) error) error {
	msg, ok := raw.(*tg.Message)
	if !ok {
		return nil
	}
	// The update manager can advance a checkpoint even when a handler returns an error.
	// Keep the handler alive on a recoverable failure until processing succeeds or the run is canceled.
	var inbound wire.Inbound
	var decoded bool
	for ctx.Err() == nil {
		var err error
		if !decoded {
			inbound, err = conn.inbound(ctx, entities, msg)
			decoded = err == nil
		}
		if err == nil && inbound.ID != "" {
			err = emit(ctx, inbound)
		}
		if err == nil {
			return nil
		}
		if conn.handleSessionLoss(err) {
			return err
		}
		if ctx.Err() == nil {
			a.log.WarnContext(ctx, "Telegram update processing failed", "error_type", fmt.Sprintf("%T", err))
		}
		if !waitFor(ctx, retryDelay(err, inboundRetry)) {
			break
		}
	}
	return ctx.Err()
}

type peerHashes interface {
	GetChannelAccessHash(context.Context, int64, int64) (int64, bool, error)
	GetUserAccessHash(context.Context, int64, int64) (int64, bool, error)
	SetChannelAccessHash(context.Context, int64, int64, int64) error
}

type connection struct {
	options  Options
	context  context.Context
	cancel   context.CancelCauseFunc
	api      *tg.Client
	self     *tg.User
	hashes   peerHashes
	download downloadFunc
	authLost atomic.Bool
	active   atomic.Int64
}

func (c *connection) handleSessionLoss(err error) bool {
	if !sessionLost(err) {
		return false
	}
	c.authLost.Store(true)
	c.cancel(err)
	return true
}

func (c *connection) inputPeer(ctx context.Context, id constant.TDLibPeerID) (tg.InputPeerClass, error) {
	switch {
	case id.IsUser():
		hash, _, err := c.hashes.GetUserAccessHash(ctx, c.self.ID, id.ToPlain())
		return &tg.InputPeerUser{UserID: id.ToPlain(), AccessHash: hash}, err
	case id.IsChat():
		return &tg.InputPeerChat{ChatID: id.ToPlain()}, nil
	case id.IsChannel():
		hash, _, err := c.hashes.GetChannelAccessHash(ctx, c.self.ID, id.ToPlain())
		return &tg.InputPeerChannel{ChannelID: id.ToPlain(), AccessHash: hash}, err
	default:
		return nil, errInvalidPeer
	}
}

type peerSender struct {
	adapter *Adapter
	peer    string
}

func (p *peerSender) resolve(ctx context.Context) (*connection, tg.InputPeerClass, error) {
	p.adapter.mu.RLock()
	conn := p.adapter.active
	p.adapter.mu.RUnlock()
	if conn == nil || conn.context.Err() != nil {
		return nil, nil, wire.ErrUnavailable
	}
	id, err := strconv.ParseInt(p.peer, 10, 64)
	if err != nil {
		return nil, nil, errInvalidPeer
	}
	peer, err := conn.inputPeer(ctx, constant.TDLibPeerID(id))
	return conn, peer, err
}

func (p *peerSender) ResolveTopic(ctx context.Context, replyKey string) (int, error) {
	id, _ := replyMessageID(replyKey)
	if id == 0 {
		return 0, nil
	}
	conn, peer, err := p.resolve(ctx)
	if err != nil {
		return 0, err
	}
	switch peer := peer.(type) {
	case *tg.InputPeerUser:
		if !conn.self.BotForumView {
			return 0, nil
		}
	case *tg.InputPeerChannel:
		group, err := conn.getChannel(ctx, peer)
		if err != nil {
			conn.handleSessionLoss(err)
			return 0, errors.Join(wire.ErrUnavailable, err)
		}
		if group == nil || !group.Forum || !group.Megagroup {
			return 0, nil
		}
	default:
		return 0, nil
	}
	lookup, err := conn.lookupMessage(ctx, peer, id)
	if err != nil {
		conn.handleSessionLoss(err)
		return 0, errors.Join(wire.ErrUnavailable, err)
	}
	msg := lookup.message
	if msg == nil || strconv.FormatInt(int64(telegramPeerID(msg.PeerID)), 10) != p.peer {
		return 0, nil
	}
	return forumTopicID(msg), nil
}

func (p *peerSender) Send(ctx context.Context, options wire.SendOptions, text string) error {
	replyID, err := replyMessageID(options.ReplyKey)
	if err != nil {
		return err
	}
	conn, peer, err := p.resolve(ctx)
	if err != nil {
		return err
	}
	return conn.sendText(ctx, peer, replyID, options.TopicID, text)
}

func (c *connection) sendText(ctx context.Context, peer tg.InputPeerClass, replyID, topicID int, text string) error {
	remaining := []rune(text)
	for first := true; len(remaining) > 0; first = false {
		count := min(2000, len(remaining))
		err := sendReply(replyID, topicID, func(reply tg.InputReplyToClass, id int64) error {
			send, cancel := context.WithTimeout(ctx, c.options.limits().HTTPTimeout)
			defer cancel()
			_, err := c.api.MessagesSendMessage(send, &tg.MessagesSendMessageRequest{
				Peer: peer, ReplyTo: reply, RandomID: id, Message: string(remaining[:count]),
			})
			return err
		})
		if err != nil {
			if errors.Is(err, wire.ErrQuoteUnavailable) {
				return err
			}
			if c.handleSessionLoss(err) && first {
				return wire.ErrUnavailable
			}
			return errors.New("Telegram text could not be sent")
		}
		remaining, replyID = remaining[count:], 0
	}
	return nil
}

func sendReply(replyID, topicID int, send func(tg.InputReplyToClass, int64) error) error {
	random, err := crypto.RandInt64(crypto.DefaultRand())
	if err != nil {
		return err
	}
	err = send(replyTarget(replyID, topicID), random)
	if replyID != 0 && tgerr.Is(err, "REPLY_MESSAGE_ID_INVALID", "MSG_ID_INVALID", "REPLY_TO_INVALID") {
		return wire.ErrQuoteUnavailable
	}
	return err
}

func replyMessageID(key string) (int, error) {
	if key == "" {
		return 0, nil
	}
	id, err := strconv.ParseInt(key, 10, 32)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != key {
		return 0, wire.ErrQuoteUnavailable
	}
	return int(id), nil
}

func replyTarget(replyID, topicID int) tg.InputReplyToClass {
	if replyID == 0 && topicID <= 1 {
		return nil
	}
	if replyID == 0 {
		// For a non-General forum topic, the topic root is the routing target.
		return &tg.InputReplyToMessage{ReplyToMsgID: topicID}
	}
	target := &tg.InputReplyToMessage{ReplyToMsgID: replyID}
	if topicID > 1 && topicID != replyID {
		target.SetTopMsgID(topicID)
	}
	return target
}

type typingSession struct {
	sender  *peerSender
	topicID int
}

func (p *peerSender) Typing(_ context.Context, options wire.TypingOptions) (wire.TypingSession, error) {
	return typingSession{sender: p, topicID: options.TopicID}, nil
}

func (s typingSession) SetTyping(ctx context.Context, active bool) error {
	conn, peer, err := s.sender.resolve(ctx)
	if err != nil {
		return err
	}
	var action tg.SendMessageActionClass = &tg.SendMessageCancelAction{}
	if active {
		action = &tg.SendMessageTypingAction{}
	}
	request := &tg.MessagesSetTypingRequest{Peer: peer, Action: action}
	if s.topicID > 1 {
		request.SetTopMsgID(s.topicID)
	}
	_, err = conn.api.MessagesSetTyping(ctx, request)
	if conn.handleSessionLoss(err) {
		return wire.ErrUnavailable
	}
	return err
}
