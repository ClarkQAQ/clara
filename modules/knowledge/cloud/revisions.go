package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io/fs"
	"math"
	"slices"
	"sync"
	"time"

	"clara/internal/selected/storage/cloud"
	"clara/pkg/util/id"
)

type ApplyInput struct {
	BaseRevision                     int64
	SessionID, OperationID, ClientID string
	Steps                            []json.RawMessage
	Markdown                         *string
}

type StepBatch struct {
	FromRevision, ToRevision int64
	ClientID                 string
	Steps                    []json.RawMessage
}

type ApplyResult struct {
	Page  Page
	Batch StepBatch
}

type edit struct {
	operation string
	actor     string
	hash      [sha256.Size]byte
	batch     StepBatch
}

// This is a replay window for live clients. Older or disconnected clients
// receive the complete current file instead of a partial replay.
const maxCollaborationLookback = 500

type session struct {
	mu         sync.Mutex
	references int
	manifest   string
	idle       *time.Timer
	page       Page
	doc        blob.EditorDocument
	version    fileVersion
	edits      []edit
	changed    chan struct{}
	agents     []AgentEdit
	lastAgent  AgentEdit
}

// Serialize operations by file ID. Idle sessions can be discarded safely
// because a new session cannot accept steps based on an old snapshot.
func (s *Service) lock(pageID string) (*session, func()) {
	s.mu.Lock()
	ed := s.sessions[pageID]
	if ed == nil {
		ed = &session{changed: make(chan struct{})}
		s.sessions[pageID] = ed
	}
	ed.references++
	if ed.idle != nil {
		ed.idle.Stop()
		ed.idle = nil
	}
	s.mu.Unlock()
	ed.mu.Lock()
	return ed, func() {
		s.mu.Lock()
		if ed.version.kind == "skill" && ed.manifest != ed.version.id {
			delete(s.manifests, ed.manifest)
			ed.manifest = ed.version.id
			s.manifests[ed.manifest] = pageID
		}
		ed.mu.Unlock()
		defer s.mu.Unlock()
		ed.references--
		if ed.references == 0 {
			if ed.page.ID == "" {
				delete(s.sessions, pageID)
				return
			}
			var timer *time.Timer
			timer = time.AfterFunc(time.Minute, func() {
				s.mu.Lock()
				defer s.mu.Unlock()
				if ed.idle == timer {
					delete(s.sessions, pageID)
					delete(s.manifests, ed.manifest)
				}
			})
			ed.idle = timer
		}
	}
}

func (ed *session) notify() {
	close(ed.changed)
	ed.changed = make(chan struct{})
}

func pageFromDocument(doc blob.EditorDocument, document json.RawMessage, node blob.LibraryEntry) (Page, error) {
	page := documentLabels(doc.Fields, node.Name, node.Kind)
	extra, err := json.Marshal(extraFields(doc.Fields))
	if err != nil {
		return Page{}, fs.ErrInvalid
	}
	page.FrontmatterJSON = string(extra)
	page.ID, page.Markdown, page.Document = node.ID, doc.Markdown, document
	return page, nil
}

func (ed *session) reset(src source, doc blob.EditorDocument, document json.RawMessage) error {
	page, err := pageFromDocument(doc, document, src.node)
	if err != nil {
		return err
	}
	page.SessionID = id.New("editor")
	ed.version, ed.doc, ed.page = src.version(), doc, page
	ed.edits, ed.agents = nil, nil
	ed.notify()
	return nil
}

func (ed *session) snapshot(node blob.LibraryEntry) Page {
	page := ed.page
	page.Role, page.CanRename, page.ParentID = node.Role, node.CanRename, node.ParentID
	page.CreatedAt, page.UpdatedAt = node.CreatedAt, ed.version.modified
	return page
}

func validOperation(value string) bool {
	cleaned, err := cleanField(value, 128, true)
	return err == nil && cleaned == value
}

