package server

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"strings"

	"clara-cloud/internal/db"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"connectrpc.com/connect"
	"github.com/BurntSushi/toml"
	"gopkg.in/yaml.v3"
)

func (s *Server) ListSkills(ctx context.Context, req *connect.Request[v1.ListSkillsRequest], stream *connect.ServerStream[v1.ListSkillsResponse]) error {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return err
	}
	err = s.streamSkills(ctx, account.ID, func(skills []*v1.Skill) error {
		return stream.Send(&v1.ListSkillsResponse{Skills: skills})
	})
	return s.rpcError(ctx, err)
}

func (s *Server) streamSkills(ctx context.Context, account string, emit func([]*v1.Skill) error) error {
	const prefix = "/.agents/skills/"
	after := ""
	for {
		rows, err := s.Auth.DB.For(db.Files).QueryContext(ctx, `SELECT path FROM files
		WHERE account_id=? AND path>=? AND path<? AND path>? AND digest IS NOT NULL
		AND path LIKE '%/SKILL.md' ORDER BY path LIMIT 32`, account, prefix, "/.agents/skills0", after)
		if err != nil {
			return err
		}
		var names []string
		for rows.Next() {
			var name string
			if err = rows.Scan(&name); err != nil {
				rows.Close()
				return err
			}
			names = append(names, name)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		var batch []*v1.Skill
		for _, name := range names {
			if err := ctx.Err(); err != nil {
				return err
			}
			if strings.Count(strings.TrimPrefix(name, prefix), "/") != 1 || path.Base(name) != "SKILL.md" {
				continue
			}
			info, err := s.Blobs.Stat(ctx, account, name)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			skill := &v1.Skill{Name: path.Base(path.Dir(name)), Path: name}
			if info.Size <= 512<<10 {
				body, err := s.Blobs.Read(ctx, account, name)
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				if err != nil {
					return err
				}
				readSkillHeader(body, skill)
			}
			batch = append(batch, skill)
		}
		if len(batch) > 0 {
			if err := emit(batch); err != nil {
				return err
			}
		}
		if len(names) < 32 {
			return nil
		}
		after = names[len(names)-1]
	}
}

func readSkillHeader(body []byte, skill *v1.Skill) {
	text := strings.TrimPrefix(string(body[:min(len(body), 8192)]), "\ufeff")
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	delimiter := strings.TrimSpace(lines[0])
	if delimiter != "---" && delimiter != "+++" {
		return
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) != delimiter {
			continue
		}
		var header struct{ Name, Description string }
		decode := yaml.Unmarshal
		if delimiter == "+++" {
			decode = toml.Unmarshal
		}
		if decode([]byte(strings.Join(lines[1:i], "\n")), &header) != nil {
			return
		}
		if name := strings.TrimSpace(header.Name); name != "" && len([]rune(name)) <= 120 {
			skill.Name = name
		}
		description := []rune(strings.Join(strings.Fields(header.Description), " "))
		skill.Description = string(description[:min(len(description), 1024)])
		return
	}
}
