package blob

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/archivejob"
)

type archiveUpload struct {
	Progress   int64 `json:"progress,omitempty"`
	ID         string
	Parts      []archivePart
	Completing bool
}
type archivePart struct {
	PartNumber int
	ETag       string
}
type archiveCompletion struct {
	XMLName xml.Name      `xml:"CompleteMultipartUpload"`
	Parts   []archivePart `xml:"Part"`
}

// S3 permits 10,000 parts. Increase part length for large inputs without
// increasing the streaming buffer.
func archivePartSize(n int64) int64 { return max(8<<20, (n-1)/10000+1) }

func (s *Store) loadParts(id string) (archiveUpload, error) {
	var state archiveUpload
	raw, err := os.ReadFile(filepath.Join(s.archiveDir(id), "multipart"))
	if err == nil {
		err = json.Unmarshal(raw, &state)
	}
	return state, err
}
func (s *Store) archiveUpload(ctx context.Context, remote objectStore, id string) (archiveUpload, error) {
	state, err := s.loadParts(id)
	if !errors.Is(err, fs.ErrNotExist) {
		return state, err
	}
	resp, err := remote.request(ctx, remote.endpoint, "POST", remote.objectKey(archiveKey(id)), nil, s3Payload{query: url.Values{"uploads": {""}}})
	if err != nil {
		return state, err
	}
	defer resp.Body.Close()
	var result struct {
		UploadID string `xml:"UploadId"`
	}
	if err = xml.NewDecoder(resp.Body).Decode(&result); err != nil {
		return state, err
	}
	if result.UploadID == "" {
		return state, fs.ErrInvalid
	}
	state.ID = result.UploadID
	return state, s.saveParts(id, state)
}
func (s *Store) saveParts(id string, state archiveUpload) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	file := filepath.Join(s.archiveDir(id), "multipart")
	if err = os.WriteFile(file+".tmp", raw, 0600); err != nil {
		return err
	}
	return os.Rename(file+".tmp", file)
}
func (s *Store) abortParts(ctx context.Context, remote objectStore, id string) error {
	state, err := s.loadParts(id)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	resp, err := remote.request(ctx, remote.endpoint, "DELETE", remote.objectKey(archiveKey(id)), nil, s3Payload{query: url.Values{"uploadId": {state.ID}}})
	if err != nil && !errors.Is(s3ObjectError(err), fs.ErrNotExist) {
		var failure *s3ResponseError
		if !errors.As(err, &failure) || failure.status != http.StatusNotFound || failure.code != "NoSuchUpload" {
			return err
		}
	}
	if resp != nil {
		resp.Body.Close()
	}
	return os.Remove(filepath.Join(s.archiveDir(id), "multipart"))
}
func (s *Store) completeParts(ctx context.Context, remote objectStore, id string, state archiveUpload) error {
	data, err := xml.Marshal(archiveCompletion{Parts: state.Parts})
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	resp, err := remote.request(ctx, remote.endpoint, "POST", remote.objectKey(archiveKey(id)), nil, s3Payload{query: url.Values{"uploadId": {state.ID}}, hash: hex.EncodeToString(sum[:]), size: int64(len(data)), body: bytes.NewReader(data)})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var result struct {
		XMLName xml.Name `xml:"CompleteMultipartUploadResult"`
	}
	if err := xml.NewDecoder(resp.Body).Decode(&result); err != nil {
		return err
	}
	return os.Remove(filepath.Join(s.archiveDir(id), "multipart"))
}
func partQuery(id string, index int) url.Values {
	return url.Values{"uploadId": {id}, "partNumber": {strconv.Itoa(index)}}
}

