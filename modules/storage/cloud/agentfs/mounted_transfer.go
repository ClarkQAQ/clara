package agentfs

import (
	"context"
	"errors"
	"io"
	"io/fs"

	"clara/internal/selected/storage/cloud"
	corefs "clara/pkg/tool/fs"
)

// Single-file mounts have no writable sibling path. Stage the input using
// the blob store and publish it with the mount's normal revision check.
type mountedTransfer struct {
	accountTransfer
	destination mountEntry
	body        *blob.StagedContent
	revision    string
	mode        fs.FileMode
}

func (f *mountedTransfer) WriteStream(ctx context.Context, _ corefs.Path, r io.Reader, opts corefs.WriteOptions) (corefs.Entry, error) {
	revision, err := f.namespace().revision(ctx, f.destination.virtual)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return corefs.Entry{}, localFileError(err)
	}
	f.revision, f.mode = revision, opts.Mode
	f.body, err = blob.StageContent(ctx, r, f.Store.MaxUploadBytes())
	if err != nil {
		return corefs.Entry{}, localFileError(err)
	}
	return corefs.Entry{Size: f.body.Size}, nil
}

func (f *mountedTransfer) publish(ctx context.Context, overwrite bool) error {
	if f.body == nil {
		return fs.ErrInvalid
	}
	_, err := f.namespace().storage(f.destination).WriteStaged(ctx, f.Account, f.destination.physical, f.body, f.mode, false, overwrite, f.revision)
	return localFileError(err)
}

func (f *mountedTransfer) RenameNoReplace(ctx context.Context, from, to corefs.Path) error {
	target, err := f.target(to)
	if err != nil {
		return err
	}
	if target.Scheme != "local" || target.Path != f.destination.virtual {
		return f.Files.RenameNoReplace(ctx, from, to)
	}
	return f.publish(ctx, false)
}
func (f *mountedTransfer) RenameReplacing(ctx context.Context, _, _ corefs.Path) error {
	return f.publish(ctx, true)
}
func (f *mountedTransfer) DiscardTransfer(context.Context, corefs.Path) error { return nil }
