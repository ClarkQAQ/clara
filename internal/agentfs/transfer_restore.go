package agentfs

import (
	"context"
	"io/fs"
	"strings"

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
	if source.Scheme != "device" && source.Scheme != "container" {
		return errs.New(errs.CodeUnsupported, "atomic source restoration unavailable")
	}
	return f.RenameNoReplace(ctx, from, to)
}

// RetireTransfer lets a container validate all directory members and retire
// the complete source while guest writers are paused.
func (f Files) RetireTransfer(ctx context.Context, from corefs.Path, manifest map[corefs.Path]corefs.Removal) (bool, error) {
	src, err := f.target(from)
	if err != nil || src.Scheme != "container" {
		return false, err
	}
	files, close, err := src.DeviceFiles(ctx, f.Devices, f.Account)
	if err != nil {
		return true, err
	}
	defer close()
	backend, ok := files.(interface {
		RetireTree(context.Context, string, map[string]corefs.Removal) error
	})
	if !ok {
		return true, fs.ErrInvalid
	}
	m := make(map[string]corefs.Removal, len(manifest))
	for name, item := range manifest {
		if name != from && !strings.HasPrefix(name.String(), from.String()+"/") {
			return true, fs.ErrInvalid
		}
		m[src.Path+strings.TrimPrefix(name.String(), from.String())] = item
	}
	err = backend.RetireTree(ctx, src.Path, m)
	if err == nil {
		store.MarkCommittedChange(ctx)
	}
	return true, err
}
