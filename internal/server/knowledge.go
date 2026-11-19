package server

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"strings"

	"clara-cloud/internal/knowledge"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/rpc/clara/v1/clarav1connect"
	"connectrpc.com/connect"
	"github.com/labstack/echo/v5"
)

var _ clarav1connect.KnowledgeSpacesServiceHandler = (*Server)(nil)

func knowledgeCall[Req, Res any](s *Server, ctx context.Context, req *connect.Request[Req], run func(string, *Req) (*Res, error)) (*connect.Response[Res], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if s.Knowledge == nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("资料空间服务暂不可用"))
	}
	value, err := run(account.ID, req.Msg)
	return response(value, s.rpcError(ctx, err))
}

func asKnowledgeSpace(space knowledge.Space) *v1.KnowledgeSpace {
	return &v1.KnowledgeSpace{
		Id: space.ID, Name: space.Name, Description: space.Description, Role: space.Role,
		CreatedAt: space.CreatedAt, UpdatedAt: space.UpdatedAt, DeletedAt: space.DeletedAt, Shared: space.Shared,
	}
}

func asKnowledgeMember(member knowledge.Member) *v1.KnowledgeMember {
	return &v1.KnowledgeMember{
		AccountId: member.AccountID, Name: member.DisplayName, Email: member.Email,
		Role: member.Role, Invited: member.JoinedAt == 0 && member.Role != knowledge.RoleOwner,
	}
}

func asKnowledgePage(page knowledge.Page) *v1.KnowledgePage {
	return &v1.KnowledgePage{
		Id: page.ID, SpaceId: page.SpaceID, ParentId: page.ParentID, Title: page.Title, Description: page.Description,
		Tags: page.Tags, Revision: page.Revision, CreatedAt: page.CreatedAt, UpdatedAt: page.UpdatedAt,
		DeletedAt: page.DeletedAt, Markdown: page.Markdown, DocumentJson: string(page.Document),
	}
}

func asKnowledgeComment(comment knowledge.Comment) *v1.KnowledgeComment {
	return &v1.KnowledgeComment{
		Id: comment.ID, ParentId: comment.ParentID, Author: comment.Author, AuthorId: comment.AuthorID,
		Body: comment.Body, CreatedAt: comment.CreatedAt, Resolved: comment.Resolved,
	}
}

func asKnowledgeAttachment(file knowledge.Attachment) *v1.KnowledgeAttachment {
	return &v1.KnowledgeAttachment{
		Id: file.ID, Name: file.Name, ContentType: file.ContentType, Size: file.Size, CreatedAt: file.CreatedAt,
	}
}

func asKnowledgeBatch(value knowledge.StepBatch) *v1.KnowledgeStepBatch {
	result := &v1.KnowledgeStepBatch{FromRevision: value.FromRevision, ToRevision: value.ToRevision, ClientId: value.ClientID}
	for _, step := range value.Steps {
		result.StepsJson = append(result.StepsJson, string(step))
	}
	return result
}

func (s *Server) ListSpaces(ctx context.Context, req *connect.Request[v1.ListKnowledgeSpacesRequest]) (*connect.Response[v1.ListKnowledgeSpacesResponse], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.ListKnowledgeSpacesRequest) (*v1.ListKnowledgeSpacesResponse, error) {
		list := s.Knowledge.ListSpaces
		if msg.Trash {
			list = s.Knowledge.ListTrashedSpaces
		}
		page, err := list(ctx, actor, msg.Cursor)
		result := &v1.ListKnowledgeSpacesResponse{NextCursor: page.NextCursor}
		for _, space := range page.Spaces {
			result.Spaces = append(result.Spaces, asKnowledgeSpace(space))
		}
		return result, err
	})
}

func (s *Server) CreateSpace(ctx context.Context, req *connect.Request[v1.CreateKnowledgeSpaceRequest]) (*connect.Response[v1.KnowledgeSpace], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.CreateKnowledgeSpaceRequest) (*v1.KnowledgeSpace, error) {
		space, err := s.Knowledge.CreateSpace(ctx, actor, msg.Name, msg.Description)
		return asKnowledgeSpace(space), err
	})
}

func (s *Server) GetSpace(ctx context.Context, req *connect.Request[v1.KnowledgeSpaceKey]) (*connect.Response[v1.KnowledgeSpace], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.KnowledgeSpaceKey) (*v1.KnowledgeSpace, error) {
		space, err := s.Knowledge.GetSpace(ctx, actor, msg.SpaceId)
		return asKnowledgeSpace(space), err
	})
}

