package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"path"
	"slices"
	"strings"

	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/db/query"
	"clara-code/pkg/tool"
	corefs "clara-code/pkg/tool/fs"
	"clara-code/pkg/util/id"
)

type toolRolePromptData struct{ Resident bool }

var (
	ordinaryWorkspaceDescription = prompts.MustRender("tool-pwd", toolRolePromptData{})
	residentWorkspaceDescription = prompts.MustRender("tool-pwd", toolRolePromptData{Resident: true})
	fileSendDescription          = prompts.MustRender("tool-file_send", nil)
)

func resultJSON(value any) (tool.Result, error) {
	body, err := json.Marshal(value)
	return tool.TextResult(string(body)), err
}

func (s *Service) Search(ctx context.Context, account, term string) ([]query.SearchMessagesRow, error) {
	term = strings.TrimSpace(term)
	if term == "" || len(term) > 1024 {
		return nil, ErrInvalid
	}
	return s.DB.Q.SearchMessages(ctx, query.SearchMessagesParams{AccountID: account, Term: term})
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
			err = s.DB.Q.InsertAgentFileMessage(ctx, query.InsertAgentFileMessageParams{ID: key, ConversationID: j.conversation, TurnID: j.turn, Role: "attachment", Body: string(data), CreatedAt: now()})
			if err == nil {
				err = s.Emit(ctx, j.conversation, j.turn, "message", "")
			}
			return tool.TextResult("File attached: " + name), err
		})
}

func (s *Service) Answer(ctx context.Context, account, conversation, turn string, sequence int64, answers map[string]string) error {
	return s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		var current int64
		var raw, kind string
		question, err := query.New(tx).AgentOpenQuestionForAnswer(ctx, query.AgentOpenQuestionForAnswerParams{AccountID: account, ConversationID: conversation, TurnID: turn})
		if err == nil {
			current, raw, kind = question.Sequence, question.Body, question.Kind
		}
		if err != nil {
			return err
		}
		if current != sequence || kind != "question" {
			return ErrInvalid
		}
		var questions []tool.Question
		if err := json.Unmarshal([]byte(raw), &questions); err != nil {
			return err
		}
		if len(answers) != len(questions) {
			return ErrInvalid
		}
		for _, question := range questions {
			answer := strings.TrimSpace(answers[question.ID])
			if answer == "" || len(answer) > 4096 || (len(question.Options) > 0 && !slices.Contains(question.Options, answer)) {
				return ErrInvalid
			}
		}
		data, err := json.Marshal(answers)
		if err != nil {
			return err
		}
		return insertEvent(ctx, tx, conversation, turn, "question.answered", string(data))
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
			err = s.DB.Q.SetAgentWorkingDirectory(ctx, query.SetAgentWorkingDirectoryParams{Cwd: value, ID: j.conversation, AccountID: j.account})
			if err != nil {
				return tool.Result{}, err
			}
			set(value)
			return tool.TextResult(value), nil
		})
}
