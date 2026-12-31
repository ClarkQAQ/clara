package agentfs

import (
	"context"
	"io"
	"path"

	"clara/internal/selected/storage/cloud"
	corefs "clara/pkg/tool/fs"
)

func (f Files) ReadDirPage(ctx context.Context, root corefs.Path, offset, limit int) ([]corefs.Entry, int, bool, error) {
	target, err := f.target(root)
	if err != nil || target.Scheme != "local" {
		return nil, 0, false, err
	}
	if f.moving != nil {
		if relative, ok := WorkspaceName(f.moving.root, target.Path); ok {
			rows, count, err := f.moving.Page(ctx, relative, offset, limit)
			if err != nil {
				return nil, 0, true, localFileError(err)
			}
			return f.directoryEntries(target.Path, rows), count, true, nil
		}
	}
	namespace := f.namespace()
	entry, err := namespace.lookup(target.Path)
	if err != nil {
		return nil, 0, true, localFileError(err)
	}
	if entry.synthetic || entry.attachment || entry.scope != blob.Space {
		return nil, 0, false, nil
	}
	var chat string
	if f.ConversationFiles != nil {
		chat = f.ConversationFiles.ConversationID
	}
	rows, count, err := f.Store.DirectoryPage(ctx, f.Account, chat, entry.share, entry.physical, offset, limit)
	if err != nil {
		return nil, 0, true, localFileError(err)
	}
	return f.directoryEntries(entry.virtual, rows), count, true, nil
}

func (f Files) directoryEntries(root string, rows []blob.Entry) []corefs.Entry {
	items := make([]corefs.Entry, 0, len(rows))
	for _, row := range rows {
		row.Path = path.Join(root, path.Base(row.Path))
		items = append(items, f.entry(row))
	}
	return items
}

// Use one keyset scan for ordinary and shared folders. Virtual directories and
// native device paths retain their own filesystem traversal.
func (f Files) ScanFiles(ctx context.Context, root corefs.Path, visit func([]corefs.ScanFile) bool) (bool, error) {
	target, err := f.target(root)
	if err != nil || target.Scheme != "local" {
		return false, err
	}
	namespace := f.namespace()
	entry, err := namespace.lookup(target.Path)
	if err != nil {
		return true, localFileError(err)
	}
	if entry.synthetic || entry.attachment || entry.scope != blob.Space {
		return false, nil
	}
	if _, err := namespace.Stat(ctx, target.Path); err != nil {
		return true, localFileError(err)
	}
	roots, err := namespace.searchRoots(ctx, entry)
	if err != nil {
		return true, localFileError(err)
	}
	var chat string
	if f.ConversationFiles != nil {
		chat = f.ConversationFiles.ConversationID
	}
	for _, source := range roots {
		stopped := false
		err := f.Store.ScanFiles(ctx, f.Account, chat, source, func(contents []blob.DownloadContent) bool {
			batch := make([]corefs.ScanFile, 0, len(contents))
			for _, content := range contents {
				batch = append(batch, corefs.ScanFile{Entry: f.entry(content.Entry), Open: func(ctx context.Context) (io.ReadCloser, error) {
					return f.Store.OpenScanFile(ctx, content)
				}})
			}
			stopped = !visit(batch)
			return !stopped
		})
		if err != nil || stopped {
			return true, localFileError(err)
		}
	}
	return true, ctx.Err()
}
