package knowledge

import (
	"context"
	"errors"
	"io/fs"
	"slices"

	"clara/internal/id"
)

type AgentEdit struct {
	ID, Name, SessionID string
	Revision            int64
	Anchor, Head        uint32
}

// BeginAgentEdit announces writes to an open editor without turning an
// ordinary file write into a dependency on parsing the document.
func (s *Service) BeginAgentEdit(ctx context.Context, actor, fileID, name string, anchor, head uint32) (func(), error) {
	if s == nil || fileID == "" {
		return nil, nil
	}
	s.mu.Lock()
	key := fileID
	ed := s.sessions[key]
	if ed == nil {
		key = s.manifests[fileID]
		ed = s.sessions[key]
	}
	s.mu.Unlock()
	if ed == nil {
		return nil, nil
	}
	ed, unlock := s.lock(key)
	defer unlock()
	if ed.page.ID == "" {
		return nil, nil
	}
	src, err := s.readSource(ctx, actor, key, true)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if src.version() != ed.version || fileID != key && fileID != src.content.ID {
		return nil, nil
	}
	anchor, head = ed.doc.EditorRange(anchor, head)
	edit := AgentEdit{ID: id.New("agent"), Name: name, SessionID: ed.page.SessionID, Revision: ed.page.Revision, Anchor: anchor, Head: head}
	ed.agents = append(ed.agents, edit)
	ed.lastAgent = edit
	ed.notify()
	return func() {
		ed.mu.Lock()
		defer ed.mu.Unlock()
		ed.agents = slices.DeleteFunc(ed.agents, func(item AgentEdit) bool { return item.ID == edit.ID })
		ed.notify()
	}, nil
}
