package server

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"strings"
	"time"

	"clara/internal/blob"
	storedblob "clara/internal/db/ent/blob"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
)

func (s *Server) AdminListBlobs(ctx context.Context, req *connect.Request[v1.AdminListBlobsRequest]) (*connect.Response[v1.AdminListBlobsResponse], error) {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	input := req.Msg
	fields := map[v1.AdminBlobSort]string{
		v1.AdminBlobSort_ADMIN_BLOB_SORT_CREATED_AT: storedblob.FieldCreatedAt,
		v1.AdminBlobSort_ADMIN_BLOB_SORT_TOUCHED_AT: storedblob.FieldTouchedAt,
		v1.AdminBlobSort_ADMIN_BLOB_SORT_SIZE:       storedblob.FieldSize,
	}
	rows, next, err := s.Blobs.AdminList(ctx, blob.AdminFilter{Prefix: input.DigestPrefix, Sort: fields[input.Sort], Ascending: input.Ascending, Referenced: input.Referenced, Cursor: input.Cursor})
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	out := &v1.AdminListBlobsResponse{NextCursor: next}
	for _, r := range rows {
		out.Blobs = append(out.Blobs, &v1.AdminBlob{
			Digest: r.Digest, Name: r.Name, MimeType: s.adminBlobMIME(ctx, r),
			CreatedAt: r.CreatedAt, TouchedAt: r.TouchedAt, Size: r.Size, Accounts: r.Accounts, References: r.References,
		})
	}
	return connect.NewResponse(out), nil
}

func (s *Server) adminBlobMIME(ctx context.Context, row blob.AdminObject) string {
	if row.MIME != "" || row.Size == 0 {
		return row.MIME
	}
	prefix, err := s.contentPrefix(ctx, blob.DownloadContent{Entry: blob.Entry{Size: row.Size}, Revision: row.Digest})
	if err != nil {
		return ""
	}
	media, _, _ := mime.ParseMediaType(http.DetectContentType(prefix))
	if media == previewUnknown {
		return previewFileType(row.Name, prefix, int64(len(prefix)) == row.Size)
	}
	return media
}

func (s *Server) AdminListBlobReferences(ctx context.Context, req *connect.Request[v1.AdminListBlobReferencesRequest]) (*connect.Response[v1.AdminListBlobReferencesResponse], error) {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	rows, next, err := s.Blobs.AdminReferences(ctx, req.Msg.Digest, req.Msg.Cursor)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	var ids []string
	for _, r := range rows {
		if len(ids) == 0 || ids[len(ids)-1] != r.AccountID {
			ids = append(ids, r.AccountID)
		}
	}
	labels, err := s.accountLabels(ctx, ids)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	out := &v1.AdminListBlobReferencesResponse{NextCursor: next}
	for _, r := range rows {
		out.References = append(out.References, &v1.AdminBlobReference{Account: accountReference(labels, r.AccountID, ""), AccountReferences: r.Total, Kind: r.Kind, Path: strings.ToValidUTF8(string(r.Path), "�"), Trashed: r.Trashed})
	}
	return connect.NewResponse(out), nil
}

func (s *Server) AdminCreateBlobDownload(ctx context.Context, req *connect.Request[v1.AdminCreateBlobDownloadRequest]) (*connect.Response[v1.AdminCreateBlobDownloadResponse], error) {
	admin, err := s.admin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	content, err := s.Blobs.AdminContent(ctx, req.Msg.Digest, "")
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	ticket := downloadTicket{Account: admin.ID, Hash: content.Revision, Expiry: time.Now().Add(downloadLifetime).Unix(),
		Target: transferTarget{Kind: "admin_blob", Name: attachmentName(content.Path, "")}, Purpose: "download", ContentType: previewUnknown}
	if req.Msg.Preview {
		ticket.Purpose = "preview"
		ticket.ContentType, err = s.detectPreviewType(ctx, content)
		if err != nil {
			return nil, s.rpcError(ctx, err)
		}
	}
	url, err := s.signDownloadTicket(ticket)
	if errors.Is(err, errDownloadKey) {
		return nil, connectError(connect.CodeFailedPrecondition, err)
	}
	return response(&v1.AdminCreateBlobDownloadResponse{Url: url, ExpiresAt: ticket.Expiry * 1000, ContentType: ticket.ContentType, Size: content.Size, Name: ticket.Target.Name}, s.rpcError(ctx, err))
}

func (s *Server) AdminPreviewBlobDeletion(ctx context.Context, req *connect.Request[v1.AdminPreviewBlobDeletionRequest]) (*connect.Response[v1.AdminPreviewBlobDeletionResponse], error) {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	p, err := s.Blobs.PreviewDeletion(ctx, req.Msg.Digests)
	return response(&v1.AdminPreviewBlobDeletionResponse{Revision: p.Revision, Objects: p.Objects, Bytes: p.Bytes, Accounts: p.Accounts, References: p.References, AdditionalFiles: p.AdditionalFiles, Pages: p.Pages, SpaceResets: p.SpaceResets, Skills: p.Skills}, s.rpcError(ctx, err))
}

func (s *Server) AdminDeleteBlobs(ctx context.Context, req *connect.Request[v1.AdminDeleteBlobsRequest]) (*connect.Response[v1.AdminDeleteBlobsResponse], error) {
	actor, err := s.adminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.Blobs.DeleteObjects(ctx, actor, req.Msg.Digests, req.Msg.Revision, req.Msg.ConfirmReferences, s.Knowledge.ResetSpaceDocument)
	if errors.Is(err, blob.ErrDeletionChanged) {
		return nil, publicConnectError(connect.CodeAborted, "blob_deletion_changed", err.Error())
	}
	return response(&v1.AdminDeleteBlobsResponse{FailedDigests: result.Failed, ReusedDigests: result.Reused}, s.rpcError(ctx, err))
}
