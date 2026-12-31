package telegram

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"clara/internal/selected/channels/cloud/wire"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/gotd/td/tgmock"
)

func TestInboundAddressing(t *testing.T) {
	ctx := t.Context()
	self := &tg.User{ID: 123, Bot: true, Username: "clara_bot"}
	known := tg.Entities{
		Users: map[int64]*tg.User{
			10: {ID: 10},
			99: {ID: 99, Bot: true},
		},
		Channels: map[int64]*tg.Channel{
			20: {ID: 20, Megagroup: true},
			40: {ID: 40, Broadcast: true},
		},
	}
	conn := &connection{context: ctx, self: self}
	user := &tg.PeerUser{UserID: 10}
	basic := &tg.PeerChat{ChatID: 20}
	supergroup := &tg.PeerChannel{ChannelID: 20}
	document := &tg.MessageMediaDocument{Document: &tg.Document{ID: 9, AccessHash: 10, MimeType: "text/plain"}}
	const pairCode = "ABCD2345"
	for _, test := range []struct {
		name                       string
		message                    tg.Message
		peer, text, pairingText    string
		directed, pairing, collect bool
	}{
		{"private", tg.Message{PeerID: user, Message: pairCode}, "10", pairCode, pairCode, true, false, false},
		{"private command", tg.Message{PeerID: user, Message: "/pair " + pairCode}, "10", "/pair " + pairCode, pairCode, true, true, false},
		{"group command", tg.Message{PeerID: supergroup, FromID: user, Message: "/pair@CLARA_BOT " + pairCode}, "-1000000000020", "/pair@CLARA_BOT " + pairCode, pairCode, true, true, false},
		{"wrong target", tg.Message{PeerID: basic, FromID: user, Message: "/pair@another_bot " + pairCode}, "", "", "", false, false, false},
		{"group shorthand", tg.Message{PeerID: basic, FromID: user, Message: "/pair " + pairCode}, "", "", "", false, false, false},
		{"ordinary group text", tg.Message{PeerID: basic, FromID: user, Message: "hi @clara_bot"}, "-20", "hi @clara_bot", "hi @clara_bot", false, false, false},
		{"utf16 mention", tg.Message{PeerID: basic, FromID: user, Message: "🙂 @clara_bot hi", Entities: []tg.MessageEntityClass{&tg.MessageEntityMention{Offset: 3, Length: 10}}}, "-20", "🙂 @clara_bot hi", "🙂 @clara_bot hi", true, false, false},
		{"invalid mention", tg.Message{PeerID: basic, FromID: user, Message: "🙂 @clara_bot hi", Entities: []tg.MessageEntityClass{&tg.MessageEntityMention{Offset: 3, Length: 100}}}, "-20", "🙂 @clara_bot hi", "🙂 @clara_bot hi", false, false, false},
		{"direct user mention", tg.Message{PeerID: basic, FromID: user, Message: "Clara", Entities: []tg.MessageEntityClass{&tg.MessageEntityMentionName{UserID: 123}}}, "-20", "Clara", "Clara", true, false, false},
		{"other bot", tg.Message{PeerID: basic, FromID: &tg.PeerUser{UserID: 99}, Message: pairCode}, "", "", "", false, false, false},
		{"ours", tg.Message{PeerID: basic, FromID: user, Message: pairCode, Out: true}, "", "", "", false, false, false},
		{"broadcast", tg.Message{PeerID: &tg.PeerChannel{ChannelID: 40}, Message: pairCode}, "", "", "", false, false, false},
		{"caption", tg.Message{PeerID: user, Message: pairCode, Media: document}, "10", pairCode, "", true, false, true},
		{"attachment only", tg.Message{PeerID: user, Media: document}, "10", "", "", true, false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.message.ID = 101
			got, err := conn.inbound(ctx, known, &test.message)
			if err != nil {
				t.Fatal(err)
			}
			if got.Peer != test.peer || got.Text != test.text || got.PairingText != test.pairingText || got.Directed != test.directed ||
				got.PairingCommand != test.pairing || (got.Collect != nil) != test.collect {
				t.Fatalf("inbound got %+v", got)
			}
			if test.peer != "" && (got.ID != "mtproto:101" || got.ReplyKey != "101" || got.Metadata.NativeMessageID != "101" ||
				got.Group != strings.HasPrefix(test.peer, "-") || got.Respond == nil) {
				t.Fatalf("inbound identity got %+v", got)
			}
		})
	}
}

