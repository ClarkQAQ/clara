package storageapi

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"strings"
	"time"

	storedblob "clara/ent/cloud/blob"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/cloud/cloud/endpoint"
	"clara/internal/selected/observability/cloud/api"
	blob "clara/internal/selected/storage/cloud"
	"connectrpc.com/connect"
)

func (s StorageAPI) AdminListBlobs(ctx context.Context, req *connect.Request[v1.AdminListBlobsRequest]) (*connect.Response[v1.AdminListBlobsResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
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
		return nil, s.RPCError(ctx, err)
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

func (s StorageAPI) adminBlobMIME(ctx context.Context, row blob.AdminObject) string {
	if row.MIME != "" || row.Size == 0 {
		return row.MIME
	}
	prefix, err := s.contentPrefix(ctx, blob.DownloadContent{Entry: blob.Entry{Size: row.Size}, Revision: row.Digest})
	if err != nil {
		return ""
	}
	media, _, _ := mime.ParseMediaType(http.DetectContentType(prefix))
	if media == PreviewUnknown {
		return PreviewFileType(row.Name, prefix, int64(len(prefix)) == row.Size)
	}
	return media
}

func (s StorageAPI) AdminListBlobReferences(ctx context.Context, req *connect.Request[v1.AdminListBlobReferencesRequest]) (*connect.Response[v1.AdminListBlobReferencesResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	rows, next, err := s.Blobs.AdminReferences(ctx, req.Msg.Digest, req.Msg.Cursor)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	var ids []string
	for _, r := range rows {
		if len(ids) == 0 || ids[len(ids)-1] != r.AccountID {
			ids = append(ids, r.AccountID)
		}
	}
	labels, err := observabilityapi.ObservabilityAPI{Context: s.Context}.AccountLabels(ctx, ids)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	out := &v1.AdminListBlobReferencesResponse{NextCursor: next}
	for _, r := range rows {
		out.References = append(out.References, &v1.AdminBlobReference{Account: observabilityapi.AccountReference(labels, r.AccountID, ""), AccountReferences: r.Total, Kind: r.Kind, Path: strings.ToValidUTF8(string(r.Path), "�"), Trashed: r.Trashed})
	}
	return connect.NewResponse(out), nil
}

func (s StorageAPI) AdminCreateBlobDownload(ctx context.Context, req *connect.Request[v1.AdminCreateBlobDownloadRequest]) (*connect.Response[v1.AdminCreateBlobDownloadResponse], error) {
	admin, err := s.Admin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	content, err := s.Blobs.AdminContent(ctx, req.Msg.Digest, "")
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	ticket := DownloadTicket{Account: admin.ID, Hash: content.Revision, Expiry: time.Now().Add(downloadLifetime).Unix(),
		Target: TransferTarget{Kind: "admin_blob", Name: attachmentName(content.Path, "")}, Purpose: "download", ContentType: PreviewUnknown}
	if req.Msg.Preview {
		ticket.Purpose = "preview"
		ticket.ContentType, err = s.detectPreviewType(ctx, content)
		if err != nil {
			return nil, s.RPCError(ctx, err)
		}
	}
	url, err := s.SignDownloadTicket(ticket)
	if errors.Is(err, errDownloadKey) {
		return nil, endpoint.ConnectError(connect.CodeFailedPrecondition, err)
	}
	return endpoint.Response(&v1.AdminCreateBlobDownloadResponse{Url: url, ExpiresAt: ticket.Expiry * 1000, ContentType: ticket.ContentType, Size: content.Size, Name: ticket.Target.Name}, s.RPCError(ctx, err))
}

func (s StorageAPI) AdminPreviewBlobDeletion(ctx context.Context, req *connect.Request[v1.AdminPreviewBlobDeletionRequest]) (*connect.Response[v1.AdminPreviewBlobDeletionResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	p, err := s.Blobs.PreviewDeletion(ctx, req.Msg.Digests)
	return endpoint.Response(&v1.AdminPreviewBlobDeletionResponse{Revision: p.Revision, Objects: p.Objects, Bytes: p.Bytes, Accounts: p.Accounts, References: p.References, AdditionalFiles: p.AdditionalFiles, Pages: p.Pages, Skills: p.Skills}, s.RPCError(ctx, err))
}

func (s StorageAPI) AdminDeleteBlobs(ctx context.Context, req *connect.Request[v1.AdminDeleteBlobsRequest]) (*connect.Response[v1.AdminDeleteBlobsResponse], error) {
	actor, err := s.AdminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.Blobs.DeleteObjects(ctx, actor, req.Msg.Digests, req.Msg.Revision, req.Msg.ConfirmReferences)
	if errors.Is(err, blob.ErrDeletionChanged) {
		return nil, endpoint.PublicConnectError(connect.CodeAborted, "blob_deletion_changed", err.Error())
	}
	return endpoint.Response(&v1.AdminDeleteBlobsResponse{FailedDigests: result.Failed, ReusedDigests: result.Reused}, s.RPCError(ctx, err))
}