func (s *Server) UpdateSpace(ctx context.Context, req *connect.Request[v1.UpdateKnowledgeSpaceRequest]) (*connect.Response[v1.KnowledgeSpace], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.UpdateKnowledgeSpaceRequest) (*v1.KnowledgeSpace, error) {
		space, err := s.Knowledge.UpdateSpace(ctx, actor, msg.SpaceId, msg.Name, msg.Description)
		return asKnowledgeSpace(space), err
	})
}

func (s *Server) DeleteSpace(ctx context.Context, req *connect.Request[v1.KnowledgeSpaceKey]) (*connect.Response[v1.KnowledgeEmpty], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.KnowledgeSpaceKey) (*v1.KnowledgeEmpty, error) {
		err := s.Knowledge.DeleteSpace(ctx, actor, msg.SpaceId)
		if err == nil {
			s.wikiPresence.invalidate(msg.SpaceId, "")
		}
		return &v1.KnowledgeEmpty{}, err
	})
}

func (s *Server) RestoreSpace(ctx context.Context, req *connect.Request[v1.KnowledgeSpaceKey]) (*connect.Response[v1.KnowledgeEmpty], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.KnowledgeSpaceKey) (*v1.KnowledgeEmpty, error) {
		return &v1.KnowledgeEmpty{}, s.Knowledge.RestoreSpace(ctx, actor, msg.SpaceId)
	})
}

func (s *Server) ListMembers(ctx context.Context, req *connect.Request[v1.KnowledgeSpaceKey]) (*connect.Response[v1.ListKnowledgeMembersResponse], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.KnowledgeSpaceKey) (*v1.ListKnowledgeMembersResponse, error) {
		members, err := s.Knowledge.ListMembers(ctx, actor, msg.SpaceId)
		result := &v1.ListKnowledgeMembersResponse{}
		for _, member := range members {
			result.Members = append(result.Members, asKnowledgeMember(member))
		}
		return result, err
	})
}

func (s *Server) ListInvitations(ctx context.Context, req *connect.Request[v1.ListKnowledgeSpacesRequest]) (*connect.Response[v1.ListKnowledgeInvitationsResponse], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.ListKnowledgeSpacesRequest) (*v1.ListKnowledgeInvitationsResponse, error) {
		page, err := s.Knowledge.ListInvitations(ctx, actor, msg.Cursor)
		result := &v1.ListKnowledgeInvitationsResponse{NextCursor: page.NextCursor}
		for _, invite := range page.Invitations {
			space := asKnowledgeSpace(invite.Space)
			space.Invited = true
			result.Invitations = append(result.Invitations, &v1.KnowledgeInvitation{
				Space: space, Member: asKnowledgeMember(invite.Member),
			})
		}
		return result, err
	})
}

func (s *Server) InviteMember(ctx context.Context, req *connect.Request[v1.InviteKnowledgeMemberRequest]) (*connect.Response[v1.KnowledgeMember], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.InviteKnowledgeMemberRequest) (*v1.KnowledgeMember, error) {
		member, err := s.Knowledge.InviteMember(ctx, actor, msg.SpaceId, msg.Email, msg.Role)
		return asKnowledgeMember(member), err
	})
}

func (s *Server) RespondToInvite(ctx context.Context, req *connect.Request[v1.RespondToKnowledgeInviteRequest]) (*connect.Response[v1.KnowledgeEmpty], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.RespondToKnowledgeInviteRequest) (*v1.KnowledgeEmpty, error) {
		return &v1.KnowledgeEmpty{}, s.Knowledge.RespondInvitation(ctx, actor, msg.SpaceId, msg.Accept)
	})
}

func (s *Server) RemoveMember(ctx context.Context, req *connect.Request[v1.KnowledgeMemberKey]) (*connect.Response[v1.KnowledgeEmpty], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.KnowledgeMemberKey) (*v1.KnowledgeEmpty, error) {
		err := s.Knowledge.RemoveMember(ctx, actor, msg.SpaceId, msg.AccountId)
		if err == nil {
			s.wikiPresence.invalidate(msg.SpaceId, msg.AccountId)
		}
		return &v1.KnowledgeEmpty{}, err
	})
}

