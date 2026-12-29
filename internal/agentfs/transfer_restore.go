package agentfs

import (
	"context"
	"io/fs"

	store "clara/internal/store/cloud"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/util/errs"
)

func (f Files) RemoveVerified(ctx context.Context, name corefs.Path, expected corefs.Removal) error {
	_, err := access(ctx, f, name, func(string) (struct{}, error) {
		// Cloud sources are removed by the blob snapshot transaction.
		return struct{}{}, fs.ErrInvalid
	}, func(files corefs.FS, target Target) (struct{}, error) {
		err := corefs.RemoveVerified(ctx, files, corefs.Path(target.Path), expected)
		if err == nil {
			store.MarkCommittedChange(ctx)
		}
		return struct{}{}, err
	})
	return err
}

func (f Files) RestoreTransfer(ctx context.Context, from, to corefs.Path) error {
	source, err := f.target(from)
	if err != nil {
		return err
	}
	// SFTP v3 servers may overwrite on RENAME despite the no-replace
	// protocol contract. Never restore over a concurrently created source.
	if source.Scheme != "device" {
		return errs.New(errs.CodeUnsupported, "atomic source restoration unavailable")
	}
	return f.RenameNoReplace(ctx, from, to)
}
