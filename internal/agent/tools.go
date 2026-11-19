package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"path"
	"strings"

	"clara-cloud/ent"
	conv "clara-cloud/ent/conversation"
	"clara-cloud/ent/message"
	"clara-cloud/ent/run"
	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/agentfs"
	"clara-code/pkg/tool"
	corefs "clara-code/pkg/tool/fs"
	"clara-code/pkg/util/id"
)

type toolRolePromptData struct{ Resident bool }

var (
	ordinaryWorkspaceDescription = prompts.MustRender("tool-pwd", toolRolePromptData{})
	residentWorkspaceDescription = prompts.MustRender("tool-pwd", toolRolePromptData{Resident: true})
	fileSendDescription          = prompts.MustRender("tool-file_send", nil)
	fileLinkLabel                = strings.NewReplacer(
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
		rows, err = tx.Message.Query().Where(message.RoleIn("user", "assistant", "clara", "channel", "attachment"),
			message.BodyContainsFold(term), message.HasConversationWith(conv.AccountIDEQ(account), conv.TemporaryEQ(false), conv.KnowledgePageIDEQ(""))).
			WithConversation().Order(ent.Desc(message.FieldID)).Limit(50).All(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	hits := make([]SearchHit, 0, len(rows))
	for _, row := range rows {
		hits = append(hits, SearchHit{
			ID: row.Key, ConversationID: row.ConversationID, Title: row.Edges.Conversation.Title,
			TurnID: row.TurnID, Role: row.Role, Body: row.Body, ReplyTo: row.ReplyTo,
			ChannelID: row.ChannelID, ChannelLabel: row.ChannelLabel, DeliveryState: row.DeliveryState,
			SourceAgentID: row.SourceAgentID, SourceName: row.SourceName, QuestionQuote: row.QuestionQuote,
			Sequence: row.ID, CreatedAt: row.CreatedAt,
		})
	}
	return hits, nil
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
			body, err := (agentfs.Namespace{Store: s.Blobs, Account: j.account, Root: root, WorkspaceOptions: j.workspaceOptions()}).Read(ctx, target.Path)
			if err != nil {
				return tool.Result{}, err
			}
			key := id.New("file")
			name := path.Base(target.Path)
			destination := agentfs.WorkspacePath(root, "/.agents/outputs/"+key+"/"+name)
			if err := s.Blobs.Write(ctx, j.account, destination, body, 0600, true, false); err != nil {
				return tool.Result{}, err
			}
			data, _ := json.Marshal(attachment{Path: destination, Name: name, Mime: http.DetectContentType(body)})
			err = s.DB.Write(ctx, func(tx *ent.Tx) error {
				if _, err := s.DB.LockConversation(ctx, tx, j.conversation); err != nil {
					return err
				}
				running, err := tx.Run.Query().Where(run.IDEQ(j.turn), run.ConversationIDEQ(j.conversation), run.StateEQ(run.StateRunning)).Exist(ctx)
				if err != nil {
					return err
				}
				if !running {
					return context.Canceled
				}
				if err := tx.Message.Create().SetKey(key).SetConversationID(j.conversation).SetTurnID(j.turn).
					SetRole("attachment").SetBody(string(data)).SetCreatedAt(now()).Exec(ctx); err != nil {
					return err
				}
				return insertEvent(ctx, s.DB, tx, j.conversation, j.turn, "message", "")
			})
			if err != nil {
				return tool.Result{}, err
			}
			return tool.TextResult("File attached: [" + fileLinkLabel.Replace(name) + "](attachment:" + key + ")"), nil
		})
}

func (s *Service) workspaceTool(j job, cwd func() string, set func(string)) tool.Tool {
	description := ordinaryWorkspaceDescription
	if j.kind == "clara" {
		description = residentWorkspaceDescription
	}
	return tool.Func(tool.Definition{Name: "pwd", Description: description, Effects: []tool.Effect{tool.EffectState}},
		func(ctx context.Context, in struct {
			Path string `json:"path,omitempty"`
		}) (tool.Result, error) {
			if in.Path == "" {
				return tool.TextResult(cwd()), nil
			}
			root := workspaceRoot(j.project)
			target, err := agentfs.ResolveWorkspace(in.Path, cwd(), root)
			if err != nil {
				return tool.Result{}, err
			}
			switch target.Scheme {
			case "ssh":
				target.Scheme = "sftp"
				fallthrough
			case "sftp":
				if j.kind != "clara" {
					return tool.Result{}, ErrInvalid
				}
				files, close, err := s.Devices.Files(ctx, j.account, target.Alias)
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
				entry, err := (agentfs.Namespace{Store: s.Blobs, Account: j.account, Root: root, WorkspaceOptions: j.workspaceOptions()}).Stat(ctx, target.Path)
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
			err = s.DB.Conversation.Update().Where(conv.IDEQ(j.conversation), conv.AccountIDEQ(j.account)).SetCwd(value).Exec(ctx)
			if err != nil {
				return tool.Result{}, err
			}
			set(value)
			return tool.TextResult(value), nil
		})
}
