package server

import (
	"context"
	"errors"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"clara/internal/db/ent"
	"clara/internal/knowledge"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
)

type wikiPageKey struct {
	spaceID string
	pageID  string
}

type wikiPresencePeer struct {
	actor  string
	name   string
	cursor *v1.KnowledgePagePresence
}

type wikiPresencePage struct {
	changed chan struct{}
	version uint64
	peers   map[string]*wikiPresencePeer
}

type wikiPresenceHub struct {
	mu    sync.Mutex
	pages map[wikiPageKey]*wikiPresencePage
}

var wikiTabPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{10,64}$`)

func wikiClientID(actor, id string) bool {
	suffix, ok := strings.CutPrefix(id, actor+":")
	return ok && wikiTabPattern.MatchString(suffix)
}

func (page *wikiPresencePage) notify() {
	page.version++
	close(page.changed)
	page.changed = make(chan struct{})
}

func (h *wikiPresenceHub) join(key wikiPageKey, clientID, actor, name string) (*wikiPresencePeer, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pages == nil {
		h.pages = make(map[wikiPageKey]*wikiPresencePage)
	}
	page := h.pages[key]
	if page == nil {
		page = &wikiPresencePage{changed: make(chan struct{}), peers: make(map[string]*wikiPresencePeer)}
		h.pages[key] = page
	}
	peer := &wikiPresencePeer{actor: actor, name: name, cursor: &v1.KnowledgePagePresence{
		ClientId: clientID, Name: name, Revision: -1,
	}}
	page.peers[clientID] = peer
	page.notify()
	return peer, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		page := h.pages[key]
		if page != nil && page.peers[clientID] == peer {
			delete(page.peers, clientID)
			page.notify()
			if len(page.peers) == 0 {
				delete(h.pages, key)
			}
		}
	}
}

func (h *wikiPresenceHub) read(key wikiPageKey, ownID string, peer *wikiPresencePeer) ([]*v1.KnowledgePagePresence, uint64, <-chan struct{}, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	page := h.pages[key]
	if page == nil || page.peers[ownID] != peer {
		return nil, 0, nil, false
	}
	viewers := make([]*v1.KnowledgePagePresence, 0, len(page.peers)-1)
	for clientID, peer := range page.peers {
		if clientID != ownID && peer.cursor != nil {
			viewers = append(viewers, peer.cursor)
		}
	}
	slices.SortFunc(viewers, func(a, b *v1.KnowledgePagePresence) int { return strings.Compare(a.ClientId, b.ClientId) })
	return viewers, page.version, page.changed, true
}

func (h *wikiPresenceHub) update(key wikiPageKey, clientID, actor string, revision int64, anchor, head uint32) {
	h.mu.Lock()
	defer h.mu.Unlock()
	page := h.pages[key]
	if page == nil {
		return
	}
	peer := page.peers[clientID]
	if peer == nil || peer.actor != actor {
		return
	}
	if cursor := peer.cursor; cursor != nil && cursor.Revision == revision && cursor.Anchor == anchor && cursor.Head == head {
		return
	}
	peer.cursor = &v1.KnowledgePagePresence{ClientId: clientID, Name: peer.name, Revision: revision, Anchor: anchor, Head: head}
	page.notify()
}

func (h *wikiPresenceHub) wake(key wikiPageKey) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if page := h.pages[key]; page != nil {
		page.notify()
	}
}

func (h *wikiPresenceHub) invalidate(spaceID, actor string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for key, page := range h.pages {
		if key.spaceID != spaceID {
			continue
		}
		for id, peer := range page.peers {
			if actor == "" || peer.actor == actor {
				delete(page.peers, id)
			}
		}
		page.notify()
		if len(page.peers) == 0 {
			delete(h.pages, key)
		}
	}
}

func (s *Server) WatchPage(ctx context.Context, req *connect.Request[v1.WatchKnowledgePageRequest], stream *connect.ServerStream[v1.WatchKnowledgePageResponse]) error {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return err
	}
	if s.Knowledge == nil {
		return publicConnectError(connect.CodeUnavailable, "knowledge_unavailable", "The knowledge space service is temporarily unavailable")
	}
	msg := req.Msg
	if !wikiClientID(account.ID, msg.ClientId) || msg.AfterRevision < 0 {
		return s.rpcError(ctx, fs.ErrInvalid)
	}
	key := wikiPageKey{msg.SpaceId, msg.PageId}
	if err := s.authorizeWikiPresence(ctx, account.ID, key); err != nil {
		return s.rpcError(ctx, err)
	}
	peer, stop := s.wikiPresence.join(key, msg.ClientId, account.ID, account.DisplayName)
	defer stop()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	revision := msg.AfterRevision
	var presenceVersion uint64
	for ctx.Err() == nil {
		if _, err := s.account(ctx, req.Header()); err != nil {
			return err
		}
		viewers, version, changed, active := s.wikiPresence.read(key, msg.ClientId, peer)
		if !active {
			if err := s.authorizeWikiPresence(ctx, account.ID, key); err != nil {
				return s.rpcError(ctx, err)
			}
			return nil
		}
		batches, err := s.Knowledge.Changes(ctx, account.ID, key.spaceID, key.pageID, revision)
		if errors.Is(err, knowledge.ErrConflict) {
			page, err := s.Knowledge.GetPage(ctx, account.ID, key.spaceID, key.pageID)
			if err != nil {
				return s.rpcError(ctx, err)
			}
			if err := stream.Send(&v1.WatchKnowledgePageResponse{Update: &v1.WatchKnowledgePageResponse_Page{Page: asKnowledgePage(page)}}); err != nil {
				return err
			}
			revision = page.Revision
		} else if err != nil {
			return s.rpcError(ctx, err)
		}
		for _, batch := range batches {
			if err := stream.Send(&v1.WatchKnowledgePageResponse{Update: &v1.WatchKnowledgePageResponse_Batch{Batch: asKnowledgeBatch(batch)}}); err != nil {
				return err
			}
			revision = batch.ToRevision
		}
		if presenceVersion != version {
			if err := stream.Send(&v1.WatchKnowledgePageResponse{Update: &v1.WatchKnowledgePageResponse_Presence{
				Presence: &v1.KnowledgePagePresenceList{Viewers: viewers},
			}}); err != nil {
				return err
			}
			presenceVersion = version
		}
		if len(batches) == 50 {
			continue
		}
		select {
		case <-changed:
		case <-ticker.C:
		case <-heartbeat.C:
			if _, err := s.account(ctx, req.Header()); err != nil {
				return err
			}
			if err := stream.Send(&v1.WatchKnowledgePageResponse{}); err != nil {
				return err
			}
		case <-ctx.Done():
		}
	}
	return ctx.Err()
}

func (s *Server) authorizeWikiPresence(ctx context.Context, actor string, key wikiPageKey) error {
	if key.spaceID == "" || key.pageID == "" {
		return fs.ErrInvalid
	}
	return s.Knowledge.DB.Read(ctx, func(tx *ent.Tx) error {
		return s.Knowledge.AuthorizeReference(ctx, tx.Client(), actor, key.spaceID, key.pageID, false)
	})
}

func (s *Server) UpdatePagePresence(ctx context.Context, req *connect.Request[v1.UpdateKnowledgePagePresenceRequest]) (*connect.Response[v1.KnowledgeEmpty], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.UpdateKnowledgePagePresenceRequest) (*v1.KnowledgeEmpty, error) {
		if !wikiClientID(actor, msg.ClientId) || msg.Revision < 0 || msg.Anchor > 1<<20 || msg.Head > 1<<20 {
			return nil, fs.ErrInvalid
		}
		key := wikiPageKey{msg.SpaceId, msg.PageId}
		if err := s.authorizeWikiPresence(ctx, actor, key); err != nil {
			return nil, err
		}
		s.wikiPresence.update(key, msg.ClientId, actor, msg.Revision, msg.Anchor, msg.Head)
		return &v1.KnowledgeEmpty{}, nil
	})
}
