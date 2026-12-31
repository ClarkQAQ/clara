package rpc

import (
	"context"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/knowledge/cloud"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

type presencePeer struct {
	session string
	cursor  *v1.KnowledgePagePresence
}

type presencePage struct {
	changed chan struct{}
	peers   map[string]*presencePeer
}

type Presence struct {
	mu    sync.Mutex
	pages map[string]*presencePage
}

var tabPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{10,64}$`)

func pageClientID(actor, value string) bool {
	suffix, ok := strings.CutPrefix(value, actor+":")
	return ok && tabPattern.MatchString(suffix)
}

func (p *presencePage) notify() {
	close(p.changed)
	p.changed = make(chan struct{})
}

func (h *Presence) join(key, clientID, name string) (*presencePeer, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pages == nil {
		h.pages = make(map[string]*presencePage)
	}
	p := h.pages[key]
	if p == nil {
		p = &presencePage{changed: make(chan struct{}), peers: make(map[string]*presencePeer)}
		h.pages[key] = p
	}
	peer := &presencePeer{cursor: &v1.KnowledgePagePresence{ClientId: clientID, Name: name, Revision: -1}}
	p.peers[clientID] = peer
	p.notify()
	return peer, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if p.peers[clientID] == peer {
			delete(p.peers, clientID)
			p.notify()
			if len(p.peers) == 0 {
				delete(h.pages, key)
			}
		}
	}
}

func canShareDraft(page knowledge.Page, field string) bool {
	return page.Role != knowledge.RoleViewer && (field != "title" || page.CanRename)
}

func (h *Presence) read(page knowledge.Page, ownID string, peer *presencePeer) ([]*v1.KnowledgePagePresence, <-chan struct{}, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.pages[page.ID]
	if p == nil || p.peers[ownID] != peer {
		return nil, nil, false
	}
	if peer.cursor.Draft != nil && !canShareDraft(page, peer.cursor.Field) {
		peer.cursor = &v1.KnowledgePagePresence{ClientId: ownID, Name: peer.cursor.Name, Revision: -1}
		p.notify()
	}
	viewers := make([]*v1.KnowledgePagePresence, 0, len(p.peers)-1)
	for clientID, item := range p.peers {
		if clientID == ownID {
			continue
		}
		cursor := item.cursor
		if item.session != page.SessionID {
			cursor = &v1.KnowledgePagePresence{ClientId: clientID, Name: cursor.Name, Revision: -1}
		}
		viewers = append(viewers, cursor)
	}
	slices.SortFunc(viewers, func(a, b *v1.KnowledgePagePresence) int { return strings.Compare(a.ClientId, b.ClientId) })
	return viewers, p.changed, true
}

func agentPresence(edit knowledge.AgentEdit) *v1.KnowledgePagePresence {
	return &v1.KnowledgePagePresence{
		ClientId: edit.ID, Name: edit.Name, Agent: true, Revision: edit.Revision, Field: "markdown", Mode: "source", Anchor: edit.Anchor, Head: edit.Head,
	}
}

func (h *Presence) update(msg *v1.UpdateKnowledgePagePresenceRequest) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.pages[msg.PageId]
	if p == nil {
		return
	}
	peer := p.peers[msg.ClientId]
	if peer == nil {
		return
	}
	cursor := &v1.KnowledgePagePresence{
		ClientId: msg.ClientId, Name: peer.cursor.Name, Revision: msg.Revision, Anchor: msg.Anchor, Head: msg.Head,
		Mode: msg.Mode, Field: msg.Field, Draft: msg.Draft,
	}
	if msg.SessionId == peer.session && proto.Equal(peer.cursor, cursor) {
		return
	}
	peer.session, peer.cursor = msg.SessionId, cursor
	p.notify()
}

func (s *Handler) WatchPage(ctx context.Context, req *connect.Request[v1.WatchKnowledgePageRequest], stream *connect.ServerStream[v1.WatchKnowledgePageResponse]) error {
	return s.StreamPage(ctx, req, stream.Send)
}

func (s *Handler) StreamPage(ctx context.Context, req *connect.Request[v1.WatchKnowledgePageRequest], send func(*v1.WatchKnowledgePageResponse) error) error {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return err
	}
	if s.Knowledge == nil {
		return s.PublicError(connect.CodeUnavailable, "knowledge_unavailable", "The page service is temporarily unavailable")
	}
	msg := req.Msg
	if !pageClientID(account.ID, msg.ClientId) || msg.AfterRevision < 0 || msg.AfterMetadataRevision < 0 {
		return s.RPCError(ctx, fs.ErrInvalid)
	}
	files, stop, err := s.Knowledge.WatchPageStorage(ctx, account.ID, msg.PageId)
	if err != nil {
		return s.RPCError(ctx, err)
	}
	peer, leave := s.pagePresence.join(msg.PageId, msg.ClientId, account.EffectiveDisplayName())
	defer leave()
	defer stop()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	session, revision, metadata := msg.SessionId, msg.AfterRevision, msg.AfterMetadataRevision
	var previous *v1.KnowledgePagePresenceList
	var observedAgent string
	var canRename bool
	for ctx.Err() == nil {
		if _, err := s.Account(ctx, req.Header()); err != nil {
			return err
		}
		changes, err := s.Knowledge.Changes(ctx, account.ID, msg.PageId, session, revision, metadata)
		if err != nil {
			return s.RPCError(ctx, err)
		}
		page := changes.Page
		viewers, changed, active := s.pagePresence.read(page, msg.ClientId, peer)
		if !active {
			return nil
		}
		// A fast file write can finish between two reads. Send its original
		// selection to existing watchers before replacing their document.
		edit := changes.LastAgent
		if previous != nil && page.SessionID != session && edit.SessionID == session && edit.Revision == revision && edit.ID != observedAgent {
			previous = &v1.KnowledgePagePresenceList{Viewers: append(slices.Clone(previous.Viewers), agentPresence(edit)), Role: page.Role}
			if err := send(&v1.WatchKnowledgePageResponse{Update: &v1.WatchKnowledgePageResponse_Presence{Presence: previous}}); err != nil {
				return err
			}
		}
		observedAgent = edit.ID
		for _, batch := range changes.Batches {
			if err := send(&v1.WatchKnowledgePageResponse{Update: &v1.WatchKnowledgePageResponse_Batch{Batch: asKnowledgeBatch(batch)}}); err != nil {
				return err
			}
		}
		if changes.Reset || previous != nil && canRename != page.CanRename {
			if err := send(&v1.WatchKnowledgePageResponse{Update: &v1.WatchKnowledgePageResponse_Page{Page: asKnowledgePage(page)}}); err != nil {
				return err
			}
		}
		session, revision, metadata = page.SessionID, page.Revision, page.MetadataRevision
		canRename = page.CanRename
		for _, item := range changes.Agents {
			viewers = append(viewers, agentPresence(item))
		}
		presence := &v1.KnowledgePagePresenceList{Viewers: viewers, Role: page.Role}
		if !proto.Equal(previous, presence) {
			if err := send(&v1.WatchKnowledgePageResponse{Update: &v1.WatchKnowledgePageResponse_Presence{Presence: presence}}); err != nil {
				return err
			}
			previous = presence
		}
	wait:
		for {
			select {
			case <-changed:
				break wait
			case <-changes.Changed:
				break wait
			case <-files:
				break wait
			case <-heartbeat.C:
				if _, err := s.Account(ctx, req.Header()); err != nil {
					return err
				}
				if err := send(&v1.WatchKnowledgePageResponse{}); err != nil {
					return err
				}
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	return ctx.Err()
}

func (s *Handler) UpdatePagePresence(ctx context.Context, req *connect.Request[v1.UpdateKnowledgePagePresenceRequest]) (*connect.Response[v1.KnowledgeEmpty], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.UpdateKnowledgePagePresenceRequest) (*v1.KnowledgeEmpty, error) {
		if !pageClientID(actor, msg.ClientId) || msg.Revision < 0 {
			return nil, fs.ErrInvalid
		}
		page, err := s.Knowledge.GetPage(ctx, actor, msg.PageId)
		if err != nil {
			return nil, err
		}
		if msg.SessionId != page.SessionID || msg.Revision > page.Revision {
			return nil, knowledge.ErrConflict
		}
		if msg.Draft != nil && !canShareDraft(page, msg.Field) {
			return nil, fs.ErrPermission
		}
		s.pagePresence.update(msg)
		return &v1.KnowledgeEmpty{}, nil
	})
}
