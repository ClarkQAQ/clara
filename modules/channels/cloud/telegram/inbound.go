package telegram

import (
	"context"
	"strconv"
	"strings"
	"unicode/utf16"

	"clara/internal/selected/channels/cloud/wire"
	"github.com/gotd/td/constant"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

func (c *connection) inbound(ctx context.Context, entities tg.Entities, msg *tg.Message) (wire.Inbound, error) {
	if msg.ID <= 0 || msg.Out || msg.Post {
		return wire.Inbound{}, nil
	}
	peer := telegramPeerID(msg.PeerID)
	if peer == 0 {
		return wire.Inbound{}, nil
	}
	group := !peer.IsUser()
	var protected bool
	if peer.IsChannel() {
		supergroup, err := c.supergroup(ctx, entities, peer)
		if err != nil || supergroup == nil {
			return wire.Inbound{}, err
		}
		protected = supergroup.Noforwards
	} else if chat := entities.Chats[peer.ToPlain()]; peer.IsChat() && chat != nil {
		protected = chat.Noforwards
	}
	source, allowed, err := c.source(ctx, entities, msg, peer)
	if err != nil || !allowed {
		return wire.Inbound{}, err
	}
	replyKey := strconv.Itoa(msg.ID)
	topicID := forumTopicID(msg)
	inbound := wire.Inbound{
		ID:       "mtproto:" + replyKey,
		Peer:     strconv.FormatInt(int64(peer), 10),
		Text:     strings.TrimSpace(msg.Message),
		ReplyKey: replyKey,
		Source:   source,
		Metadata: wire.InboundMetadata{NativeMessageID: replyKey, TopicID: topicID},
		Group:    group,
		Directed: !group,
	}
	if doc, sticker := locateSticker(msg.Media); sticker != nil {
		if inbound.Text == "" {
			inbound.Text = strings.TrimSpace("Telegram sticker " + sticker.Alt)
		}
		inbound.Collect = c.stickerCollector(doc)
	} else {
		inbound.Collect = c.mediaCollector(msg.Media)
	}
	if inbound.Text == "" && inbound.Collect == nil {
		return wire.Inbound{}, nil
	}
	if isPlainText(msg.Media) {
		inbound.PairingText = inbound.Text
		if !pairingAddress(c.self.Username, &inbound) {
			return wire.Inbound{}, nil
		}
	}
	if group && !inbound.Directed {
		inbound.Directed = directedAt(c.self, msg)
	}
	if reply, ok := msg.ReplyTo.(*tg.MessageReplyHeader); ok {
		if err := c.inboundReply(ctx, peer, reply, protected, &inbound); err != nil {
			return wire.Inbound{}, err
		}
	}
	inbound.Respond = func(ctx context.Context, text string) error {
		if c.context.Err() != nil {
			return wire.ErrUnavailable
		}
		input, err := c.inputPeer(ctx, peer)
		if err != nil {
			return err
		}
		return c.sendText(ctx, input, 0, topicID, text)
	}
	return inbound, nil
}

func forumTopicID(msg *tg.Message) int {
	reply, ok := msg.ReplyTo.(*tg.MessageReplyHeader)
	if !ok || !reply.ForumTopic {
		return 0
	}
	if reply.ReplyToTopID > 1 {
		return reply.ReplyToTopID
	}
	if reply.ReplyToMsgID > 1 && (reply.ReplyToPeerID == nil || telegramPeerID(reply.ReplyToPeerID) == telegramPeerID(msg.PeerID)) {
		return reply.ReplyToMsgID
	}
	return 0
}

func telegramPeerID(peer tg.PeerClass) constant.TDLibPeerID {
	var id constant.TDLibPeerID
	switch peer := peer.(type) {
	case *tg.PeerUser:
		id.User(peer.UserID)
	case *tg.PeerChat:
		id.Chat(peer.ChatID)
	case *tg.PeerChannel:
		id.Channel(peer.ChannelID)
	}
	if id.IsUser() || id.IsChat() || id.IsChannel() {
		return id
	}
	return 0
}

func (c *connection) supergroup(ctx context.Context, entities tg.Entities, id constant.TDLibPeerID) (*tg.Channel, error) {
	group := entities.Channels[id.ToPlain()]
	if group == nil {
		peer, err := c.inputPeer(ctx, id)
		if err != nil {
			return nil, err
		}
		group, err = c.getChannel(ctx, peer.(*tg.InputPeerChannel))
		if err != nil {
			return nil, err
		}
	}
	if group == nil || !group.Megagroup && !group.Gigagroup {
		return nil, nil
	}
	if hash, ok := group.GetAccessHash(); ok && !group.Min && hash != 0 {
		if err := c.hashes.SetChannelAccessHash(ctx, c.self.ID, group.ID, hash); err != nil {
			return nil, err
		}
	}
	return group, nil
}

func (c *connection) getChannel(ctx context.Context, channel *tg.InputPeerChannel) (*tg.Channel, error) {
	result, err := c.api.ChannelsGetChannels(ctx, []tg.InputChannelClass{&tg.InputChannel{
		ChannelID: channel.ChannelID, AccessHash: channel.AccessHash,
	}})
	if peerInaccessible(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, chat := range result.GetChats() {
		if group, ok := chat.(*tg.Channel); ok && group.ID == channel.ChannelID {
			return group, nil
		}
	}
	return nil, nil
}

func (c *connection) source(ctx context.Context, entities tg.Entities, msg *tg.Message, peer constant.TDLibPeerID) (wire.InboundSource, bool, error) {
	source := wire.InboundSource{Platform: "telegram", Chat: wire.ChatGroup}
	from := msg.FromID
	if peer.IsUser() {
		source.Chat = wire.ChatPrivate
		if from == nil {
			from = msg.PeerID
		}
	}
	switch from := from.(type) {
	case *tg.PeerUser:
		user, err := c.senderUser(ctx, entities, from.UserID)
		if err != nil || user == nil || user.Bot {
			return source, false, err
		}
		source.SenderKind = wire.SenderUser
		source.SenderID = strconv.FormatInt(user.ID, 10)
		source.SenderName = strings.TrimSpace(user.FirstName + " " + user.LastName)
		if source.SenderName == "" && user.Username != "" {
			source.SenderName = "@" + user.Username
		}
	case *tg.PeerChat:
		if id := telegramPeerID(from); id != 0 {
			source.SenderKind, source.SenderID = wire.SenderChat, strconv.FormatInt(int64(id), 10)
			if chat := entities.Chats[from.ChatID]; chat != nil {
				source.SenderName = strings.TrimSpace(chat.Title)
			}
		}
	case *tg.PeerChannel:
		if id := telegramPeerID(from); id != 0 {
			source.SenderKind, source.SenderID = wire.SenderChat, strconv.FormatInt(int64(id), 10)
			if channel := entities.Channels[from.ChannelID]; channel != nil {
				source.SenderName = strings.TrimSpace(channel.Title)
			}
		}
	}
	return source, true, nil
}

func (c *connection) senderUser(ctx context.Context, entities tg.Entities, userID int64) (*tg.User, error) {
	if userID <= 0 || userID == c.self.ID {
		return nil, nil
	}
	if user := entities.Users[userID]; user != nil {
		return user, nil
	}
	hash, _, err := c.hashes.GetUserAccessHash(ctx, c.self.ID, userID)
	if err != nil {
		return nil, err
	}
	users, err := c.api.UsersGetUsers(ctx, []tg.InputUserClass{&tg.InputUser{UserID: userID, AccessHash: hash}})
	if peerInaccessible(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, user := range users {
		if user, ok := user.(*tg.User); ok && user.ID == userID {
			return user, nil
		}
	}
	return nil, nil
}

func isPlainText(media tg.MessageMediaClass) bool {
	switch media.(type) {
	case nil, *tg.MessageMediaEmpty, *tg.MessageMediaWebPage:
		return true
	default:
		return false
	}
}

func pairingAddress(username string, inbound *wire.Inbound) bool {
	for command := range strings.FieldsSeq(inbound.PairingText) {
		name, target, hasTarget := strings.Cut(command, "@")
		if !strings.EqualFold(name, "/pair") {
			break
		}
		if (hasTarget && !strings.EqualFold(target, username)) || (!hasTarget && inbound.Group) {
			return false
		}
		inbound.Directed = true
		inbound.PairingCommand = true
		inbound.PairingText = strings.TrimSpace(inbound.PairingText[len(command):])
		break
	}
	return true
}

func directedAt(self *tg.User, message *tg.Message) bool {
	units := utf16.Encode([]rune(message.Message))
	for _, entity := range message.Entities {
		switch entity := entity.(type) {
		case *tg.MessageEntityMentionName:
			if entity.UserID == self.ID {
				return true
			}
		case *tg.MessageEntityMention:
			if strings.EqualFold(entityText(units, entity.Offset, entity.Length), "@"+self.Username) {
				return true
			}
		case *tg.MessageEntityBotCommand:
			if entity.Offset == 0 {
				_, target, found := strings.Cut(entityText(units, entity.Offset, entity.Length), "@")
				if found && strings.EqualFold(target, self.Username) {
					return true
				}
			}
		}
	}
	return false
}

func entityText(units []uint16, offset, length int) string {
	if offset < 0 || offset >= len(units) || length <= 0 || length > len(units)-offset {
		return ""
	}
	return string(utf16.Decode(units[offset : offset+length]))
}

type messageLookup struct {
	message   *tg.Message
	protected bool
}

func (c *connection) lookupMessage(ctx context.Context, peer tg.InputPeerClass, id int) (messageLookup, error) {
	ids := []tg.InputMessageClass{&tg.InputMessageID{ID: id}}
	var result tg.MessagesMessagesClass
	var err error
	if channel, ok := peer.(*tg.InputPeerChannel); ok {
		result, err = c.api.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{
			Channel: &tg.InputChannel{ChannelID: channel.ChannelID, AccessHash: channel.AccessHash},
			ID:      ids,
		})
	} else {
		result, err = c.api.MessagesGetMessages(ctx, ids)
	}
	if peerInaccessible(err) || tgerr.Is(err, "MESSAGE_ID_INVALID", "MSG_ID_INVALID") {
		return messageLookup{}, nil
	}
	if err != nil {
		return messageLookup{}, err
	}
	messages, ok := result.AsModified()
	if !ok {
		return messageLookup{}, nil
	}
	for _, raw := range messages.GetMessages() {
		if msg, ok := raw.(*tg.Message); ok && msg.ID == id {
			return messageLookup{message: msg, protected: protectedMessageChat(msg.PeerID, messages.GetChats())}, nil
		}
	}
	return messageLookup{}, nil
}

func protectedMessageChat(peer tg.PeerClass, chats []tg.ChatClass) bool {
	for _, chat := range chats {
		switch chat := chat.(type) {
		case *tg.Chat:
			if group, ok := peer.(*tg.PeerChat); ok && group.ChatID == chat.ID {
				return chat.Noforwards
			}
		case *tg.Channel:
			if group, ok := peer.(*tg.PeerChannel); ok && group.ChannelID == chat.ID {
				return chat.Noforwards
			}
		}
	}
	return false
}

func peerInaccessible(err error) bool {
	return tgerr.Is(err, "CHANNEL_INVALID", "CHANNEL_PRIVATE", "PEER_ID_INVALID", "USER_ID_INVALID",
		"INPUT_USER_DEACTIVATED", "USER_BANNED_IN_CHANNEL", "FROZEN_PARTICIPANT_MISSING")
}
