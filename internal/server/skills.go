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
	EntryID     string `json:"entryId"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
	Size        int64  `json:"size"`
	ModifiedAt  int64  `json:"modifiedAt"`
	Valid       bool   `json:"valid"`
}

func skillSummary(ctx context.Context, store *blob.ScopedStore, account string, item blob.Entry) (managedSkill, error) {
	id := path.Base(item.Path)
	result := managedSkill{ID: id, EntryID: item.ID, Name: id, Path: agentfs.SkillsRoot + item.Path,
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
	add := func(skill *v1.Skill) error {
		batch = append(batch, skill)
		if len(batch) < cap(batch) {
			return nil
		}
		err := emit(batch)
		batch = make([]*v1.Skill, 0, 32)
		return err
	}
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
		if err := add(&v1.Skill{Name: skill.Name, Description: skill.Description, Path: skill.Path}); err != nil {
			return err
		}
	}
	shared, err := s.Blobs.SharedSkillRoots(ctx, account)
	if err != nil {
		return err
	}
	for _, skill := range shared {
		body, _, err := s.Blobs.SharedSkillReadVersion(ctx, account, path.Base(skill.Virtual), "/SKILL.md")
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, blob.ErrVersionConflict) {
			continue
		}
		if err != nil {
			return err
		}
		definition := &v1.Skill{Name: skill.Name, Path: path.Join(skill.Virtual, "SKILL.md")}
		if definition.Name == "" {
			definition.Name = path.Base(skill.Virtual)
		}
		readSkillHeader(body, definition)
		if definition.Description == "" {
			definition.Description = "Shared skill"
		} else {
			definition.Description += " (shared skill)"
		}
		if err := add(definition); err != nil {
			return err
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
	var header struct{ Name, Description string }
	if !blob.ReadFrontmatter(string(body), 8192, &header) {
		return
	}
	if name := strings.TrimSpace(header.Name); name != "" && len([]rune(name)) <= 120 {
		skill.Name = name
	}
	description := []rune(strings.Join(strings.Fields(header.Description), " "))
	skill.Description = string(description[:min(len(description), 1024)])
}
