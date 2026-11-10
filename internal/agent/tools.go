package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/db/query"
	"clara-code/pkg/tool"
	corefs "clara-code/pkg/tool/fs"
	"clara-code/pkg/util/id"
)

func resultJSON(value any) (tool.Result, error) {
	body, err := json.Marshal(value)
	return tool.TextResult(string(body)), err
}

type searchInput struct {
	Term string `json:"term"`
}

func (s *Service) Search(ctx context.Context, account, term string) ([]query.SearchMessagesRow, error) {
	term = strings.TrimSpace(term)
	if term == "" || len(term) > 1024 {
		return nil, ErrInvalid
	}
	return s.DB.Q.SearchMessages(ctx, query.SearchMessagesParams{AccountID: account, Term: term})
}

func (s *Service) searchTool(account string) tool.Tool {
	return tool.Func(tool.Definition{Name: "message_search", Description: "Search the account's messages, including archived conversations. Deleted conversations are excluded.", Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true},
		func(ctx context.Context, in searchInput) (tool.Result, error) {
			rows, err := s.Search(ctx, account, in.Term)
			if err != nil {
				return tool.Result{}, err
			}
			for i := range rows {
				runes := []rune(rows[i].Body)
				rows[i].Body = string(runes[:min(1000, len(runes))])
			}
			return resultJSON(rows)
		})
}

type manageInput struct {
	Action string `json:"action" jsonschema:"list, create, inspect, send, stop, rename, archive, restore, or delete"`
	ID     string `json:"id,omitempty"`
	Title  string `json:"title,omitempty"`
	Text   string `json:"text,omitempty"`
}

func (s *Service) manageTool(account, supervisorTurn string) tool.Tool {
	return tool.Func(tool.Definition{Name: "manage_conversations", Description: "Manage ordinary Agent conversations in this account. list, create, inspect, send, stop, rename, archive, restore, delete. Archived chats only support restore. A busy chat must be stopped before archive or delete.", Effects: []tool.Effect{tool.EffectState}},
		func(ctx context.Context, in manageInput) (tool.Result, error) {
			switch in.Action {
			case "list":
				items, err := s.DB.Q.ListConversations(ctx, account)
				if err != nil {
					return tool.Result{}, err
				}
				var ordinary []query.Conversation
				for _, item := range items {
					if item.Kind == "ordinary" && item.Archived == 0 {
						ordinary = append(ordinary, item)
					}
				}
				return resultJSON(ordinary)
			case "create":
				item, err := s.Create(ctx, account, in.Title, false)
				if err != nil {
					return tool.Result{}, err
				}
				return resultJSON(item)
			case "inspect":
				item, err := s.Get(ctx, account, in.ID)
				if err != nil {
					return tool.Result{}, err
				}
				if item.Kind != "ordinary" {
					return tool.Result{}, ErrNotOrdinary
				}
				if item.Archived != 0 {
					return tool.Result{}, ErrArchived
				}
				rows, err := s.DB.QueryContext(ctx, `SELECT role,substr(body,1,2000),turn_id FROM messages
				WHERE conversation_id=? ORDER BY sequence DESC LIMIT 30`, in.ID)
				if err != nil {
					return tool.Result{}, err
				}
				defer rows.Close()
				type message struct{ Role, Text, Turn string }
				var messages []message
				for rows.Next() {
					var msg message
					if err := rows.Scan(&msg.Role, &msg.Text, &msg.Turn); err != nil {
						return tool.Result{}, err
					}
					messages = append(messages, msg)
				}
				if err := rows.Err(); err != nil {
					return tool.Result{}, err
				}
				rows.Close()
				var status string
				_ = s.DB.QueryRowContext(ctx, "SELECT state FROM turns WHERE conversation_id=? ORDER BY rowid DESC LIMIT 1", in.ID).Scan(&status)
				return resultJSON(struct {
					State    string
					Messages []message
				}{status, messages})
			case "send":
				turn, err := s.Send(ctx, account, in.ID, in.Text, "", supervisorTurn+"-"+id.New("dispatch"), "clara")
				if err != nil {
					return tool.Result{}, err
				}
				return resultJSON(map[string]string{"turn_id": turn})
			case "stop":
				return tool.TextResult("stopped"), s.Stop(ctx, account, in.ID, true)
			case "rename":
				item, err := s.Update(ctx, account, in.ID, &in.Title, nil, nil, true)
				if err != nil {
					return tool.Result{}, err
				}
				return resultJSON(item)
			case "archive", "restore":
				archive := in.Action == "archive"
				item, err := s.Update(ctx, account, in.ID, nil, &archive, nil, true)
				if err != nil {
					return tool.Result{}, err
				}
				return resultJSON(item)
			case "delete":
				return tool.TextResult("deleted"), s.Delete(ctx, account, in.ID, true)
			default:
				return tool.Result{}, fmt.Errorf("unknown conversation management action")
			}
		})
}