func TestTelegramSenderSource(t *testing.T) {
	const userID = 10
	const groupID = 20
	const senderChannelID = 40
	const groupPeer = "-1000000000020"
	const senderChannelPeer = "-1000000000040"
	ctx := t.Context()
	conn := &connection{context: ctx, self: &tg.User{ID: 123, Bot: true, Username: "clara_bot"}}
	user := &tg.PeerUser{UserID: userID}
	group := &tg.PeerChannel{ChannelID: groupID}
	broadcast := &tg.PeerChannel{ChannelID: senderChannelID}
	entities := tg.Entities{
		Users: map[int64]*tg.User{userID: {ID: userID, FirstName: "Alice", LastName: "Chen", Username: "alice"}},
		Channels: map[int64]*tg.Channel{
			groupID:         {ID: groupID, Megagroup: true, Title: "Group name"},
			senderChannelID: {ID: senderChannelID, Broadcast: true, Title: "Channel name"},
		},
	}
	for _, test := range []struct {
		name           string
		peer, from     tg.PeerClass
		chat, kind, id string
		displayName    string
	}{
		{"private fallback", user, nil, wire.ChatPrivate, wire.SenderUser, "10", "Alice Chen"},
		{"group participant", group, user, wire.ChatGroup, wire.SenderUser, "10", "Alice Chen"},
		{"anonymous group actor", group, group, wire.ChatGroup, wire.SenderChat, groupPeer, "Group name"},
		{"send as channel", group, broadcast, wire.ChatGroup, wire.SenderChat, senderChannelPeer, "Channel name"},
		{"unknown group actor", group, nil, wire.ChatGroup, "", "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			message := &tg.Message{
				ID: 6, PeerID: test.peer, FromID: test.from, Message: "a forwarded message",
				FwdFrom: tg.MessageFwdHeader{FromID: &tg.PeerUser{UserID: 99}},
			}
			got, err := conn.inbound(ctx, entities, message)
			want := wire.InboundSource{Platform: "telegram", Chat: test.chat, SenderKind: test.kind, SenderID: test.id, SenderName: test.displayName}
			if err != nil || got.Source != want {
				t.Fatalf("source %+v, want %+v, error %v", got.Source, want, err)
			}
		})
	}

	var lookups int
	conn.hashes = emptyHashes{}
	conn.api = tg.NewClient(tgmock.Invoker(func(request bin.Encoder) (bin.Encoder, error) {
		lookups++
		rpc := request.(*tg.UsersGetUsersRequest)
		if rpc.ID[0].(*tg.InputUser).UserID != userID {
			t.Fatalf("wrong sender lookup: %+v", rpc)
		}
		return &tg.UserClassVector{Elems: []tg.UserClass{&tg.User{ID: userID, Username: "alice"}}}, nil
	}))
	got, err := conn.inbound(ctx, tg.Entities{Short: true}, &tg.Message{ID: 7, PeerID: user, Message: "short"})
	if err != nil || got.Source.SenderName != "@alice" || got.Source.SenderID != "10" || lookups != 1 {
		t.Fatalf("short source %+v, lookups %d, error %v", got.Source, lookups, err)
	}
}

