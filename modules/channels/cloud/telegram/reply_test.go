package telegram

import (
	"context"
	"errors"
	"io"
	"testing"

	"clara/internal/selected/channels/cloud/wire"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/gotd/td/tgmock"
)

func TestInboundQuote(t *testing.T) {
	const author, bot, chat, target, incoming = 10, 123, 20, 55, 101
	user := &tg.PeerUser{UserID: author}
	group := &tg.PeerChat{ChatID: chat}
	otherGroup := &tg.PeerChat{ChatID: 21}
	photo := &tg.MessageMediaPhoto{Photo: &tg.Photo{ID: 77, AccessHash: 5, DCID: 4,
		FileReference: []byte("photo-ref"), Sizes: []tg.PhotoSizeClass{&tg.PhotoSize{Type: "m", W: 300, H: 200, Size: 20}},
	}}
	document := &tg.MessageMediaDocument{Document: &tg.Document{ID: 77, AccessHash: 5, DCID: 4,
		FileReference: []byte("doc-ref"), Size: 20, MimeType: "text/plain",
		Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: "report.txt"}},
	}}
	for _, test := range []struct {
		name                                string
		private, implicit, ours, pairing    bool
		groupProtected, lookupProtected     bool
		originalProtected, originalExpiring bool
		originalMissing, wrongPeer          bool
		lookupErr, downloadErr              error
		header                              tg.MessageReplyHeader
		media                               tg.MessageMediaClass
		wantDirected, wantResolver          bool
		wantEarlyLookups, wantLookups       int
		wantText, wantFile                  string
		wantDownload, wantError             bool
		wantSessionReset                    bool
	}{
		{name: "addressed reply quotes selected text and attaches photo", header: tg.MessageReplyHeader{ReplyToMsgID: target, QuoteText: " selected "}, media: photo,
			wantDirected: true, wantResolver: true, wantLookups: 1, wantText: "selected", wantFile: "photo.jpg", wantDownload: true},
		{name: "implicit reply to bot reuses routing lookup", implicit: true, ours: true, header: tg.MessageReplyHeader{ReplyToMsgID: target}, media: document,
			wantDirected: true, wantResolver: true, wantEarlyLookups: 1, wantLookups: 1, wantText: "original caption", wantFile: "report.txt", wantDownload: true},
		{name: "unaddressed group reply stays ignored", implicit: true, header: tg.MessageReplyHeader{ReplyToMsgID: target}, media: photo,
			wantEarlyLookups: 1, wantLookups: 1},
		{name: "private reply includes original text", private: true, header: tg.MessageReplyHeader{ReplyToMsgID: target},
			wantDirected: true, wantResolver: true, wantLookups: 1, wantText: "original caption"},
		{name: "other chat uses only attached data", header: tg.MessageReplyHeader{ReplyToMsgID: target, ReplyToPeerID: otherGroup, QuoteText: "external", ReplyMedia: document},
			wantDirected: true, wantResolver: true, wantText: "external", wantFile: "report.txt", wantDownload: true},
		{name: "external reply with hidden peer never looks up a local message", header: tg.MessageReplyHeader{ReplyToMsgID: target, ReplyFrom: tg.MessageFwdHeader{FromName: "external"}},
			wantDirected: true},
		{name: "attached reply media without visible source uses the supplied file reference", header: tg.MessageReplyHeader{ReplyToMsgID: target, ReplyMedia: photo},
			wantDirected: true, wantResolver: true, wantFile: "photo.jpg", wantDownload: true},
		{name: "forum root is only a routing target", header: tg.MessageReplyHeader{ForumTopic: true, ReplyToMsgID: target},
			wantDirected: true},
		{name: "actual forum reply includes original text", header: tg.MessageReplyHeader{ForumTopic: true, ReplyToMsgID: target, ReplyToTopID: 50},
			wantDirected: true, wantResolver: true, wantLookups: 1, wantText: "original caption"},
		{name: "pairing does not resolve a quote", pairing: true, header: tg.MessageReplyHeader{ReplyToMsgID: target, QuoteText: "ignored"},
			wantDirected: true},
		{name: "group protection blocks quoted content", header: tg.MessageReplyHeader{ReplyToMsgID: target, QuoteText: "ignored"}, groupProtected: true, media: photo,
			wantDirected: true},
		{name: "lookup checks protection of group from message response", header: tg.MessageReplyHeader{ReplyToMsgID: target, QuoteText: "ignored"}, lookupProtected: true, media: photo,
			wantDirected: true, wantResolver: true, wantLookups: 1},
		{name: "original is protected", header: tg.MessageReplyHeader{ReplyToMsgID: target, QuoteText: "ignored"}, originalProtected: true, media: document,
			wantDirected: true, wantResolver: true, wantLookups: 1},
		{name: "original is ephemeral", header: tg.MessageReplyHeader{ReplyToMsgID: target, QuoteText: "ignored"}, originalExpiring: true, media: photo,
			wantDirected: true, wantResolver: true, wantLookups: 1},
		{name: "view-once photo is not collected", header: tg.MessageReplyHeader{ReplyToMsgID: target}, media: &tg.MessageMediaPhoto{Photo: photo.Photo, TTLSeconds: 2147483647},
			wantDirected: true, wantResolver: true, wantLookups: 1},
		{name: "ephemeral reply header is respected", header: tg.MessageReplyHeader{ReplyToMsgID: target, QuoteText: "ignored", ReplyToEphemeral: true},
			wantDirected: true},
		{name: "wrong peer result is ignored", header: tg.MessageReplyHeader{ReplyToMsgID: target}, wrongPeer: true, media: photo,
			wantDirected: true, wantResolver: true, wantLookups: 1},
		{name: "missing original keeps explicit quote", header: tg.MessageReplyHeader{ReplyToMsgID: target, QuoteText: "selected"}, originalMissing: true,
			wantDirected: true, wantResolver: true, wantLookups: 1, wantText: "selected"},
		{name: "failed optional lookup keeps explicit quote", header: tg.MessageReplyHeader{ReplyToMsgID: target, QuoteText: "selected"}, lookupErr: tgerr.New(500, "INTERNAL"),
			wantDirected: true, wantResolver: true, wantLookups: 1, wantText: "selected", wantError: true},
		{name: "failed download keeps caption", header: tg.MessageReplyHeader{ReplyToMsgID: target}, media: document, downloadErr: errors.New("download failed"),
			wantDirected: true, wantResolver: true, wantLookups: 1, wantText: "original caption", wantDownload: true, wantError: true},
		{name: "expired session while downloading interrupts the connection", header: tg.MessageReplyHeader{ReplyToMsgID: target}, media: document, downloadErr: tgerr.New(401, "SESSION_REVOKED"),
			wantDirected: true, wantResolver: true, wantLookups: 1, wantDownload: true, wantError: true, wantSessionReset: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			var peer tg.PeerClass = group
			if test.private {
				peer = user
			}
			original := &tg.Message{ID: target, PeerID: peer, FromID: user, Message: " original caption ", Media: test.media, Out: test.ours, Noforwards: test.originalProtected}
			if test.originalExpiring {
				original.TTLPeriod = 60
			}
			if test.wrongPeer {
				original.PeerID = otherGroup
			}
			lookups, downloads := 0, 0
			conn := &connection{context: ctx, cancel: cancel, self: &tg.User{ID: bot, Username: "clara_bot"}, hashes: emptyHashes{}}
			conn.api = tg.NewClient(tgmock.Invoker(func(request bin.Encoder) (bin.Encoder, error) {
				lookups++
				req, ok := request.(*tg.MessagesGetMessagesRequest)
				if !ok || len(req.ID) != 1 || req.ID[0].(*tg.InputMessageID).ID != target {
					t.Fatalf("unexpected request: %+v", request)
				}
				if test.lookupErr != nil {
					return nil, test.lookupErr
				}
				result := &tg.MessagesMessages{Messages: []tg.MessageClass{original}}
				if test.originalMissing {
					result.Messages = []tg.MessageClass{&tg.MessageEmpty{ID: target}}
				}
				if test.lookupProtected {
					result.Chats = []tg.ChatClass{&tg.Chat{ID: chat, Photo: &tg.ChatPhotoEmpty{}, Noforwards: true}}
				}
				return result, nil
			}))
			conn.download = func(_ context.Context, dc int, input tg.InputFileLocationClass, dst io.Writer) error {
				downloads++
				if dc != 4 {
					t.Fatalf("download DC = %d", dc)
				}
				switch input := input.(type) {
				case *tg.InputPhotoFileLocation:
					if input.ID != 77 || input.ThumbSize != "m" || string(input.FileReference) != "photo-ref" {
						t.Fatalf("invalid photo location: %+v", input)
					}
				case *tg.InputDocumentFileLocation:
					if input.ID != 77 || string(input.FileReference) != "doc-ref" {
						t.Fatalf("invalid document location: %+v", input)
					}
				default:
					t.Fatalf("unexpected download location: %+v", input)
				}
				if test.downloadErr != nil {
					return test.downloadErr
				}
				_, err := io.WriteString(dst, "quoted attachment")
				return err
			}
			msg := &tg.Message{ID: incoming, PeerID: peer, FromID: user, Message: "new reply", ReplyTo: &test.header}
			if !test.implicit {
				msg.Entities = []tg.MessageEntityClass{&tg.MessageEntityMentionName{UserID: bot}}
			}
			if test.pairing {
				msg.Message = "/pair@clara_bot ABCD2345"
			}
			inbound, err := conn.inbound(ctx, tg.Entities{
				Users: map[int64]*tg.User{author: {ID: author}},
				Chats: map[int64]*tg.Chat{chat: {ID: chat, Noforwards: test.groupProtected}},
			}, msg)
			if err != nil || inbound.Directed != test.wantDirected || inbound.Text != msg.Message || (inbound.ResolveQuote != nil) != test.wantResolver {
				t.Fatalf("unexpected inbound: %+v, error %v", inbound, err)
			}
			if lookups != test.wantEarlyLookups || downloads != 0 {
				t.Fatalf("before resolution: %d lookups, %d downloads", lookups, downloads)
			}
			var quote wire.InboundQuote
			if inbound.ResolveQuote != nil {
				quote, err = inbound.ResolveQuote(ctx)
			}
			if quote.Text != test.wantText || (err != nil) != test.wantError || lookups != test.wantLookups || downloads > 1 || (downloads == 1) != test.wantDownload {
				t.Fatalf("quote %+v, error %v, %d lookups and %d downloads", quote, err, lookups, downloads)
			}
			if conn.authLost.Load() != test.wantSessionReset || (ctx.Err() != nil) != test.wantSessionReset {
				t.Fatalf("unexpected connection state: lost %v, err %v", conn.authLost.Load(), context.Cause(ctx))
			}
			if test.wantFile == "" {
				if len(quote.Files) != 0 {
					t.Fatalf("unexpected files: %+v", quote.Files)
				}
			} else if len(quote.Files) != 1 || quote.Files[0].Name != test.wantFile || string(quote.Files[0].Body) != "quoted attachment" {
				t.Fatalf("wrong quote file: %+v", quote.Files)
			}
		})
	}
}
