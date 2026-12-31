package telegram

import (
	"context"
	"errors"
	"strings"

	"clara/internal/selected/channels/cloud/wire"
	"github.com/gotd/td/constant"
	"github.com/gotd/td/tg"
)

func (c *connection) inboundReply(ctx context.Context, peer constant.TDLibPeerID, reply *tg.MessageReplyHeader, protected bool, inbound *wire.Inbound) error {
	var lookup func(context.Context) (messageLookup, error)
	if reply.ReplyToMsgID > 0 && sameReplyChat(peer, reply) {
		lookup = func(ctx context.Context) (messageLookup, error) {
			ctx, cancel := context.WithTimeout(ctx, c.options.limits().HTTPTimeout)
			defer cancel()
			input, err := c.inputPeer(ctx, peer)
			if err != nil {
				return messageLookup{}, err
			}
			target, err := c.lookupMessage(ctx, input, reply.ReplyToMsgID)
			if target.message != nil && telegramPeerID(target.message.PeerID) != peer {
				return messageLookup{}, err
			}
			return target, err
		}
	}
	if !inbound.Directed && lookup != nil {
		target, err := lookup(ctx)
		if err != nil {
			return err
		}
		if target.message != nil {
			from, _ := target.message.FromID.(*tg.PeerUser)
			inbound.Directed = target.message.Out || from != nil && from.UserID == c.self.ID
		}
		lookup = func(context.Context) (messageLookup, error) { return target, nil }
	}
	if !inbound.Directed || inbound.PairingCommand || protected || reply.ReplyToEphemeral || reply.ReplyToScheduled {
		return nil
	}
	// Telegram also uses the topic root as a routing target for ordinary posts.
	if reply.ForumTopic && reply.ReplyToMsgID == inbound.Metadata.TopicID {
		lookup = nil
	}
	if lookup != nil || strings.TrimSpace(reply.QuoteText) != "" || reply.ReplyMedia != nil {
		inbound.ResolveQuote = func(ctx context.Context) (wire.InboundQuote, error) {
			return c.collectQuote(ctx, reply, lookup)
		}
	}
	return nil
}

func sameReplyChat(peer constant.TDLibPeerID, reply *tg.MessageReplyHeader) bool {
	if reply.ReplyToPeerID != nil {
		return telegramPeerID(reply.ReplyToPeerID) == peer
	}
	return reply.ReplyFrom.Zero() && reply.ReplyMedia == nil
}

func (c *connection) collectQuote(ctx context.Context, reply *tg.MessageReplyHeader, lookup func(context.Context) (messageLookup, error)) (wire.InboundQuote, error) {
	quote := wire.InboundQuote{Text: strings.TrimSpace(reply.QuoteText)}
	media := reply.ReplyMedia
	var lookupErr error
	if lookup != nil {
		var target messageLookup
		target, lookupErr = lookup(ctx)
		if lookupErr != nil && c.handleSessionLoss(lookupErr) {
			return wire.InboundQuote{}, lookupErr
		}
		if target.protected {
			return wire.InboundQuote{}, nil
		}
		if original := target.message; original != nil {
			if original.Noforwards || original.TTLPeriod > 0 {
				return wire.InboundQuote{}, nil
			}
			if quote.Text == "" {
				quote.Text = strings.TrimSpace(original.Message)
			}
			if original.Media != nil {
				media = original.Media
			}
		}
	}
	if expiringQuoteMedia(media) {
		return wire.InboundQuote{}, lookupErr
	}
	if collect := c.mediaCollector(media); collect != nil {
		var downloadErr error
		quote.Files, downloadErr = collect(ctx)
		if downloadErr != nil && c.handleSessionLoss(downloadErr) {
			return wire.InboundQuote{}, downloadErr
		}
		return quote, errors.Join(lookupErr, downloadErr)
	}
	return quote, lookupErr
}

func expiringQuoteMedia(media tg.MessageMediaClass) bool {
	switch media := media.(type) {
	case *tg.MessageMediaPhoto:
		return media.TTLSeconds > 0
	case *tg.MessageMediaDocument:
		return media.TTLSeconds > 0
	default:
		return false
	}
}