func TestReplyToBotUsesSameChatAndOriginalAuthor(t *testing.T) {
	ctx := t.Context()
	bot := &tg.User{ID: 123, Bot: true, Username: "clara_bot"}
	user := &tg.PeerUser{UserID: 10}
	basic := &tg.PeerChat{ChatID: 20}
	supergroup := &tg.PeerChannel{ChannelID: 20}
	for _, test := range []struct {
		name, peerID string
		peer         tg.PeerClass
		replyPeer    tg.PeerClass
		originalPeer tg.PeerClass
		author       int64
		expected     bool
	}{
		{"old basic group reply", "-20", basic, nil, basic, bot.ID, true},
		{"old supergroup reply", "-1000000000020", supergroup, nil, supergroup, bot.ID, true},
		{"other author", "-20", basic, nil, basic, user.UserID, false},
		{"same message ID in a different group", "-20", basic, nil, &tg.PeerChat{ChatID: 21}, bot.ID, false},
		{"cross-chat reply", "-20", basic, &tg.PeerChat{ChatID: 21}, nil, bot.ID, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			api := tg.NewClient(tgmock.Invoker(func(request bin.Encoder) (bin.Encoder, error) {
				calls++
				original := &tg.Message{ID: 55, PeerID: test.originalPeer, FromID: &tg.PeerUser{UserID: test.author}, Message: "bot reply"}
				switch request := request.(type) {
				case *tg.MessagesGetMessagesRequest:
					if _, ok := test.peer.(*tg.PeerChat); !ok || request.ID[0].(*tg.InputMessageID).ID != 55 {
						t.Fatalf("wrong ordinary group message request: %+v", request)
					}
					return &tg.MessagesMessages{Messages: []tg.MessageClass{original}}, nil
				case *tg.ChannelsGetMessagesRequest:
					if _, ok := test.peer.(*tg.PeerChannel); !ok || request.Channel.(*tg.InputChannel).ChannelID != 20 ||
						request.Channel.(*tg.InputChannel).AccessHash != 0 || request.ID[0].(*tg.InputMessageID).ID != 55 {
						t.Fatalf("wrong supergroup message request: %+v", request)
					}
					return &tg.MessagesChannelMessages{Messages: []tg.MessageClass{original}}, nil
				default:
					t.Fatalf("unexpected request %T", request)
					return nil, nil
				}
			}))
			conn := &connection{context: ctx, api: api, self: bot, hashes: emptyHashes{}}
			msg := &tg.Message{ID: 101, PeerID: test.peer, FromID: user, Message: "reply",
				ReplyTo: &tg.MessageReplyHeader{ReplyToMsgID: 55, ReplyToPeerID: test.replyPeer}}
			got, err := conn.inbound(ctx, tg.Entities{
				Users:    map[int64]*tg.User{10: {ID: 10}},
				Channels: map[int64]*tg.Channel{20: {ID: 20, Megagroup: true}},
			}, msg)
			if err != nil || got.Directed != test.expected || got.Peer != test.peerID {
				t.Fatalf("got %+v, error %v", got, err)
			}
			if test.expected {
				if got.ResolveQuote == nil {
					t.Fatal("reply to bot has no quote resolver")
				}
				quote, err := got.ResolveQuote(ctx)
				if err != nil || quote.Text != "bot reply" || calls != 1 {
					t.Fatalf("quote %+v, %d lookups, error %v", quote, calls, err)
				}
			}
			if (calls == 0) != (test.replyPeer != nil) {
				t.Fatalf("made %d message lookups", calls)
			}
		})
	}
}

func TestSendExistingPeerAndReply(t *testing.T) {
	ctx := t.Context()
	for _, test := range []struct {
		peer string
		kind tg.InputPeerClass
	}{
		{"17", &tg.InputPeerUser{UserID: 17}},
		{"-17", &tg.InputPeerChat{ChatID: 17}},
		{"-1000000000017", &tg.InputPeerChannel{ChannelID: 17}},
	} {
		t.Run(test.peer, func(t *testing.T) {
			requests := 0
			api := tg.NewClient(tgmock.Invoker(func(request bin.Encoder) (bin.Encoder, error) {
				var req tg.MessagesSendMessageRequest
				decodeRequest(t, request, &req)
				requests++
				if req.Peer.String() != test.kind.String() || req.RandomID == 0 || req.Message != "reply" {
					t.Fatalf("wrong send request: %+v", req)
				}
				reply, ok := req.GetReplyTo()
				target, isMessage := reply.(*tg.InputReplyToMessage)
				if !ok || !isMessage || target.ReplyToMsgID != 123 {
					t.Fatalf("quote target not included: %+v", reply)
				}
				return &tg.UpdateShortSentMessage{ID: 99}, nil
			}))
			adapter := &Adapter{active: &connection{
				context: ctx, self: &tg.User{ID: 42}, api: api, hashes: emptyHashes{},
			}}
			if err := adapter.ForPeer(test.peer).Send(ctx, wire.SendOptions{ReplyKey: "123"}, "reply"); err != nil || requests != 1 {
				t.Fatalf("sent %d times, error %v", requests, err)
			}
		})
	}
	offline := &Adapter{}
	if err := offline.ForPeer("17").Send(ctx, wire.SendOptions{}, "waiting"); !errors.Is(err, wire.ErrUnavailable) {
		t.Fatalf("offline send: %v", err)
	}
}

func decodeRequest(t *testing.T, source bin.Encoder, target bin.Decoder) {
	t.Helper()
	var encoded bin.Buffer
	if err := source.Encode(&encoded); err != nil {
		t.Fatal(err)
	}
	if err := target.Decode(&encoded); err != nil {
		t.Fatal(err)
	}
}

