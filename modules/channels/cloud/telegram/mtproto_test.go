package telegram

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"clara/internal/selected/channels/cloud/wire"
	"clara/internal/selected/settings/cloud"
	"clara/pkg/util/transferidle"
	gotd "github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/dcs"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/gotd/td/tgtest"
	"github.com/gotd/td/tgtest/cluster"
	"github.com/gotd/td/transport"
)

func TestMTProtoRetainsCheckpointUntilAccepted(t *testing.T) {
	testMTProtoCheckpoint(t, 2)
}

func TestMTProtoMigratesDuringBotAuthorization(t *testing.T) {
	testMTProtoCheckpoint(t, 3)
}

func testMTProtoCheckpoint(t *testing.T, authDC int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	db, box, options := newStateTestStore(t, "")
	var timeout atomic.Int64
	timeout.Store(int64(10 * time.Second))
	options.Limits = func() runtimesettings.Limits {
		return runtimesettings.Limits{HTTPTimeout: time.Duration(timeout.Load())}
	}
	state := startTestState(t, db, box, options)
	fixture := cluster.NewCluster(cluster.Options{})
	fixture.DC(2, "telegram-entry")
	if authDC != 2 {
		fixture.DC(authDC, "telegram-authorization")
	}
	dispatch := fixture.Common()

	self := &tg.User{ID: options.BotID, Bot: true, Username: "clara_bot"}
	var authenticated atomic.Bool
	var redirects, authorizations, initializations atomic.Int32
	dispatch.HandleFunc(tg.UsersGetUsersRequestTypeID, func(server *tgtest.Server, req *tgtest.Request) error {
		if req.DC != authDC || !authenticated.Load() {
			return server.SendErr(req, tgerr.New(401, "AUTH_KEY_UNREGISTERED"))
		}
		return server.SendVector(req, self)
	})
	dispatch.HandleFunc(tg.AuthImportBotAuthorizationRequestTypeID, func(server *tgtest.Server, req *tgtest.Request) error {
		var rpc tg.AuthImportBotAuthorizationRequest
		if err := rpc.Decode(req.Buf); err != nil {
			return err
		}
		if rpc.APIID != options.APIID || rpc.APIHash != options.APIHash || rpc.BotAuthToken != options.BotToken {
			t.Error("bot login used the wrong credentials")
		}
		if req.DC != authDC {
			redirects.Add(1)
			return server.SendErr(req, tgerr.New(303, "USER_MIGRATE_3"))
		}
		authorizations.Add(1)
		authenticated.Store(true)
		return server.SendResult(req, &tg.AuthAuthorization{User: self})
	})
	const firstPTS = 1
	const nextPTS = 2
	dispatch.HandleFunc(tg.UpdatesGetStateRequestTypeID, func(server *tgtest.Server, req *tgtest.Request) error {
		if req.DC != authDC {
			t.Errorf("started updates in DC %d, want %d", req.DC, authDC)
		}
		initializations.Add(1)
		return server.SendResult(req, &tg.UpdatesState{Pts: firstPTS, Date: 100, Seq: 1})
	})
	dispatch.HandleFunc(tg.UpdatesGetDifferenceRequestTypeID, func(server *tgtest.Server, req *tgtest.Request) error {
		var rpc tg.UpdatesGetDifferenceRequest
		if err := rpc.Decode(req.Buf); err != nil {
			return err
		}
		if rpc.Pts != firstPTS {
			return server.SendResult(req, &tg.UpdatesDifferenceEmpty{Date: 101, Seq: 2})
		}
		user := &tg.User{ID: 17, FirstName: "Sender"}
		user.SetAccessHash(21)
		return server.SendResult(req, &tg.UpdatesDifference{
			NewMessages: []tg.MessageClass{&tg.Message{
				ID: 7, PeerID: &tg.PeerUser{UserID: user.ID}, Date: 101, Message: "recover me",
			}},
			Users: []tg.UserClass{user},
			State: tg.UpdatesState{Pts: nextPTS, Date: 101, Seq: 2},
		})
	})

	var msgID, randomID atomic.Int64
	var attempts, acknowledgements, downloads atomic.Int32
	dispatch.HandleFunc(tg.MessagesSendMessageRequestTypeID, func(server *tgtest.Server, req *tgtest.Request) error {
		var msg tg.MessagesSendMessageRequest
		if err := msg.Decode(req.Buf); err != nil {
			return err
		}
		if msg.Message == "wait for ack" {
			// Hold the result until after gotd's default five retry intervals.
			if attempts.Add(1) == 1 {
				msgID.Store(req.MsgID)
				randomID.Store(msg.RandomID)
			}
			if msgID.Load() != req.MsgID || randomID.Load() != msg.RandomID {
				t.Error("business message was replayed with a new identity")
			}
			if attempts.Load() < 7 {
				return nil
			}
			return server.SendResult(req, &tg.UpdateShortSentMessage{ID: 9})
		}
		acknowledgements.Add(1)
		return server.SendAck(req.RequestCtx, req.Session, req.MsgID)
	})
	dispatch.HandleFunc(tg.AuthExportAuthorizationRequestTypeID, func(server *tgtest.Server, req *tgtest.Request) error {
		return server.SendResult(req, &tg.AuthExportedAuthorization{ID: 123, Bytes: []byte("test")})
	})
	dispatch.HandleFunc(tg.AuthImportAuthorizationRequestTypeID, func(server *tgtest.Server, req *tgtest.Request) error {
		return server.SendResult(req, &tg.AuthAuthorization{User: self})
	})
	dispatch.HandleFunc(tg.UploadGetFileRequestTypeID, func(server *tgtest.Server, req *tgtest.Request) error {
		if req.DC != 2 {
			t.Errorf("wrong download DC %d", req.DC)
		}
		downloads.Add(1)
		if err := server.SendAck(req.RequestCtx, req.Session, req.MsgID); err != nil {
			return err
		}
		time.Sleep(350 * time.Millisecond)
		return server.SendResult(req, &tg.UploadFile{Type: &tg.StorageFileUnknown{}, Bytes: []byte("across DCs")})
	})

	startMTProtoFixture(t, ctx, fixture)
	newClient := func(clientOptions gotd.Options) *gotd.Client {
		clientOptions.DC = 2
		clientOptions.DCList = fixture.List()
		if clientOptions.Resolver == nil {
			clientOptions.Resolver = cancelResolver{fixture.Resolver()}
		}
		clientOptions.PublicKeys = fixture.Keys()
		clientOptions.RetryInterval = 100 * time.Millisecond
		return gotd.NewClient(options.APIID, options.APIHash, clientOptions)
	}
	bot := New(options, state, slog.New(slog.DiscardHandler))
	firstCtx, stopFirst := context.WithCancel(ctx)
	defer stopFirst()
	var firstReceived bool
	err := bot.connect(firstCtx, func(_ context.Context, inbound wire.Inbound) error {
		firstReceived = inbound.ID == "mtproto:7" && inbound.Peer == "17" && inbound.Text == "recover me"
		stopFirst()
		return errors.New("interrupted before persisting the inbound message")
	}, func(options gotd.Options) *gotd.Client { options.Resolver = nil; return newClient(options) })
	if !firstReceived || (err != nil && !errors.Is(err, context.Canceled)) {
		t.Fatalf("first delivery %v, redirects=%d, authorizations=%d, error %v", firstReceived, redirects.Load(), authorizations.Load(), err)
	}
	if checkpoint, found, err := state.GetState(ctx, options.BotID); err != nil || !found || checkpoint.Pts != firstPTS {
		t.Fatalf("unaccepted message advanced checkpoint: %+v, found %v, error %v", checkpoint, found, err)
	}
	if data, err := state.LoadSession(ctx); err != nil || len(data) == 0 {
		t.Fatalf("MTProto authorization was not saved: %v", err)
	}

	restarted := New(options, startTestState(t, db, box, options), slog.New(slog.DiscardHandler))
	secondCtx, stopSecond := context.WithCancel(ctx)
	defer stopSecond()
	received := make(chan wire.Inbound, 1)
	connected := make(chan error, 1)
	resolver := &recordingResolver{Resolver: fixture.Resolver(), primary: make(chan primaryTransport, 1), authDC: authDC}
	go func() {
		connected <- restarted.connect(secondCtx, func(_ context.Context, inbound wire.Inbound) error {
			received <- inbound
			return nil
		}, func(options gotd.Options) *gotd.Client {
			options.Resolver = cancelResolver{resolver}
			return newClient(options)
		})
	}()
	select {
	case inbound := <-received:
		if inbound.ID != "mtproto:7" || inbound.ReplyKey != "7" || restarted.Username() != self.Username {
			t.Fatalf("unexpected recovered update %+v, username %q", inbound, restarted.Username())
		}
	case err := <-connected:
		t.Fatalf("restarted connection ended: %v", err)
	case <-ctx.Done():
		t.Fatal("restarted connection did not resume updates")
	}

	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		checkpoint, _, err := state.GetState(ctx, options.BotID)
		if err != nil {
			t.Fatal(err)
		}
		if checkpoint.Pts == nextPTS {
			break
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatalf("accepted message did not advance checkpoint: %+v", checkpoint)
		}
	}
	if authDC != 2 && redirects.Load() != 1 {
		t.Fatalf("bot authorization redirected %d times", redirects.Load())
	}
	if authorizations.Load() != 1 || initializations.Load() != 1 {
		t.Fatalf("restart performed %d authorizations and %d fresh checkpoints", authorizations.Load(), initializations.Load())
	}
	if authDC == 2 {
		sender := restarted.ForPeer("-17")
		timeout.Store(int64(250 * time.Millisecond))
		if err := sender.Send(ctx, wire.SendOptions{}, "wait for result"); err == nil || acknowledgements.Load() != 1 {
			t.Fatalf("accepted but unanswered send: err=%v, ACKs=%d", err, acknowledgements.Load())
		}
		timeout.Store(int64(4 * time.Second))
		if err := sender.Send(ctx, wire.SendOptions{}, "wait for ack"); err != nil || attempts.Load() < 7 {
			t.Fatalf("delayed ACK: err=%v, attempts=%d", err, attempts.Load())
		}
	} else {
		restarted.mu.RLock()
		active := restarted.active
		restarted.mu.RUnlock()
		if active == nil {
			t.Fatal("connection not active")
		}
		timeout.Store(int64(200 * time.Millisecond))
		data, err := active.downloadAttachment(transferidle.WithTimeout(ctx, 8*time.Second), attachment{
			dc: 2, location: &tg.InputDocumentFileLocation{ID: 25, AccessHash: 26},
		})
		if err != nil || string(data) != "across DCs" || downloads.Load() != 1 {
			t.Fatalf("cross-DC transfer %q, %v, requests=%d", data, err, downloads.Load())
		}
		// Only new primary connections to the bot's auth DC indicate a reconnect.
	}
	select {
	case primary := <-resolver.primary:
		if primary.dc != authDC {
			t.Fatalf("reopened primary transport in DC %d, want %d", primary.dc, authDC)
		}
		if err := primary.conn.Close(); err != nil {
			t.Fatalf("closing active primary transport: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("no active primary transport recorded")
	}
	select {
	case err := <-connected:
		if !errors.Is(err, net.ErrClosed) && !errors.Is(err, io.EOF) && !errors.Is(err, syscall.ECONNRESET) {
			t.Fatalf("lost the transport failure when the active connection closed: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("active connection did not return after the transport closed")
	}
	if attempts := resolver.dials.Load(); attempts != 1 {
		t.Fatalf("client retried its active transport internally, made %d dials", attempts)
	}
}

type primaryTransport struct {
	dc   int
	conn transport.Conn
}

type recordingResolver struct {
	dcs.Resolver
	primary chan primaryTransport
	dials   atomic.Int32
	authDC  int
}

func (r *recordingResolver) Primary(ctx context.Context, dc int, list dcs.List) (transport.Conn, error) {
	if dc != r.authDC {
		return r.Resolver.Primary(ctx, dc, list)
	}
	r.dials.Add(1)
	conn, err := r.Resolver.Primary(ctx, dc, list)
	if err == nil {
		select {
		case r.primary <- primaryTransport{dc, conn}:
		default:
		}
	}
	return conn, err
}

func startMTProtoFixture(t *testing.T, ctx context.Context, fixture *cluster.Cluster) {
	t.Helper()
	serverDone := make(chan error, 1)
	serverCtx, stopServer := context.WithCancel(ctx)
	go func() { serverDone <- fixture.Up(serverCtx) }()
	t.Cleanup(func() {
		stopServer()
		if err := <-serverDone; err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			t.Error(err)
		}
	})
	select {
	case <-fixture.Ready():
	case <-ctx.Done():
		t.Fatal("local MTProto listener never started")
	}
}

func TestTelegramLargePDF(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	const size = 40 << 20
	pdf := make([]byte, size)
	copy(pdf, "%PDF-1.7\n")
	for offset := 1 << 10; offset < size; offset += 1 << 10 {
		pdf[offset] = byte(offset >> 10)
	}
	copy(pdf[size-6:], "%%EOF\n")
	fixture := cluster.NewCluster(cluster.Options{})
	fixture.DC(2, "telegram-pdf")
	fixture.Common().HandleFunc(tg.UploadGetFileRequestTypeID, func(server *tgtest.Server, req *tgtest.Request) error {
		var part tg.UploadGetFileRequest
		if err := part.Decode(req.Buf); err != nil {
			return err
		}
		if part.Offset < 0 || part.Offset > size || part.Limit <= 0 {
			return errors.New("invalid Telegram PDF chunk")
		}
		end := min(size, part.Offset+int64(part.Limit))
		return server.SendResult(req, &tg.UploadFile{Type: &tg.StorageFilePdf{}, Bytes: pdf[part.Offset:end]})
	})
	startMTProtoFixture(t, ctx, fixture)
	client := gotd.NewClient(1, "test", gotd.Options{
		DC: 2, DCList: fixture.List(), PublicKeys: fixture.Keys(), Resolver: cancelResolver{fixture.Resolver()},
	})
	err := client.Run(ctx, func(ctx context.Context) error {
		c := connection{download: downloadWith(client), options: Options{MaxUploadBytes: func() int64 { return 64 << 20 }}}
		doc := &tg.Document{ID: 42, DCID: 2, Size: size, MimeType: "application/pdf",
			Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: "report.pdf"}}}
		files, err := c.mediaCollector(&tg.MessageMediaDocument{Document: doc})(ctx)
		if err != nil {
			return err
		}
		if len(files) != 1 || files[0].Name != "report.pdf" || !bytes.Equal(files[0].Body, pdf) {
			return errors.New("Telegram PDF differs after MTProto download")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