func (t *archiveTask) cacheZIP(ctx context.Context, f *os.File, size int64) error {
	remote, ok := t.backend.(objectStore)
	if !ok {
		return nil
	}
	id := t.job.ID
	if _, err := os.Stat(filepath.Join(t.dir, "direct")); err == nil && t.job.Operation != "export" {
		return nil
	}
	part := archivePartSize(size)
	if size <= part {
		meta, err := scanContent(ctx, io.NewSectionReader(f, 0, size), size, io.Discard)
		if err != nil {
			return err
		}
		return remote.putStream(ctx, archiveKey(id), f, size, meta.SHA256, meta.md5)
	}
	if err := t.abortParts(ctx, remote, id); err != nil {
		return err
	}
	state, err := t.archiveUpload(ctx, remote, id)
	if err != nil {
		return err
	}
	for offset := int64(0); offset < size; offset += part {
		n := min(part, size-offset)
		reader := io.NewSectionReader(f, offset, n)
		meta, err := scanContent(ctx, reader, n, io.Discard)
		if err != nil {
			return err
		}
		index := len(state.Parts) + 1
		resp, err := remote.request(ctx, remote.endpoint, "PUT", remote.objectKey(archiveKey(id)), nil, s3Payload{body: reader, size: n, hash: meta.SHA256, query: partQuery(state.ID, index)})
		if err != nil {
			return err
		}
		if err = resp.Body.Close(); err != nil {
			return err
		}
		state.Parts = append(state.Parts, archivePart{index, resp.Header.Get("ETag")})
	}
	return t.completeParts(ctx, remote, id, state)
}

type ArchivePartURL struct {
	IdleTimeoutMS int64  `json:"idleTimeoutMs"`
	URL           string `json:"url"`
	Size          int64  `json:"size"`
}

func (s *Store) ArchivePart(ctx context.Context, actor, id string) (ArchivePartURL, error) {
	s.archives.transfer.Lock()
	defer s.archives.transfer.Unlock()
	var out ArchivePartURL
	job, err := s.Archive(ctx, actor, id)
	if err != nil {
		return out, err
	}
	if job.State != "uploading" || job.ExpiresAt <= time.Now().UnixMilli() {
		return out, ErrVersionConflict
	}
	out.IdleTimeoutMS = s.Limits().UploadIdleMilliseconds()
	out.Size = min(archivePartSize(job.Bytes), job.Bytes-job.Processed)
	remote, ok := s.backend.(objectStore)
	if !ok || s.UploadMode() != "presigned" {
		out.Size = min(out.Size, 8<<20)
		return out, nil
	}
	state, err := s.archiveUpload(ctx, remote, id)
	if err != nil {
		return out, err
	}
	now, ttl := time.Now(), s.presignTTL()
	out.URL, err = remote.presign(http.MethodPut, remote.objectKey(archiveKey(id)), nil, partQuery(state.ID, int(job.Processed/archivePartSize(job.Bytes))+1), ttl, now)
	if err == nil {
		err = s.extendArchivePart(ctx, job, s.uploadCleanup(now.Add(ttl)))
	}
	return out, err
}

// ReportArchiveProgress only renews the job. Confirmation owns the offset.
func (s *Store) ReportArchiveProgress(ctx context.Context, actor, id string, offset, received int64) error {
	return s.updateArchiveProgress(ctx, actor, id, offset, received, false)
}

// RenewArchiveUpload keeps a legacy multipart upload alive without reporting bytes.
func (s *Store) RenewArchiveUpload(ctx context.Context, actor, id string) error {
	return s.updateArchiveProgress(ctx, actor, id, 0, 0, true)
}

func (s *Store) updateArchiveProgress(ctx context.Context, actor, id string, offset, received int64, heartbeat bool) error {
	s.archives.transfer.Lock()
	defer s.archives.transfer.Unlock()
	job, err := s.Archive(ctx, actor, id)
	if err != nil {
		return err
	}
	if s.UploadMode() != "presigned" || job.State != "uploading" || job.ExpiresAt <= time.Now().UnixMilli() {
		return ErrVersionConflict
	}
	if !heartbeat {
		if offset != job.Processed {
			return ErrVersionConflict
		}
		if received <= 0 || received > min(archivePartSize(job.Bytes), job.Bytes-offset) {
			return fs.ErrInvalid
		}
	}
	state, err := s.loadParts(id)
	if err != nil {
		return err
	}
	if state.Completing || state.ID == "" {
		return ErrVersionConflict
	}
	if !heartbeat && offset+received <= state.Progress {
		return nil
	}
	now := time.Now()
	err = s.extendArchivePart(ctx, job, max(now.Add(s.archiveTTL()).UnixMilli(), s.uploadCleanup(now)))
	if err != nil || heartbeat {
		return err
	}
	state.Progress = offset + received
	return s.saveParts(id, state)
}