func TestSendTextUsesTopicWithOptionalQuote(t *testing.T) {
	for _, test := range []struct {
		name     string
		options  wire.SendOptions
		text     string
		expected []tg.InputReplyToClass
	}{
		{name: "plain", text: "hello", expected: []tg.InputReplyToClass{nil}},
		{name: "general topic", options: wire.SendOptions{TopicID: 1}, text: "hello", expected: []tg.InputReplyToClass{nil}},
		{name: "topic chunks", options: wire.SendOptions{TopicID: 50}, text: strings.Repeat("🙂", 2001),
			expected: []tg.InputReplyToClass{&tg.InputReplyToMessage{ReplyToMsgID: 50}, &tg.InputReplyToMessage{ReplyToMsgID: 50}}},
		{name: "topic quote", options: wire.SendOptions{ReplyKey: "123", TopicID: 50}, text: "hello",
			expected: []tg.InputReplyToClass{&tg.InputReplyToMessage{ReplyToMsgID: 123, TopMsgID: 50}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			peer := &tg.InputPeerChannel{ChannelID: 17}
			var calls int
			var sent strings.Builder
			api := tg.NewClient(tgmock.Invoker(func(request bin.Encoder) (bin.Encoder, error) {
				var req tg.MessagesSendMessageRequest
				decodeRequest(t, request, &req)
				if calls >= len(test.expected) || req.Peer.String() != peer.String() || req.RandomID == 0 {
					t.Fatalf("unexpected send request: %+v", req)
				}
				want := test.expected[calls]
				calls++
				reply, hasReply := req.GetReplyTo()
				actual, _ := reply.(*tg.InputReplyToMessage)
				if want == nil {
					if hasReply || reply != nil {
						t.Fatalf("unrequested quote: %+v", actual)
					}
				} else {
					expected := want.(*tg.InputReplyToMessage)
					if !hasReply || actual == nil || actual.ReplyToMsgID != expected.ReplyToMsgID {
						t.Fatalf("reply target %+v, want %+v", actual, expected)
					}
					if top, ok := actual.GetTopMsgID(); top != expected.TopMsgID || ok != (expected.TopMsgID != 0) {
						t.Fatalf("topic ID %d present=%v, want %d", top, ok, expected.TopMsgID)
					}
				}
				sent.WriteString(req.Message)
				return &tg.UpdateShortSentMessage{ID: 99}, nil
			}))
			adapter := &Adapter{active: &connection{context: ctx, api: api, self: &tg.User{ID: 42}, hashes: emptyHashes{}}}
			if err := adapter.ForPeer("-1000000000017").Send(ctx, test.options, test.text); err != nil ||
				calls != len(test.expected) || sent.String() != test.text {
				t.Fatalf("sent %d requests, matched text %t, error %v", calls, sent.String() == test.text, err)
			}
		})
	}
}

func TestSendTextRejectsUnavailableQuote(t *testing.T) {
	for _, test := range []struct {
		name, replyKey, rpcError string
		topicID                  int
	}{
		{name: "malformed ID", replyKey: "unknown"},
		{name: "negative ID", replyKey: "-9", topicID: 50},
		{name: "ID over int32", replyKey: "2147483648"},
		{name: "deleted private target", replyKey: "123", rpcError: "REPLY_MESSAGE_ID_INVALID"},
		{name: "deleted topic target", replyKey: "123", rpcError: "MSG_ID_INVALID", topicID: 50},
		{name: "deleted explicitly quoted topic root", replyKey: "50", rpcError: "REPLY_TO_INVALID", topicID: 50},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			var calls int
			api := tg.NewClient(tgmock.Invoker(func(request bin.Encoder) (bin.Encoder, error) {
				calls++
				var req tg.MessagesSendMessageRequest
				decodeRequest(t, request, &req)
				if calls > 1 || req.ReplyTo == nil || test.rpcError == "" {
					t.Fatalf("unexpected send while rejecting quote: %+v", req)
				}
				return nil, tgerr.New(400, test.rpcError)
			}))
			adapter := &Adapter{active: &connection{context: ctx, api: api, self: &tg.User{ID: 42}, hashes: emptyHashes{}}}
			peer := "17"
			if test.topicID != 0 {
				peer = "-1000000000017"
			}
			options := wire.SendOptions{ReplyKey: test.replyKey, TopicID: test.topicID}
			err := adapter.ForPeer(peer).Send(ctx, options, "must quote")
			if !errors.Is(err, wire.ErrQuoteUnavailable) || (calls == 1) != (test.rpcError != "") {
				t.Fatalf("sent %d requests, error %v", calls, err)
			}
		})
	}
}