func (s *Server) UpdateMember(ctx context.Context, req *connect.Request[v1.UpdateKnowledgeMemberRequest]) (*connect.Response[v1.KnowledgeMember], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.UpdateKnowledgeMemberRequest) (*v1.KnowledgeMember, error) {
		member, err := s.Knowledge.UpdateMember(ctx, actor, msg.SpaceId, msg.AccountId, msg.Role)
		if err == nil {
			s.wikiPresence.invalidate(msg.SpaceId, msg.AccountId)
		}
		return asKnowledgeMember(member), err
	})
}

func (s *Server) ListPages(ctx context.Context, req *connect.Request[v1.ListKnowledgePagesRequest]) (*connect.Response[v1.ListKnowledgePagesResponse], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.ListKnowledgePagesRequest) (*v1.ListKnowledgePagesResponse, error) {
		list, err := s.Knowledge.ListPages(ctx, actor, msg.SpaceId, knowledge.ListPagesInput{
			ParentID: msg.ParentId, Cursor: msg.Cursor, Trash: msg.Trash,
		})
		result := &v1.ListKnowledgePagesResponse{NextCursor: list.NextCursor}
		for _, page := range list.Pages {
			result.Pages = append(result.Pages, asKnowledgePage(page))
		}
		return result, err
	})
}

func (s *Server) SearchPages(ctx context.Context, req *connect.Request[v1.SearchKnowledgePagesRequest]) (*connect.Response[v1.SearchKnowledgePagesResponse], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.SearchKnowledgePagesRequest) (*v1.SearchKnowledgePagesResponse, error) {
		scope := make([]knowledge.Reference, 0, len(msg.SpaceIds))
		for _, id := range msg.SpaceIds {
			scope = append(scope, knowledge.Reference{SpaceID: id})
		}
		list, err := s.Knowledge.Search(ctx, actor, scope, msg.Query, msg.Cursor, int(msg.Limit))
		result := &v1.SearchKnowledgePagesResponse{NextCursor: list.NextCursor}
		for _, hit := range list.Hits {
			result.Hits = append(result.Hits, &v1.KnowledgeSearchHit{Page: asKnowledgePage(hit.Page), Snippet: hit.Snippet, SpaceName: hit.SpaceName})
		}
		return result, err
	})
}

func (s *Server) CreatePage(ctx context.Context, req *connect.Request[v1.CreateKnowledgePageRequest]) (*connect.Response[v1.KnowledgePage], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.CreateKnowledgePageRequest) (*v1.KnowledgePage, error) {
		page, err := s.Knowledge.CreatePage(ctx, actor, msg.SpaceId, knowledge.CreatePageInput{
			ParentID: msg.ParentId, Title: msg.Title, Description: msg.Description, Tags: msg.Tags, Markdown: msg.Markdown,
		})
		return asKnowledgePage(page), err
	})
}

func (s *Server) GetPage(ctx context.Context, req *connect.Request[v1.KnowledgePageKey]) (*connect.Response[v1.KnowledgePage], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.KnowledgePageKey) (*v1.KnowledgePage, error) {
		page, err := s.Knowledge.GetPage(ctx, actor, msg.SpaceId, msg.PageId)
		return asKnowledgePage(page), err
	})
}

func (s *Server) UpdatePage(ctx context.Context, req *connect.Request[v1.UpdateKnowledgePageRequest]) (*connect.Response[v1.KnowledgePage], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.UpdateKnowledgePageRequest) (*v1.KnowledgePage, error) {
		page, err := s.Knowledge.UpdatePage(ctx, actor, msg.SpaceId, msg.PageId, knowledge.UpdatePageInput{
			ParentID: msg.ParentId, Title: msg.Title, Description: msg.Description, Tags: msg.Tags, BaseRevision: msg.BaseRevision,
		})
		if err == nil {
			s.wikiPresence.wake(wikiPageKey{msg.SpaceId, msg.PageId})
		}
		return asKnowledgePage(page), err
	})
}

func (s *Server) DeletePage(ctx context.Context, req *connect.Request[v1.KnowledgePageKey]) (*connect.Response[v1.KnowledgeEmpty], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.KnowledgePageKey) (*v1.KnowledgeEmpty, error) {
		err := s.Knowledge.DeletePage(ctx, actor, msg.SpaceId, msg.PageId)
		if err == nil {
			s.wikiPresence.wake(wikiPageKey{msg.SpaceId, msg.PageId})
		}
		return &v1.KnowledgeEmpty{}, err
	})
}

