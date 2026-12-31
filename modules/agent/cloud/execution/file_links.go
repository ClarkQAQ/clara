package execution

import (
	"context"
	"errors"
	"io/fs"
	"net/url"
	"strings"

	ent "clara/ent/cloud"
	attachments "clara/internal/selected/chat/cloud/attachments"
	"clara/internal/selected/chat/cloud/checkpoint"
	runevents "clara/internal/selected/chat/cloud/events"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/storage/cloud"
)

// Resolve staged files before the transaction discards unused outputs. The browser
// can open library links directly and does not need a separate attachment message.
func (s *Service) finishReply(ctx context.Context, tx *ent.Tx, j turnstate.Job, state *checkpoint.State, status, detail string) error {
	if status != "completed" || j.Kind != "ordinary" || s.Blobs == nil || !attachments.LocalLink.MatchString(state.Final) {
		return finishTurn(ctx, s.DB, tx, j, state, status, detail)
	}
	chat, err := runevents.LockOwnedConversation(ctx, s.DB, tx, j.Account, j.Conversation)
	if err != nil {
		return err
	}
	namespace := s.Workspace.WorkspaceNamespace(j)
	links := map[string]string{}
	text := attachments.RewriteFileLinks(state.Final, func(link string) string {
		if err != nil {
			return link
		}
		raw := strings.TrimPrefix(link[2:len(link)-1], "local://")
		path, decodeErr := url.PathUnescape(raw)
		if decodeErr != nil {
			return link
		}
		if cached, ok := links[path]; ok {
			return cached
		}
		target := "](" + raw + ")"
		scope, source, ok := namespace.AccountPath(path)
		if ok && (scope == blob.ChatOutputs(j.Conversation) || scope == blob.Space) {
			ref, e := s.Blobs.ReferenceChatFile(ctx, tx, chat, scope, source, "")
			switch {
			case e == nil:
				target = "](" + (&url.URL{Path: ref.Path}).EscapedPath() + ")"
			case errors.Is(e, fs.ErrNotExist), errors.Is(e, fs.ErrPermission), errors.Is(e, fs.ErrInvalid):
			default:
				err = e
			}
		}
		links[path] = target
		return target
	})
	if err != nil {
		return err
	}
	if text == state.Final {
		return finishTurn(ctx, s.DB, tx, j, state, status, detail)
	}
	next := *state
	next.Final = text
	next.History = attachments.ReplyHistory(state.History, state.Final, text)
	checkpoint.AfterCommit(tx, func() {
		state.Final, state.History, state.ContextVersion = next.Final, next.History, next.ContextVersion
	})
	if err := finishTurn(ctx, s.DB, tx, j, &next, status, detail); err != nil {
		return err
	}
	state.Suggestion = next.Suggestion
	return nil
}