func TestInboundForumTopicAndPairingConfirmation(t *testing.T) {
	ctx := t.Context()
	for _, test := range []struct {
		name       string
		header     *tg.MessageReplyHeader
		expectedID int
	}{
		{name: "normal thread", header: &tg.MessageReplyHeader{ReplyToTopID: 50, ReplyToMsgID: 65}},
		{name: "forum root", header: &tg.MessageReplyHeader{ForumTopic: true, ReplyToMsgID: 50}, expectedID: 50},
		{name: "reply in forum topic", header: &tg.MessageReplyHeader{ForumTopic: true, ReplyToTopID: 50, ReplyToMsgID: 65}, expectedID: 50},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls int
			api := tg.NewClient(tgmock.Invoker(func(request bin.Encoder) (bin.Encoder, error) {
				req := request.(*tg.MessagesSendMessageRequest)
				reply, _ := req.ReplyTo.(*tg.InputReplyToMessage)
				if test.expectedID == 0 && req.ReplyTo != nil || test.expectedID > 0 &&
					(reply == nil || reply.ReplyToMsgID != test.expectedID || reply.TopMsgID != 0) {
					t.Fatalf("incorrect confirmation target: %+v", reply)
				}
				calls++
				return &tg.UpdateShortSentMessage{ID: 99}, nil
			}))
			conn := &connection{context: ctx, api: api, self: &tg.User{ID: 42, Username: "clara_bot"}, hashes: emptyHashes{}}
			user := &tg.PeerUser{UserID: 10}
			msg := &tg.Message{ID: 101, PeerID: &tg.PeerChannel{ChannelID: 20}, FromID: user,
				Message: "/pair@clara_bot ABCD2345", ReplyTo: test.header}
			got, err := conn.inbound(ctx, tg.Entities{
				Users:    map[int64]*tg.User{10: {ID: 10}},
				Channels: map[int64]*tg.Channel{20: {ID: 20, Megagroup: true, Forum: true}},
			}, msg)
			if err != nil || !got.PairingCommand || got.Metadata.TopicID != test.expectedID {
				t.Fatalf("inbound %+v, error %v", got, err)
			}
			if err := got.Respond(ctx, "Linked"); err != nil || calls != 1 {
				t.Fatalf("sent %d confirmations, error %v", calls, err)
			}
		})
	}
}

func TestResolveLegacyForumTopic(t *testing.T) {
	ctx := t.Context()
	for _, test := range []struct {
		name, peer      string
		forum, private  bool
		messagePeer     tg.PeerClass
		want, wantCalls int
		lookupErr       error
	}{
		{name: "private", peer: "17"},
		{name: "basic group", peer: "-17"},
		{name: "ordinary supergroup", peer: "-1000000000017", wantCalls: 1},
		{name: "forum supergroup", peer: "-1000000000017", forum: true,
			messagePeer: &tg.PeerChannel{ChannelID: 17}, want: 50, wantCalls: 2},
		{name: "private forum", peer: "17", forum: true, private: true,
			messagePeer: &tg.PeerUser{UserID: 17}, want: 50, wantCalls: 1},
		{name: "other private chat", peer: "17", forum: true, private: true,
			messagePeer: &tg.PeerUser{UserID: 19}, wantCalls: 1},
		{name: "missing target", peer: "-1000000000017", forum: true, wantCalls: 2},
		{name: "temporarily unavailable", peer: "-1000000000017", forum: true, wantCalls: 2, lookupErr: tgerr.New(500, "INTERNAL")},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			api := tg.NewClient(tgmock.Invoker(func(request bin.Encoder) (bin.Encoder, error) {
				calls++
				messages := []tg.MessageClass{&tg.MessageEmpty{ID: 65}}
				if test.messagePeer != nil {
					messages = []tg.MessageClass{&tg.Message{ID: 65, PeerID: test.messagePeer,
						ReplyTo: &tg.MessageReplyHeader{ForumTopic: true, ReplyToTopID: 50, ReplyToMsgID: 60}}}
				}
				switch request := request.(type) {
				case *tg.ChannelsGetChannelsRequest:
					channel := &tg.Channel{ID: 17, Photo: &tg.ChatPhotoEmpty{}, Megagroup: true, Forum: test.forum}
					return &tg.MessagesChats{Chats: []tg.ChatClass{channel}}, nil
				case *tg.ChannelsGetMessagesRequest:
					if request.ID[0].(*tg.InputMessageID).ID != 65 {
						t.Fatalf("wrong forum message ID: %+v", request.ID)
					}
					return &tg.MessagesChannelMessages{Messages: messages}, test.lookupErr
				case *tg.MessagesGetMessagesRequest:
					return &tg.MessagesMessages{Messages: messages}, test.lookupErr
				default:
					t.Fatalf("unexpected request %T", request)
					return nil, nil
				}
			}))
			adapter := &Adapter{active: &connection{context: ctx, api: api, self: &tg.User{ID: 42, BotForumView: test.private}, hashes: emptyHashes{}}}
			got, err := adapter.ForPeer(test.peer).(wire.TopicResolver).ResolveTopic(ctx, "65")
			if got != test.want || calls != test.wantCalls || (err == nil) != (test.lookupErr == nil) ||
				(test.lookupErr != nil && !errors.Is(err, wire.ErrUnavailable)) {
				t.Fatalf("topic %d, made %d requests, error %v", got, calls, err)
			}
		})
	}
}

