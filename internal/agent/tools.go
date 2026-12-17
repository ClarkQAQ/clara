package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"

	"clara/internal/agent/prompts"
	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/internal/composer"
	"clara/internal/db/ent"
	conv "clara/internal/db/ent/conversation"
	"clara/internal/db/ent/message"
	"clara/internal/id"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
)

type workspaceToolPromptData struct{ Remote, SSH bool }
type toolRolePromptData struct{ Resident bool }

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
	SourceAgentID, SourceName, QuestionQuote               string
	SendKey                                                string
	Attachment                                             *MessageAttachment
	ComposerContent                                        *composer.Content
	Sequence, CreatedAt                                    int64
}

func (s *Service) Search(ctx context.Context, account, term string) ([]SearchHit, error) {
	term = strings.TrimSpace(term)
	if term == "" || len(term) > 1024 {
		return nil, ErrInvalid
	}
	var rows []*ent.Message
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		var err error
		rows, err = tx.Message.Query().Where(searchableMessage(term),
			message.HasConversationWith(conv.AccountIDEQ(account), conv.TemporaryEQ(false))).
			WithConversation().Order(ent.Desc(message.FieldID)).Limit(50).All(ctx)
		if err != nil {
			return err
		}
		return RestoreComposerContent(ctx, tx.Client(), rows)
	})
	if err != nil {
		return nil, err
	}
	hits := make([]SearchHit, 0, len(rows))
	for _, row := range rows {
		hit, err := messageSearchHit(row, row.Edges.Conversation.Title)
		if err != nil {
			return nil, err
		}
		hits = append(hits, hit)
	}
	return hits, nil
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
		SourceAgentID: row.SourceAgentID, SourceName: row.SourceName, QuestionQuote: row.QuestionQuote,
		SendKey: row.SendKey, Attachment: file,
		Sequence: row.ID, CreatedAt: row.CreatedAt,
	}, nil
}

type attachment struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Mime string `json:"mime"`
}

func (s *Service) sendFileTool(j job, cwd func() string) tool.Tool {
	return tool.Func(tool.Definition{Name: "file_send", Description: fileSendDescription, Effects: []tool.Effect{tool.EffectState}},
		func(ctx context.Context, in struct {
			Path string `json:"path"`
		}) (tool.Result, error) {
			root := workspaceRoot(j.project)
			target, err := agentfs.ResolveWorkspace(in.Path, cwd(), root)
			if err != nil || target.Scheme != "local" || target.Path == "/" {
				return tool.Result{}, ErrInvalid
			}
			share, sharedFile, shared := agentfs.SharedPath(target.Path)
			if !shared && sensitiveWorkspacePath(target.Path) {
				return tool.Result{}, ErrInvalid
			}
			namespace := s.workspaceNamespace(j)
			var body []byte
			var revision string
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
				reader, err := s.Blobs.OpenDownload(ctx, content)
				if err != nil {
					return tool.Result{}, err
				}
				body, err = io.ReadAll(io.LimitReader(reader, 512))
				if err = errors.Join(err, reader.Close()); err != nil {
					return tool.Result{}, err
				}
				revision = content.Revision
			} else {
				body, err = namespace.Read(ctx, target.Path)
			}
			if err != nil {
				return tool.Result{}, err
			}
			key := id.New("file")
			name := path.Base(target.Path)
			file := MessageAttachment{Name: name, MIME: http.DetectContentType(body)}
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
				if _, err := s.DB.LockAccount(ctx, tx, j.account); err != nil {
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
				return publish(tx)
			})
			if err != nil {
				return tool.Result{}, err
			}
			return tool.TextResult("File attached: [" + fileLinkLabel.Replace(name) + "](attachment:" + key + ")"), nil
		})
}

func (s *Service) workspaceTool(j job, cwd func() string, set func(string), persist bool) tool.Tool {
	remote := j.remoteWorkspaceAllowed()
	description := localWorkspaceDescription
	if remote {
		description = remoteWorkspaceDescription
	}
	pwd := tool.Func(tool.Definition{Name: "pwd", Description: description, Effects: []tool.Effect{tool.EffectState}},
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
					return tool.Result{}, ErrInvalid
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
					return tool.Result{}, ErrInvalid
				}
			case "local":
				entry, err := s.workspaceNamespace(j).Stat(ctx, target.Path)
				if err != nil {
					return tool.Result{}, err
				}
				if !entry.Mode.IsDir() {
					return tool.Result{}, ErrInvalid
				}
			default:
				return tool.Result{}, ErrInvalid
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