func (s *Store) extendArchivePart(ctx context.Context, job *ent.ArchiveJob, expires int64) error {
	if expires <= job.ExpiresAt {
		return nil
	}
	return s.db.ArchiveJob.UpdateOneID(job.ID).Where(
		archivejob.AccountIDEQ(job.AccountID), archivejob.StateEQ("uploading"), archivejob.ProcessedEQ(job.Processed),
		archivejob.ExpiresAtGT(time.Now().UnixMilli()),
	).SetExpiresAt(expires).Exec(ctx)
}

func (s *Store) ConfirmArchivePart(ctx context.Context, actor, id string, offset int64, tag string) (*ent.ArchiveJob, error) {
	s.archives.transfer.Lock()
	defer s.archives.transfer.Unlock()
	job, err := s.Archive(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	remote, ok := s.backend.(objectStore)
	if !ok || job.State != "uploading" || job.Processed != offset || tag == "" || job.ExpiresAt <= time.Now().UnixMilli() {
		return nil, ErrVersionConflict
	}
	state, err := s.archiveUpload(ctx, remote, id)
	if err != nil {
		return nil, err
	}
	size := archivePartSize(job.Bytes)
	index := int(offset / size)
	if index > len(state.Parts) {
		return nil, ErrVersionConflict
	}
	state.Parts = append(state.Parts[:index], archivePart{index + 1, tag})
	if err = s.saveParts(id, state); err != nil {
		return nil, err
	}
	next := offset + min(size, job.Bytes-offset)
	now := time.Now()
	update := s.db.ArchiveJob.UpdateOneID(id).Where(archivejob.StateEQ("uploading"), archivejob.ProcessedEQ(offset)).SetProcessed(next).SetUpdatedAt(now.UnixMilli()).SetExpiresAt(now.Add(s.archiveTTL()).UnixMilli())
	if next == job.Bytes {
		// Queue the confirmed parts before completing the remote upload. A
		// failed database commit leaves the original upload ID resumable.
		if err = os.WriteFile(filepath.Join(s.archiveDir(id), "direct"), nil, 0600); err != nil {
			return nil, err
		}
		update.SetState("queued").SetProcessed(0)
	}
	return update.Save(ctx)
}

// An interrupted completion may have already consumed the upload ID. Check
// the job's unique object before attempting to complete those parts again.
func (t *archiveTask) finishDirectUpload(ctx context.Context) error {
	id := t.job.ID
	state, err := t.loadParts(id)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	remote, ok := t.backend.(objectStore)
	if !ok {
		return fs.ErrInvalid
	}
	recoverObject := func() error {
		header, err := remote.headObject(ctx, remote.objectKey(archiveKey(id)))
		if err != nil {
			return err
		}
		if header.Get("Content-Length") != strconv.FormatInt(t.job.Bytes, 10) {
			return io.ErrUnexpectedEOF
		}
		return os.Remove(filepath.Join(t.dir, "multipart"))
	}
	if state.Completing {
		if err := recoverObject(); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	} else {
		state.Completing = true
		if err := t.saveParts(id, state); err != nil {
			return err
		}
	}
	err = t.completeParts(ctx, remote, id, state)
	if err != nil && ctx.Err() == nil && recoverObject() == nil {
		return nil
	}
	return err
}

func (t *archiveTask) sourceZIP(ctx context.Context, target LibraryEntry) (*os.File, error) {
	file := filepath.Join(t.dir, "source.zip")
	var r io.ReadCloser
	var err error
	if t.job.Operation == "extract" {
		r, err = t.openExtraction(ctx, target)
	} else if _, statErr := os.Stat(filepath.Join(t.dir, "direct")); statErr == nil {
		if err := t.finishDirectUpload(ctx); err != nil {
			return nil, err
		}
		r, err = t.backend.open(ctx, archiveKey(t.job.ID))
	} else if !errors.Is(statErr, fs.ErrNotExist) {
		return nil, statErr
	}
	if err != nil {
		return nil, err
	}
	if r != nil {
		defer r.Close()
		out, err := os.Create(file)
		if err != nil {
			return nil, err
		}
		n, err := io.Copy(out, contextReader{ctx, r})
		if err = errors.Join(err, out.Close()); err != nil {
			return nil, err
		}
		if n != t.job.Bytes {
			return nil, io.ErrUnexpectedEOF
		}
	}
	return os.Open(file)
}