func TestTypingActionsTargetTheChatAndTopic(t *testing.T) {
	ctx := t.Context()
	for _, test := range []struct {
		peer  string
		input tg.InputPeerClass
		topic int
	}{
		{peer: "17", input: &tg.InputPeerUser{UserID: 17}},
		{peer: "-17", input: &tg.InputPeerChat{ChatID: 17}},
		{peer: "-1000000000017", input: &tg.InputPeerChannel{ChannelID: 17}, topic: 50},
	} {
		t.Run(test.peer, func(t *testing.T) {
			adapter := &Adapter{}
			session, err := adapter.ForPeer(test.peer).(wire.TypingSender).Typing(ctx, wire.TypingOptions{TopicID: test.topic})
			if err != nil {
				t.Fatal(err)
			}
			if err := session.SetTyping(ctx, true); !errors.Is(err, wire.ErrUnavailable) {
				t.Fatalf("typing on disconnected bot: %v", err)
			}
			for _, active := range []bool{true, false} {
				var calls int
				api := tg.NewClient(tgmock.Invoker(func(request bin.Encoder) (bin.Encoder, error) {
					req := request.(*tg.MessagesSetTypingRequest)
					_, typing := req.Action.(*tg.SendMessageTypingAction)
					_, cancel := req.Action.(*tg.SendMessageCancelAction)
					if req.Peer.String() != test.input.String() || req.TopMsgID != test.topic || typing != active || cancel == active {
						t.Fatalf("incorrect typing action: %+v", req)
					}
					calls++
					return &tg.BoolTrue{}, nil
				}))
				adapter.active = &connection{context: ctx, api: api, self: &tg.User{ID: 42}, hashes: emptyHashes{}}
				if err := session.SetTyping(ctx, active); err != nil || calls != 1 {
					t.Fatalf("typing=%t made %d requests, error %v", active, calls, err)
				}
			}
		})
	}
}

