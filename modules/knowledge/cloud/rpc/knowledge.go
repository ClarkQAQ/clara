package rpc

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"

	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/selected/knowledge/cloud"
	"clara/internal/transport"
	"connectrpc.com/connect"
	"github.com/samber/do/v2"
	"google.golang.org/protobuf/reflect/protoreflect"
)

type Handler struct {
	transport.Host
	Knowledge    *knowledge.Service
	pagePresence *Presence
}

func New(h transport.Host) *Handler {
	return &Handler{Host: h, Knowledge: do.MustInvoke[*knowledge.Service](h.Services), pagePresence: do.MustInvoke[*Presence](h.Services)}
}
func Register(h transport.Host, options ...connect.HandlerOption) (string, http.Handler, protoreflect.ServiceDescriptor) {
	prefix, handler := cloudv1connect.NewPagesServiceHandler(New(h), options...)
	return prefix, handler, v1.File_cloud_v1_pages_proto.Services().ByName("PagesService")
}

var _ cloudv1connect.PagesServiceHandler = (*Handler)(nil)

func knowledgeCall[Req, Res any](s *Handler, ctx context.Context, req *connect.Request[Req], run func(string, *Req) (*Res, error)) (*connect.Response[Res], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if s.Knowledge == nil {
		return nil, s.PublicError(connect.CodeUnavailable, "knowledge_unavailable", "The page service is temporarily unavailable")
	}
	value, err := run(account.ID, req.Msg)
	return transport.Response(value, s.RPCError(ctx, err))
}

func asKnowledgePage(page knowledge.Page) *v1.KnowledgePage {
	return &v1.KnowledgePage{
		Id: page.ID, ParentId: page.ParentID, Role: page.Role, Title: page.Title, Description: page.Description,
		Tags: page.Tags, Revision: page.Revision, CreatedAt: page.CreatedAt, UpdatedAt: page.UpdatedAt,
		Kind: page.Kind, SessionId: page.SessionID, CanRename: page.CanRename, FrontmatterJson: page.FrontmatterJSON,
		MetadataRevision: page.MetadataRevision, Markdown: page.Markdown, DocumentJson: string(page.Document),
	}
}

func asKnowledgeBatch(value knowledge.StepBatch) *v1.KnowledgeStepBatch {
	result := &v1.KnowledgeStepBatch{FromRevision: value.FromRevision, ToRevision: value.ToRevision, ClientId: value.ClientID}
	for _, step := range value.Steps {
		result.StepsJson = append(result.StepsJson, string(step))
	}
	return result
}

func (s *Handler) SearchPages(ctx context.Context, req *connect.Request[v1.SearchKnowledgePagesRequest]) (*connect.Response[v1.SearchKnowledgePagesResponse], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.SearchKnowledgePagesRequest) (*v1.SearchKnowledgePagesResponse, error) {
		list, err := s.Knowledge.Search(ctx, actor, nil, msg.Query, msg.Cursor, int(msg.Limit))
		result := &v1.SearchKnowledgePagesResponse{NextCursor: list.NextCursor}
		for _, hit := range list.Hits {
			result.Hits = append(result.Hits, &v1.KnowledgeSearchHit{Page: asKnowledgePage(hit.Page), Snippet: hit.Snippet})
		}
		return result, err
	})
}

func (s *Handler) CreatePage(ctx context.Context, req *connect.Request[v1.CreateKnowledgePageRequest]) (*connect.Response[v1.KnowledgePage], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.CreateKnowledgePageRequest) (*v1.KnowledgePage, error) {
		page, err := s.Knowledge.CreatePage(ctx, actor, knowledge.CreatePageInput{
			ParentID: msg.ParentId, Kind: msg.Kind, FrontmatterJSON: msg.FrontmatterJson,
			Title: msg.Title, Description: msg.Description, Tags: msg.Tags, Markdown: msg.Markdown,
		})
		return asKnowledgePage(page), err
	})
}

func (s *Handler) GetPage(ctx context.Context, req *connect.Request[v1.KnowledgePageKey]) (*connect.Response[v1.KnowledgePage], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.KnowledgePageKey) (*v1.KnowledgePage, error) {
		page, err := s.Knowledge.GetPage(ctx, actor, msg.PageId)
		return asKnowledgePage(page), err
	})
}

func (s *Handler) UpdatePage(ctx context.Context, req *connect.Request[v1.UpdateKnowledgePageRequest]) (*connect.Response[v1.KnowledgePage], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.UpdateKnowledgePageRequest) (*v1.KnowledgePage, error) {
		page, err := s.Knowledge.UpdatePage(ctx, actor, msg.PageId, knowledge.UpdatePageInput{
			Title: msg.Title, Description: msg.Description, Tags: msg.Tags, FrontmatterJSON: msg.FrontmatterJson,
			BaseRevision: msg.BaseRevision, BaseMetadataRevision: msg.BaseMetadataRevision, SessionID: msg.SessionId,
		})
		return asKnowledgePage(page), err
	})
}

func (s *Handler) ApplyPageSteps(ctx context.Context, req *connect.Request[v1.ApplyKnowledgePageStepsRequest]) (*connect.Response[v1.ApplyKnowledgePageStepsResponse], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.ApplyKnowledgePageStepsRequest) (*v1.ApplyKnowledgePageStepsResponse, error) {
		if !pageClientID(actor, msg.ClientId) {
			return nil, fs.ErrInvalid
		}
		steps := make([]json.RawMessage, 0, len(msg.StepsJson))
		for _, step := range msg.StepsJson {
			steps = append(steps, json.RawMessage(step))
		}
		result, err := s.Knowledge.Apply(ctx, actor, msg.PageId, knowledge.ApplyInput{
			BaseRevision: msg.BaseRevision, SessionID: msg.SessionId, ClientID: msg.ClientId, OperationID: msg.OperationId, Steps: steps, Markdown: msg.Markdown,
		})
		reply := &v1.ApplyKnowledgePageStepsResponse{Page: asKnowledgePage(result.Page)}
		if len(result.Batch.Steps) != 0 {
			reply.Batch = asKnowledgeBatch(result.Batch)
		}
		return reply, err
	})
}
