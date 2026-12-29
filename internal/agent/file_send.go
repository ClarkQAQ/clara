package agent

import (
	"context"

	ent "clara/ent/cloud"
	agenttools "clara/internal/agent/tools"
	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/pkg/tool"
)

type attachment struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Mime string `json:"mime"`
}

func (s *Service) sendFileTool(j job, cwd func() string) tool.Tool {
	namespace := s.workspaceNamespace(j)
	return agenttools.FileSend(namespace, cwd, func(ctx context.Context, in agenttools.Attachment) (string, error) {
		file := MessageAttachment{Name: in.Name, MIME: in.MIME, SendType: in.Type}
		share, sharedFile, shared := agentfs.SharedPath(in.Path)
		err := s.DB.Write(ctx, func(tx *ent.Tx) error {
			var shares []string
			if shared {
				shares = []string{share}
			}
			if err := s.lockAttachmentAccounts(ctx, tx, j.account, shares); err != nil {
				return err
			}
			chat, err := lockOwnedConversation(ctx, s.DB, tx, j.account, j.conversation)
			if err != nil {
				return err
			}
			if err := ensureFileSendRunning(ctx, tx, j.conversation, j.turn); err != nil {
				return err
			}
			scope, source, ok := namespace.AccountPath(in.Path)
			switch {
			case shared:
				source, err = s.Blobs.SharedChatPath(ctx, tx, j.account, share, sharedFile)
				if err != nil {
					return err
				}
			case blob.ChatFileID(in.Path) != "":
				source = in.Path
			case !ok:
				return ErrInvalid
			}
			ref, err := s.Blobs.ReferenceChatFile(ctx, tx, chat, scope, source, "")
			if err != nil {
				return err
			}
			if in.Revision != "" {
				current, err := s.Blobs.ChatFileContentTx(ctx, tx, j.account, j.conversation, ref.Path)
				if err != nil {
					return err
				}
				if current.Revision != in.Revision {
					return blob.ErrVersionConflict
				}
			}
			file.Path = ref.Path
			if scope == blob.ChatOutputs(j.conversation) {
				file.Name = ref.Name
			}
			create := tx.Message.Create().SetKey(in.Key).SetConversationID(j.conversation).SetTurnID(j.turn).
				SetRole("assistant").SetCreatedAt(now())
			if _, err := createMessageBatch(ctx, tx, create, "", []MessageAttachment{file}); err != nil {
				return err
			}
			return insertEvent(ctx, s.DB, tx, j.conversation, j.turn, "message", "")
		})
		return file.Name, err
	})
}