func TestMediaRoundTrip(t *testing.T) {
	ctx := t.Context()
	const payload = "payload"
	var reads, uploads, sends int
	api := tg.NewClient(tgmock.Invoker(func(request bin.Encoder) (bin.Encoder, error) {
		switch request := request.(type) {
		case *tg.UploadSaveFilePartRequest:
			uploads++
			if string(request.Bytes) != payload || request.FilePart != 0 {
				t.Fatalf("upload %+v", request)
			}
			return &tg.BoolTrue{}, nil
		case *tg.MessagesSendMediaRequest:
			sends++
			var req tg.MessagesSendMediaRequest
			decodeRequest(t, request, &req)
			doc := req.Media.(*tg.InputMediaUploadedDocument)
			if req.Peer.(*tg.InputPeerUser).UserID != 10 || !doc.ForceFile ||
				doc.MimeType != "text/plain" || doc.Attributes[0].(*tg.DocumentAttributeFilename).FileName != "test.txt" {
				t.Fatalf("send document: %+v", req)
			}
			value, hasReply := req.GetReplyTo()
			if sends == 1 || sends == 3 {
				reply, _ := value.(*tg.InputReplyToMessage)
				if !hasReply || reply == nil || reply.ReplyToMsgID != 8 || reply.TopMsgID != 5 {
					t.Fatalf("send document quote: %+v", reply)
				}
			} else if hasReply || sends != 2 {
				t.Fatalf("unexpected document send: %+v", req)
			}
			if sends == 3 {
				return nil, tgerr.New(400, "REPLY_MESSAGE_ID_INVALID")
			}
			return &tg.UpdateShortSentMessage{ID: 99}, nil
		default:
			t.Fatalf("unexpected request %T", request)
			return nil, nil
		}
	}))
	conn := &connection{
		context: ctx, self: &tg.User{ID: 42}, api: api, hashes: emptyHashes{},
		download: func(_ context.Context, dc int, location tg.InputFileLocationClass, writer io.Writer) error {
			reads++
			doc := location.(*tg.InputDocumentFileLocation)
			if doc.ID != 25 || doc.AccessHash != 26 || dc != 2 {
				t.Fatalf("wrong download location: %+v in data center %d", doc, dc)
			}
			_, err := io.WriteString(writer, payload)
			return err
		},
	}
	media := &tg.MessageMediaDocument{Document: &tg.Document{ID: 25, AccessHash: 26, DCID: 2, Size: int64(len(payload)), MimeType: "text/plain",
		Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: "test.txt"}}}}
	collect := conn.mediaCollector(media)
	if reads != 0 || collect == nil {
		t.Fatal("download was not deferred")
	}
	files, err := collect(ctx)
	if err != nil || len(files) != 1 || string(files[0].Body) != payload {
		t.Fatalf("received %+v, error %v", files, err)
	}
	adapter := &Adapter{active: conn}
	sender := adapter.ForPeer("10").(wire.FileSender)
	if err := sender.SendFile(ctx, wire.SendOptions{ReplyKey: "8", TopicID: 5}, files[0]); err != nil {
		t.Fatal(err)
	}
	if err := sender.SendFile(ctx, wire.SendOptions{}, files[0]); err != nil || reads != 1 || uploads != 2 || sends != 2 {
		t.Fatalf("received %d, uploaded %d, sent %d, error %v", reads, uploads, sends, err)
	}
	if err := sender.SendFile(ctx, wire.SendOptions{ReplyKey: "x"}, files[0]); !errors.Is(err, wire.ErrQuoteUnavailable) || uploads != 2 || sends != 2 {
		t.Fatalf("malformed quote: uploaded %d, sent %d, error %v", uploads, sends, err)
	}
	if err := sender.SendFile(ctx, wire.SendOptions{ReplyKey: "8", TopicID: 5}, files[0]); !errors.Is(err, wire.ErrQuoteUnavailable) || uploads != 3 || sends != 3 {
		t.Fatalf("deleted quote: uploaded %d, sent %d, error %v", uploads, sends, err)
	}

	const downloadLimit = 64
	conn.options.MaxUploadBytes = func() int64 { return downloadLimit }
	var oversized *wire.FileSizeError
	media.Document.(*tg.Document).Size = downloadLimit + 1
	if _, err := conn.mediaCollector(media)(ctx); !errors.As(err, &oversized) || reads != 1 {
		t.Fatalf("downloaded oversize media: %d calls, error %v", reads, err)
	}
	oversize := make([]byte, downloadLimit+1)
	if n, err := (&limitedDownload{limit: downloadLimit}).Write(oversize); n != 0 || !errors.As(err, &oversized) {
		t.Fatalf("oversize body wrote %d bytes, error %v", n, err)
	}
}

func TestReceiveRetriesAndHonorsCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		conn := &connection{context: ctx, self: &tg.User{ID: 42}}
		bot := &Adapter{log: slog.New(slog.DiscardHandler)}
		msg := &tg.Message{ID: 1, PeerID: &tg.PeerUser{UserID: 17}, Message: "incoming"}
		start := time.Now()
		var attempts int
		err := bot.receive(ctx, conn, tg.Entities{Users: map[int64]*tg.User{17: {ID: 17}}}, msg, func(_ context.Context, got wire.Inbound) error {
			attempts++
			if got.ID != "mtproto:1" {
				t.Fatalf("wrong recovered message: %+v", got)
			}
			if attempts == 3 {
				cancel()
			}
			return errors.New("temporary database error")
		})
		if !errors.Is(err, context.Canceled) || attempts != 3 || time.Since(start) != 2*inboundRetry {
			t.Fatalf("attempts %d, duration %s, error %v", attempts, time.Since(start), err)
		}
	})
}

func TestValidIdentity(t *testing.T) {
	if !validIdentity(&tg.User{ID: 42, Bot: true, Username: "clara_bot"}, 42) ||
		validIdentity(&tg.User{ID: 42, Username: "clara_bot"}, 42) ||
		validIdentity(&tg.User{ID: 43, Bot: true, Username: "clara_bot"}, 42) ||
		validIdentity(&tg.User{ID: 42, Bot: true}, 42) {
		t.Fatal("accepted the wrong logged-in identity")
	}
}

