package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"

	ent "clara/ent/cloud"
	conv "clara/ent/cloud/conversation"
	"clara/ent/cloud/message"
	"clara/internal/agent/prompts"
	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/internal/channel/wire"
	"clara/internal/composer"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/util/id"
)

type workspaceToolPromptData struct{ Remote, SSH bool }

var (
	localWorkspaceDescription  = prompts.MustRender("tool-pwd", workspaceToolPromptData{})
	remoteWorkspaceDescription = prompts.MustRender("tool-pwd", workspaceToolPromptData{Remote: true})
	sshWorkspaceDescription    = prompts.MustRender("tool-pwd", workspaceToolPromptData{Remote: true, SSH: true})
	fileSendDescription        = prompts.MustRender("tool-file_send", nil)
	fileLinkLabel              = strings.NewReplacer(
		`\`, `\\`, `[`, `\[`, `]`, `\]`, `*`, `\*`, `_`, `\_`, "`", "\\`", `~`, `\~`,
		`<`, `\<`, `>`, `\>`, `&`, `\&`, "\r", " ", "\n", " ",
	)
)

func resultJSON(value any) (tool.Result, error) {
	body, err := json.Marshal(value)
	return tool.TextResult(string(body)), err
}

type SearchHit struct {
	ID, ConversationID, Title, TurnID, Role, Body, ReplyTo string
	ChannelID, ChannelLabel, DeliveryState                 string
	QuestionReplies                                        tool.QuestionReplies
	SourceAgentID, SourceName, QuestionQuote               string
	SendKey                                                string
	Attachment                                             *MessageAttachment
	ComposerContent                                        *composer.Content
	Sequence, CreatedAt                                    int64
}

func (s *Service) SearchMessages(ctx context.Context, account string, in ConversationSearch) ([]SearchHit, string, error) {
	term := strings.TrimSpace(in.Query)
	if err := checkInputBytes(len(term), s.Blobs.Limits().SearchBytes, "search"); err != nil {
		return nil, "", err
	}
	if term == "" {
		return nil, "", ErrInvalid
	}
	limit := in.Limit
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	prefix := fmt.Sprintf("%x:", sha256.Sum256([]byte(account+"\x00"+term)))
	var before int64
	if in.Cursor != "" {
		value, ok := strings.CutPrefix(in.Cursor, prefix)
		var err error
		before, err = strconv.ParseInt(value, 10, 64)
		if !ok || err != nil || before <= 0 {
			return nil, "", ErrInvalid
		}
	}
	var rows []*ent.Message
	var next string
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		query := tx.Message.Query().Where(searchableMessage(term),
			message.HasConversationWith(conv.AccountIDEQ(account), conv.TemporaryEQ(false)))
		if before != 0 {
			query.Where(message.IDLT(before))
		}
		var err error
		rows, err = query.WithConversation().Order(ent.Desc(message.FieldID)).Limit(limit + 1).All(ctx)
		if err != nil {
			return err
		}
		if len(rows) > limit {
			rows = rows[:limit]
			next = prefix + strconv.FormatInt(rows[limit-1].ID, 10)
		}
		return RestoreComposerContent(ctx, tx.Client(), rows)
	})
	if err != nil {
		return nil, "", err
	}
	hits := make([]SearchHit, 0, len(rows))
	for _, row := range rows {
		hit, err := messageSearchHit(row, row.Edges.Conversation.Title)
		if err != nil {
			return nil, "", err
		}
		hits = append(hits, hit)
	}
	return hits, next, nil
}

func messageSearchHit(row *ent.Message, title string) (SearchHit, error) {
	file, err := MessageFile(row)
	if err != nil {
		return SearchHit{}, err
	}
	return SearchHit{
		ID: row.Key, ConversationID: row.ConversationID, Title: title,
		TurnID: row.TurnID, Role: row.Role, Body: VisibleMessageText(row), ReplyTo: row.ReplyTo, ComposerContent: row.ComposerContent,
		ChannelID: row.ChannelID, ChannelLabel: row.ChannelLabel, DeliveryState: row.DeliveryState,
		SourceAgentID: row.SourceAgentID, SourceName: row.SourceName, QuestionQuote: row.QuestionQuote, QuestionReplies: row.QuestionReplies,
		SendKey: row.SendKey, Attachment: file,
		Sequence: row.ID, CreatedAt: row.CreatedAt,
	}, nil
}

type attachment struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Mime string `json:"mime"`
}

func (s *Service) attachmentPrefix(ctx context.Context, content blob.DownloadContent) ([]byte, error) {
	reader, err := s.Blobs.OpenScanFile(ctx, content)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(io.LimitReader(reader, 512))
	return body, errors.Join(err, reader.Close())
}

func (s *Service) sendFileTool(j job, cwd func() string) tool.Tool {
	return tool.Func(tool.Definition{Name: "file_send", OutputSchema: tool.TextSchema(), Description: fileSendDescription, Effects: []tool.Effect{tool.EffectState}},
		func(ctx context.Context, in struct {
			Path string              `json:"path"`
			Type wire.AttachmentType `json:"type,omitempty" enum:"file,sticker" description:"Use sticker to display an image as a sticker in this message."`
		}) (tool.Result, error) {
			if in.Type != "" && in.Type != wire.AttachmentFile && in.Type != wire.AttachmentSticker {
				return tool.Result{}, fmt.Errorf("%w: type must be file or sticker", ErrInvalid)
			}
			root := workspaceRoot(j.project)
			target, err := agentfs.ResolveWorkspace(in.Path, cwd(), root)
			if err != nil || target.Scheme != "local" || target.Path == "/" {
				return tool.Result{}, fmt.Errorf("%w: path must name a local workspace file", ErrInvalid)
			}
			share, sharedFile, shared := agentfs.SharedPath(target.Path)
			if !shared && sensitiveWorkspacePath(target.Path) {
				return tool.Result{}, fmt.Errorf("%w: path cannot be shared as an attachment", ErrInvalid)
			}
			namespace := s.workspaceNamespace(j)
			var body []byte
			var revision string
			name := path.Base(target.Path)
			if shared || blob.IsConversationFilePath(target.Path) {
				var content blob.DownloadContent
				if shared {
					content, err = s.Blobs.SharedDownloadMetadata(ctx, j.account, share, sharedFile)
				} else {
					content, err = namespace.ConversationFile(ctx, target.Path)
				}
				if err != nil {
					return tool.Result{}, err
				}
				body, err = s.attachmentPrefix(ctx, content)
				revision = content.Revision
				if shared && sharedFile == "/" {
					name = path.Base(content.Path)
				}
			} else {
				scope, source, ok := namespace.AccountPath(target.Path)
				if !ok {
					return tool.Result{}, fmt.Errorf("%w: path must name a local workspace file", ErrInvalid)
				}
				store := s.Blobs.Scope(scope)
				if scope == blob.Space {
					store = s.Blobs.ChatWorkspace(j.conversation)
				}
				content, lookupErr := store.DownloadMetadata(ctx, j.account, source)
				if lookupErr != nil {
					return tool.Result{}, lookupErr
				}
				body, err = s.attachmentPrefix(ctx, content)
				revision = content.Revision
			}
			if err != nil {
				return tool.Result{}, err
			}
			key := id.New("file")
			if in.Type == wire.AttachmentSticker && blob.FileKind(body) != "image" {
				return tool.ErrorResult("A sticker requires an image file."), nil
			}
			file := MessageAttachment{Name: name, MIME: http.DetectContentType(body), SendType: in.Type}
			publish := func(tx *ent.Tx) error {
				if _, err := lockOwnedConversation(ctx, s.DB, tx, j.account, j.conversation); err != nil {
					return err
				}
				if err := ensureFileSendRunning(ctx, tx, j.conversation, j.turn); err != nil {
					return err
				}
				create := tx.Message.Create().SetKey(key).SetConversationID(j.conversation).SetTurnID(j.turn).
					SetRole("assistant").SetCreatedAt(now())
				if _, err := createMessageBatch(ctx, tx, create, "", []MessageAttachment{file}); err != nil {
					return err
				}
				return insertEvent(ctx, s.DB, tx, j.conversation, j.turn, "message", "")
			}
			err = s.DB.Write(ctx, func(tx *ent.Tx) error {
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
				scope, source, ok := namespace.AccountPath(target.Path)
				if shared {
					source, err = s.Blobs.SharedChatPath(ctx, tx, j.account, share, sharedFile)
					if err != nil {
						return err
					}
				} else if blob.ChatFileID(target.Path) != "" {
					source = target.Path
				} else if !ok {
					return ErrInvalid
				}
				ref, err := s.Blobs.ReferenceChatFile(ctx, tx, chat, scope, source, "")
				if err != nil {
					return err
				}
				if revision != "" {
					current, err := s.Blobs.ChatFileContentTx(ctx, tx, j.account, j.conversation, ref.Path)
					if err != nil {
						return err
					}
					if current.Revision != revision {
						return blob.ErrVersionConflict
					}
				}
				file.Path = ref.Path
				if scope == blob.ChatOutputs(j.conversation) {
					file.Name, name = ref.Name, ref.Name
				}
				return publish(tx)
			})
			if err != nil {
				return tool.Result{}, err
			}
			label := "File attached"
			if file.SendType == wire.AttachmentSticker {
				label = "Sticker attached"
			}
			return tool.TextResult(label + ": [" + fileLinkLabel.Replace(name) + "](attachment:" + key + ")"), nil
		})
}

func (s *Service) workspaceTool(j job, cwd func() string, set func(string), persist bool) tool.Tool {
	remote := j.remoteWorkspaceAllowed()
	description := localWorkspaceDescription
	if remote {
		description = remoteWorkspaceDescription
	}
	pwd := tool.Func(tool.Definition{Name: "pwd", OutputSchema: tool.TextSchema(), Description: description, Effects: []tool.Effect{tool.EffectState}},
		func(ctx context.Context, in struct {
			Path string `json:"path,omitempty"`
		}) (tool.Result, error) {
			current := cwd()
			if in.Path == "" {
				if agentfs.IsSSHWorkspace(current) && (!remote || !s.Devices.SSHEnabled()) {
					return tool.Result{}, agentfs.ErrWorkspaceUnavailable
				}
				return tool.TextResult(current), nil
			}
			root := workspaceRoot(j.project)
			target, err := agentfs.ResolveWorkspace(in.Path, current, root)
			if err != nil {
				return tool.Result{}, err
			}
			switch target.Scheme {
			case "ssh":
				target.Scheme = "sftp"
				fallthrough
			case "sftp", "device":
				if !remote {
					return tool.Result{}, fmt.Errorf("%w: remote paths are unavailable in this workspace", ErrInvalid)
				}
				files, close, err := target.DeviceFiles(ctx, s.Devices, j.account)
				if err != nil {
					return tool.Result{}, err
				}
				defer close()
				entry, err := files.Stat(ctx, corefs.Path(target.Path))
				if err != nil {
					return tool.Result{}, err
				}
				if !entry.IsDir {
					return tool.Result{}, fmt.Errorf("%w: path must name a directory", ErrInvalid)
				}
			case "local":
				entry, err := s.workspaceNamespace(j).Stat(ctx, target.Path)
				if err != nil {
					return tool.Result{}, err
				}
				if !entry.Mode.IsDir() {
					return tool.Result{}, fmt.Errorf("%w: path must name a directory", ErrInvalid)
				}
			default:
				return tool.Result{}, fmt.Errorf("%w: unsupported workspace path scheme", ErrInvalid)
			}
			value := target.String()
			if persist {
				err = s.DB.Conversation.Update().Where(conv.IDEQ(j.conversation), conv.AccountIDEQ(j.account)).SetCwd(value).Exec(ctx)
				if err != nil {
					return tool.Result{}, err
				}
			}
			set(value)
			return tool.TextResult(value), nil
		})
	if remote {
		return agentfs.WorkspaceTool{Tool: pwd, Devices: s.Devices, SSHDescription: sshWorkspaceDescription}
	}
	return pwd
}