type attachment struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Mime string `json:"mime"`
}

func (s *Service) sendFileTool(j job, cwd func() string) tool.Tool {
	return tool.Func(tool.Definition{Name: "file_send", Description: "Attach a file to this conversation as an independent visible message. Stickers can be sent from local:///.agents/stickers.", Effects: []tool.Effect{tool.EffectState}},
		func(ctx context.Context, in struct {
			Path string `json:"path"`
		}) (tool.Result, error) {
			target, err := agentfs.Resolve(in.Path, cwd())
			if err != nil || target.Scheme != "local" || target.Path == "/" {
				return tool.Result{}, ErrInvalid
			}
			body, err := s.Blobs.Read(ctx, j.account, target.Path)
			if err != nil {
				return tool.Result{}, err
			}
			key := id.New("file")
			name := path.Base(target.Path)
			destination := "/.agents/outputs/" + key + "/" + name
			if err := s.Blobs.Write(ctx, j.account, destination, body, 0600, true, false); err != nil {
				return tool.Result{}, err
			}
			data, _ := json.Marshal(attachment{Path: destination, Name: name, Mime: http.DetectContentType(body)})
			_, err = s.DB.ExecContext(ctx, "INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at) VALUES(?,?,?,?,?,?)",
				key, j.conversation, j.turn, "attachment", string(data), now())
			if err == nil {
				err = s.Emit(ctx, j.conversation, j.turn, "message", "")
			}
			return tool.TextResult("File attached: " + name), err
		})
}

func (s *Service) questionTool(j job) tool.Tool {
	return tool.RequestUserInput(func(ctx context.Context, questions []tool.Question) (map[string]string, error) {
		body, err := json.Marshal(questions)
		if err != nil {
			return nil, err
		}
		event, err := s.DB.ExecContext(ctx, "INSERT INTO events(conversation_id,turn_id,kind,body,created_at) VALUES(?,?,'question',?,?)", j.conversation, j.turn, string(body), now())
		if err != nil {
			return nil, err
		}
		sequence, err := event.LastInsertId()
		if err != nil {
			return nil, err
		}
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		for {
			var raw string
			err := s.DB.QueryRowContext(ctx, `SELECT body FROM events WHERE conversation_id=? AND turn_id=?
			AND kind='question.answered' AND sequence>? ORDER BY sequence LIMIT 1`, j.conversation, j.turn, sequence).Scan(&raw)
			if err == nil {
				var answers map[string]string
				return answers, json.Unmarshal([]byte(raw), &answers)
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-tick.C:
			}
		}
	})
}

func (s *Service) Answer(ctx context.Context, account, conversation, turn string, sequence int64, answers map[string]string) error {
	return s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		var current int64
		var raw, kind string
		err := tx.QueryRowContext(ctx, `SELECT e.sequence,e.body,e.kind FROM events e
		JOIN turns t ON t.id=e.turn_id JOIN conversations c ON c.id=t.conversation_id
		WHERE c.account_id=? AND c.id=? AND t.id=? AND t.state='running'
		AND e.kind IN ('question','question.answered') ORDER BY e.sequence DESC LIMIT 1`, account, conversation, turn).Scan(&current, &raw, &kind)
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
	return tool.Func(tool.Definition{Name: "pwd", Description: "Read or change the working directory for this conversation. Use local:/// or an authorized sftp:// device URI.", Effects: []tool.Effect{tool.EffectState}},
		func(ctx context.Context, in struct {
			Path string `json:"path,omitempty"`
		}) (tool.Result, error) {
			if in.Path == "" {
				return tool.TextResult(cwd()), nil
			}
			target, err := agentfs.Resolve(in.Path, cwd())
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
				entry, err := s.Blobs.Stat(ctx, j.account, target.Path)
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
			_, err = s.DB.ExecContext(ctx, "UPDATE conversations SET cwd=? WHERE id=? AND account_id=?", value, j.conversation, j.account)
			if err != nil {
				return tool.Result{}, err
			}
			set(value)
			return tool.TextResult(value), nil
		})
}