func TestTelegramConnectionDiagnostics(t *testing.T) {
	const secret = "123456:fixture-secret"
	for _, tc := range []struct {
		err    error
		reason string
		code   int
		rpc    string
	}{
		{fmt.Errorf("read %s: %w", secret, io.EOF), "connection_closed", 0, ""},
		{fmt.Errorf("dial %s: %w", secret, syscall.ECONNREFUSED), "connection_refused", 0, ""},
		{fmt.Errorf("login %s: %w", secret, tgerr.New(400, "ACCESS_TOKEN_INVALID")), "rpc_error", 400, "ACCESS_TOKEN_INVALID"},
		{errors.Join(errSessionLost, tgerr.New(401, "SESSION_REVOKED")), "rpc_error", 401, "SESSION_REVOKED"},
		{tgerr.New(400, secret), "rpc_error", 400, ""},
		{errIdentity, "bot_identity_mismatch", 0, ""},
	} {
		attrs := make(map[string]slog.Value)
		for _, attr := range telegramErrorAttrs(tc.err) {
			attrs[attr.Key] = attr.Value
			if strings.Contains(attr.Value.String(), secret) {
				t.Fatal("connection diagnostics exposed a credential")
			}
		}
		code, hasCode := attrs["rpc_code"]
		rpc, hasRPC := attrs["rpc_error"]
		if attrs["reason"].String() != tc.reason || hasCode != (tc.code != 0) || hasRPC != (tc.rpc != "") ||
			hasCode && !code.Equal(slog.IntValue(tc.code)) || hasRPC && rpc.String() != tc.rpc {
			t.Errorf("wrong connection diagnostics: %v", attrs)
		}
	}
}

type emptyHashes struct{}

func (emptyHashes) GetUserAccessHash(context.Context, int64, int64) (int64, bool, error) {
	return 0, false, nil
}

func (emptyHashes) GetChannelAccessHash(context.Context, int64, int64) (int64, bool, error) {
	return 0, true, nil
}

func (emptyHashes) SetChannelAccessHash(context.Context, int64, int64, int64) error {
	return nil
}

func TestReceiveSkipsInaccessibleSenderAndRespectsFloodWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		api := tg.NewClient(tgmock.Invoker(func(request bin.Encoder) (bin.Encoder, error) {
			if _, ok := request.(*tg.UsersGetUsersRequest); !ok {
				t.Fatalf("unexpected request %T", request)
			}
			calls++
			if calls == 1 {
				return nil, tgerr.New(420, "FLOOD_WAIT_7")
			}
			return nil, tgerr.New(400, "PEER_ID_INVALID")
		}))
		ctx := t.Context()
		conn := &connection{context: ctx, self: &tg.User{ID: 42}, api: api, hashes: emptyHashes{}}
		bot := &Adapter{log: slog.New(slog.DiscardHandler)}
		msg := &tg.Message{ID: 1, PeerID: &tg.PeerUser{UserID: 17}, Message: "incoming"}
		started := time.Now()
		err := bot.receive(ctx, conn, tg.Entities{}, msg, func(context.Context, wire.Inbound) error {
			t.Fatal("inaccessible sender was routed")
			return nil
		})
		if err != nil || calls != 2 || time.Since(started) != 7*time.Second {
			t.Fatalf("lookup made %d attempts over %v, error %v", calls, time.Since(started), err)
		}
	})
}

func TestLargestProgressivePhoto(t *testing.T) {
	photo := &tg.Photo{ID: 50, AccessHash: 17, DCID: 2, Sizes: []tg.PhotoSizeClass{
		&tg.PhotoSize{Type: "m", W: 128, H: 128, Size: 30},
		&tg.PhotoSizeProgressive{Type: "y", W: 512, H: 512, Sizes: []int{60, 130, 280}},
		&tg.PhotoSize{Type: "s", W: 64, H: 64, Size: 10},
	}}
	file, ok := locateAttachment(&tg.MessageMediaPhoto{Photo: photo})
	if !ok || file.location.(*tg.InputPhotoFileLocation).ThumbSize != "y" || file.size != 280 || file.dc != 2 || file.file.Name != "photo.jpg" {
		t.Fatalf("selected photo %+v, available %v", file, ok)
	}
}