func (s *Server) RestorePage(ctx context.Context, req *connect.Request[v1.KnowledgePageKey]) (*connect.Response[v1.KnowledgeEmpty], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.KnowledgePageKey) (*v1.KnowledgeEmpty, error) {
		return &v1.KnowledgeEmpty{}, s.Knowledge.RestorePage(ctx, actor, msg.SpaceId, msg.PageId)
	})
}

func (s *Server) ListPageVersions(ctx context.Context, req *connect.Request[v1.ListKnowledgePageVersionsRequest]) (*connect.Response[v1.ListKnowledgePageVersionsResponse], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.ListKnowledgePageVersionsRequest) (*v1.ListKnowledgePageVersionsResponse, error) {
		page, err := s.Knowledge.ListRevisions(ctx, actor, msg.SpaceId, msg.PageId, msg.Cursor)
		result := &v1.ListKnowledgePageVersionsResponse{NextCursor: page.NextCursor}
		for _, version := range page.Revisions {
			result.Versions = append(result.Versions, &v1.KnowledgePageVersion{
				Revision: version.Revision, CreatedAt: version.CreatedAt, Kind: version.Kind, Author: version.Author, Markdown: version.Markdown,
			})
		}
		return result, err
	})
}

func (s *Server) RestorePageVersion(ctx context.Context, req *connect.Request[v1.RestoreKnowledgePageVersionRequest]) (*connect.Response[v1.KnowledgePage], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.RestoreKnowledgePageVersionRequest) (*v1.KnowledgePage, error) {
		page, err := s.Knowledge.RestoreRevision(ctx, actor, msg.SpaceId, msg.PageId, msg.Revision, msg.BaseRevision, msg.OperationId)
		if err == nil {
			s.wikiPresence.wake(wikiPageKey{msg.SpaceId, msg.PageId})
		}
		return asKnowledgePage(page), err
	})
}

func (s *Server) ListPageComments(ctx context.Context, req *connect.Request[v1.ListKnowledgePageCommentsRequest]) (*connect.Response[v1.ListKnowledgePageCommentsResponse], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.ListKnowledgePageCommentsRequest) (*v1.ListKnowledgePageCommentsResponse, error) {
		list, err := s.Knowledge.ListComments(ctx, actor, msg.SpaceId, msg.PageId, msg.Cursor)
		result := &v1.ListKnowledgePageCommentsResponse{NextCursor: list.NextCursor}
		for _, comment := range list.Comments {
			result.Comments = append(result.Comments, asKnowledgeComment(comment))
		}
		return result, err
	})
}

func (s *Server) AddPageComment(ctx context.Context, req *connect.Request[v1.AddKnowledgePageCommentRequest]) (*connect.Response[v1.KnowledgeComment], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.AddKnowledgePageCommentRequest) (*v1.KnowledgeComment, error) {
		comment, err := s.Knowledge.AddComment(ctx, actor, msg.SpaceId, msg.PageId, msg.ParentId, msg.Body)
		return asKnowledgeComment(comment), err
	})
}

func (s *Server) ResolvePageComment(ctx context.Context, req *connect.Request[v1.ResolveKnowledgePageCommentRequest]) (*connect.Response[v1.KnowledgeEmpty], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.ResolveKnowledgePageCommentRequest) (*v1.KnowledgeEmpty, error) {
		return &v1.KnowledgeEmpty{}, s.Knowledge.ResolveComment(ctx, actor, msg.SpaceId, msg.PageId, msg.CommentId, msg.Resolved)
	})
}

func (s *Server) ListAttachments(ctx context.Context, req *connect.Request[v1.KnowledgePageKey]) (*connect.Response[v1.ListKnowledgeAttachmentsResponse], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.KnowledgePageKey) (*v1.ListKnowledgeAttachmentsResponse, error) {
		files, err := s.Knowledge.ListAttachments(ctx, actor, msg.SpaceId, msg.PageId)
		result := &v1.ListKnowledgeAttachmentsResponse{}
		for _, file := range files {
			result.Attachments = append(result.Attachments, asKnowledgeAttachment(file))
		}
		return result, err
	})
}

func (s *Server) CopyAttachment(ctx context.Context, req *connect.Request[v1.CopyKnowledgeAttachmentRequest]) (*connect.Response[v1.KnowledgeAttachment], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.CopyKnowledgeAttachmentRequest) (*v1.KnowledgeAttachment, error) {
		file, err := s.Knowledge.CopyAttachment(ctx, actor, msg.SpaceId, msg.PageId, msg.SourcePath)
		return asKnowledgeAttachment(file), err
	})
}