func (s *Service) Apply(ctx context.Context, actor, pageID string, in ApplyInput) (ApplyResult, error) {
	if in.BaseRevision < 0 || !validOperation(in.OperationID) || !validOperation(in.ClientID) || (in.Markdown != nil) == (len(in.Steps) != 0) {
		return ApplyResult{}, fs.ErrInvalid
	}
	if limit := s.Blobs.FileLimit("text"); in.Markdown != nil && int64(len(*in.Markdown)) > limit {
		return ApplyResult{}, &blob.FileSizeError{Kind: "text", Limit: limit}
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return ApplyResult{}, fs.ErrInvalid
	}
	hash := sha256.Sum256(raw)
	ed, unlock := s.lock(pageID)
	defer unlock()
	src, err := s.load(ctx, ed, actor, pageID, true)
	if err != nil {
		return ApplyResult{}, err
	}
	if in.SessionID != ed.page.SessionID {
		return ApplyResult{}, ErrConflict
	}
	for _, old := range ed.edits {
		if old.operation == in.OperationID {
			if old.actor != actor || old.hash != hash {
				return ApplyResult{}, ErrConflict
			}
			return ApplyResult{Page: ed.snapshot(src.node), Batch: old.batch}, nil
		}
	}
	if ed.page.Revision != in.BaseRevision {
		return ApplyResult{}, ErrConflict
	}
	steps := in.Steps
	if in.Markdown != nil {
		steps, err = ReplaceEditorMarkdown(ctx, ed.page.Document, *in.Markdown)
		if err != nil {
			return ApplyResult{}, err
		}
	}
	if len(steps) == 0 || in.BaseRevision > math.MaxInt64-int64(len(steps)) {
		return ApplyResult{}, fs.ErrInvalid
	}
	document, markdown, err := applyEditorSteps(ctx, ed.page.Document, steps, in.Markdown)
	if err != nil {
		return ApplyResult{}, err
	}
	next := ed.doc
	next.Markdown = markdown
	page, err := s.publish(ctx, ed, actor, src, src.node.Path, next, document, false)
	if err != nil {
		return ApplyResult{}, err
	}
	page.Revision += int64(len(steps))
	ed.page.Revision = page.Revision
	batch := StepBatch{FromRevision: in.BaseRevision, ToRevision: page.Revision, ClientID: in.ClientID, Steps: steps}
	ed.edits = append(ed.edits, edit{operation: in.OperationID, actor: actor, hash: hash, batch: batch})
	var expired int
	for expired < len(ed.edits) && ed.edits[expired].batch.ToRevision <= page.Revision-maxCollaborationLookback {
		expired++
	}
	ed.edits = slices.Delete(ed.edits, 0, expired)
	ed.notify()
	return ApplyResult{Page: page, Batch: batch}, nil
}

type Changes struct {
	Page      Page
	Batches   []StepBatch
	Reset     bool
	Agents    []AgentEdit
	LastAgent AgentEdit
	Changed   <-chan struct{}
}

func (s *Service) Changes(ctx context.Context, actor, pageID, sessionID string, after, metadata int64) (Changes, error) {
	if after < 0 || metadata < 0 {
		return Changes{}, fs.ErrInvalid
	}
	ed, unlock := s.lock(pageID)
	defer unlock()
	src, err := s.load(ctx, ed, actor, pageID, false)
	if err != nil {
		return Changes{}, err
	}
	page := ed.snapshot(src.node)
	out := Changes{Page: page, Agents: slices.Clone(ed.agents), LastAgent: ed.lastAgent, Changed: ed.changed}
	if sessionID != page.SessionID || after > page.Revision {
		out.Reset = true
		return out, nil
	}
	if after != page.Revision {
		for _, e := range ed.edits {
			if e.batch.FromRevision == after {
				out.Batches = append(out.Batches, e.batch)
				after = e.batch.ToRevision
			}
		}
	}
	out.Reset = after != page.Revision || metadata != page.MetadataRevision
	return out, nil
}
