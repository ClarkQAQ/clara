package server

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/blob"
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

type managedSkill struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
	Size        int64  `json:"size"`
	ModifiedAt  int64  `json:"modifiedAt"`
	Valid       bool   `json:"valid"`
}

func skillSummary(ctx context.Context, store *blob.ScopedStore, account string, item blob.Entry) (managedSkill, error) {
	id := path.Base(item.Path)
	result := managedSkill{ID: id, Name: id, Path: agentfs.SkillsRoot + item.Path,
		Size: item.Size, ModifiedAt: item.Modified.UnixMilli()}
	if !item.Mode.IsDir() {
		return result, nil
	}
	manifest := item.Path + "/SKILL.md"
	info, err := store.Stat(ctx, account, manifest)
	if errors.Is(err, fs.ErrNotExist) || err == nil && info.Mode.IsDir() {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	result.Path = agentfs.SkillsRoot + manifest
	result.Valid = true
	result.Size = info.Size
	result.ModifiedAt = max(result.ModifiedAt, info.Modified.UnixMilli())
	if info.Size <= 512<<10 {
		body, err := store.Read(ctx, account, manifest)
		if errors.Is(err, fs.ErrNotExist) {
			result.Valid = false
			return result, nil
		}
		if err != nil {
			return result, err
		}
		metadata := &v1.Skill{Name: id}
		readSkillHeader(body, metadata)
		result.Name, result.Description = metadata.Name, metadata.Description
	}
	return result, nil
}

func (s *Server) streamSkills(ctx context.Context, account string, emit func([]*v1.Skill) error) error {
	store := s.Blobs.Scope(blob.Skills)
	entries, err := store.List(ctx, account, "/")
	if err != nil {
		return err
	}
	batch := make([]*v1.Skill, 0, 32)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		skill, err := skillSummary(ctx, store, account, entry)
		if err != nil {
			return err
		}
		if !skill.Valid {
			continue
		}
		batch = append(batch, &v1.Skill{Name: skill.Name, Description: skill.Description, Path: skill.Path})
		if len(batch) == 32 {
			if err := emit(batch); err != nil {
				return err
			}
			batch = make([]*v1.Skill, 0, 32)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(batch) > 0 {
		return emit(batch)
	}
	return nil
}

func (s *Server) manageSkills(w http.ResponseWriter, r *http.Request, account string) {
	ctx := r.Context()
	store := s.Blobs.Scope(blob.Skills)
	switch r.Method {
	case http.MethodGet:
		entries, err := store.List(ctx, account, "/")
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		result := make([]managedSkill, 0, len(entries))
		for _, entry := range entries {
			skill, err := skillSummary(ctx, store, account, entry)
			if err != nil {
				s.libraryError(w, r, err)
				return
			}
			result = append(result, skill)
		}
		libraryJSON(w, http.StatusOK, map[string]any{"skills": result})
	case http.MethodPost:
		s.uploadSkills(w, r, account)
	case http.MethodDelete:
		id := r.URL.Query().Get("id")
		if id == "" || strings.Contains(id, "/") {
			s.libraryError(w, r, fs.ErrInvalid)
			return
		}
		if err := store.Remove(ctx, account, "/"+id, true); err != nil {
			s.libraryError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		libraryMethod(w, "GET, POST, DELETE")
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