func (s *Server) ApplyPageSteps(ctx context.Context, req *connect.Request[v1.ApplyKnowledgePageStepsRequest]) (*connect.Response[v1.ApplyKnowledgePageStepsResponse], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.ApplyKnowledgePageStepsRequest) (*v1.ApplyKnowledgePageStepsResponse, error) {
		if !wikiClientID(actor, msg.ClientId) {
			return nil, fs.ErrInvalid
		}
		steps := make([]json.RawMessage, 0, len(msg.StepsJson))
		for _, step := range msg.StepsJson {
			steps = append(steps, json.RawMessage(step))
		}
		result, err := s.Knowledge.Apply(ctx, actor, msg.SpaceId, msg.PageId, knowledge.ApplyInput{
			BaseRevision: msg.BaseRevision, ClientID: msg.ClientId, OperationID: msg.OperationId, Steps: steps,
		})
		if err == nil {
			s.wikiPresence.wake(wikiPageKey{msg.SpaceId, msg.PageId})
		}
		reply := &v1.ApplyKnowledgePageStepsResponse{Page: asKnowledgePage(result.Page)}
		if len(result.Batch.Steps) != 0 {
			reply.Batch = asKnowledgeBatch(result.Batch)
		}
		return reply, err
	})
}

func (s *Server) OpenPageChat(ctx context.Context, req *connect.Request[v1.KnowledgePageKey]) (*connect.Response[v1.OpenKnowledgePageChatResponse], error) {
	return knowledgeCall(s, ctx, req, func(actor string, msg *v1.KnowledgePageKey) (*v1.OpenKnowledgePageChatResponse, error) {
		chat, err := s.Agents.GetOrCreatePageConversation(ctx, actor, msg.SpaceId, msg.PageId)
		if err != nil {
			return nil, err
		}
		return &v1.OpenKnowledgePageChatResponse{ConversationId: chat.ID}, nil
	})
}

func (s *Server) knowledgeRoutes(api *echo.Group) {
	const path = "/knowledge/spaces/:spaceId/pages/:pageId/attachments"
	api.POST(path, s.knowledgeAttachmentRoute(false))
	api.Match([]string{http.MethodGet, http.MethodHead}, path+"/:attachmentId", s.knowledgeAttachmentRoute(true))
}

func (s *Server) knowledgeAttachmentRoute(download bool) echo.HandlerFunc {
	return func(c *echo.Context) error {
		spaceID, pageID, attachmentID := c.Param("spaceId"), c.Param("pageId"), c.Param("attachmentId")
		s.libraryAuth(func(w http.ResponseWriter, r *http.Request, actor string) {
			if s.Knowledge == nil {
				http.Error(w, "资料空间服务暂不可用", http.StatusServiceUnavailable)
				return
			}
			if download {
				s.serveKnowledgeAttachment(w, r, actor, spaceID, pageID, attachmentID)
				return
			}
			file, err := s.Knowledge.UploadAttachment(r.Context(), actor, spaceID, pageID, r.URL.Query().Get("name"), r.Body)
			if err != nil {
				s.libraryError(w, r, err)
				return
			}
			libraryJSON(w, http.StatusCreated, struct {
				ID          string `json:"id"`
				Name        string `json:"name"`
				ContentType string `json:"contentType"`
				Size        int64  `json:"size"`
				CreatedAt   int64  `json:"createdAt"`
			}{file.ID, file.Name, file.ContentType, file.Size, file.CreatedAt})
		}).ServeHTTP(c.Response(), c.Request())
		return nil
	}
}

func (s *Server) serveKnowledgeAttachment(w http.ResponseWriter, r *http.Request, actor, spaceID, pageID, attachmentID string) {
	file, content, err := s.Knowledge.GetAttachment(r.Context(), actor, spaceID, pageID, attachmentID)
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	disposition := attachmentDisposition(file.Name, "attachment")
	contentType := "application/octet-stream"
	if r.URL.Query().Get("preview") == "1" && wikiInlineMedia(file.ContentType) {
		disposition = ""
		contentType = file.ContentType
	}
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	s.serveTransferContent(w, r, content, contentType, disposition)
}

func wikiInlineMedia(contentType string) bool {
	switch strings.ToLower(contentType) {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "video/mp4", "video/webm",
		"audio/mpeg", "audio/ogg", "audio/wave", "audio/wav", "application/pdf":
		return true
	}
	return false
}
