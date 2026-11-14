package agentfs

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	"clara-cloud/internal/blob"
)

// Namespace is the persistent filesystem shared by the Agent tools and Bash.
type Namespace struct {
	Store   *blob.Store
	Account string
	Root    string
	WorkspaceOptions
}

type WorkspaceOptions struct {
	ProjectID  string
	HideMemory bool
}

type mountEntry struct {
	virtual, physical string
	scope             blob.Scope
	synthetic         bool
	protected         bool
	editable          bool
}

// AccountPath resolves an Agent path to its backing account scope and path.
// Synthetic ancestors have no backing entry.
func AccountPath(root, virtual string) (blob.Scope, string, bool) {
	entry, err := (Namespace{Root: root}).lookup(virtual)
	return entry.scope, entry.physical, err == nil && !entry.synthetic
}

func (n Namespace) lookup(name string) (mountEntry, error) {
	clean, err := blob.Clean(name)
	if err != nil {
		return mountEntry{}, err
	}
	name = virtualPath(n.Root, clean)
	entry := mountEntry{virtual: name}
	if physical, ok := StoragePath(n.Root, name); ok {
		entry.physical, entry.protected = physical, name == SpaceRoot
		return entry, nil
	}
	if name == "/" || name == MountRoot {
		entry.synthetic, entry.protected = true, true
		return entry, nil
	}
	if n.ProjectID != "" {
		switch name {
		case ProjectInstructionsRoot:
			entry.synthetic, entry.protected = true, true
			return entry, nil
		case ProjectInstructionsPath:
			entry.scope, entry.physical = blob.ProjectInstructions, blob.ProjectInstructionsFile(n.ProjectID)
			entry.protected, entry.editable = true, true
			return entry, nil
		}
	}
	if n.Root == "" {
		for _, mount := range accountMounts {
			if !n.allows(mount) || name != mount.path && (mount.file != "" || !pathIn(name, mount.path)) {
				continue
			}
			entry.scope, entry.protected = mount.scope, name == mount.path
			entry.physical = path.Join("/", strings.TrimPrefix(name, mount.path))
			if mount.file != "" {
				entry.physical = mount.file
				entry.editable = true
			}
			return entry, nil
		}
	}
	return mountEntry{}, fs.ErrNotExist
}

func (n Namespace) allows(mount accountMount) bool {
	return !n.HideMemory || (mount.scope != blob.Memory && mount.scope != blob.Index)
}

func (n Namespace) storage(entry mountEntry) *blob.ScopedStore {
	return n.Store.Scope(entry.scope)
}

func (n Namespace) ensureProjectParent(ctx context.Context, entry mountEntry) error {
	if n.Root == "" || path.Dir(entry.virtual) != SpaceRoot {
		return nil
	}
	_, err := n.Store.Stat(ctx, n.Account, n.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return n.Store.Mkdir(ctx, n.Account, n.Root, 0755, true)
	}
	return err
}

func (n Namespace) Stat(ctx context.Context, name string) (blob.Entry, error) {
	entry, err := n.lookup(name)
	if err != nil {
		return blob.Entry{}, err
	}
	if entry.synthetic || entry.virtual == SpaceRoot {
		return blob.Entry{Path: entry.virtual, Mode: fs.ModeDir | 0755}, nil
	}
	item, err := n.storage(entry).Stat(ctx, n.Account, entry.physical)
	item.Path = entry.virtual
	return item, err
}

func (n Namespace) List(ctx context.Context, name string) ([]blob.Entry, error) {
	entry, err := n.lookup(name)
	if err != nil {
		return nil, err
	}
	if entry.synthetic {
		children := []string{MountRoot}
		switch entry.virtual {
		case MountRoot:
			children = []string{SpaceRoot}
			if n.ProjectID != "" {
				children = append(children, ProjectInstructionsRoot)
			}
			if n.Root == "" {
				for _, mount := range accountMounts {
					if n.allows(mount) {
						children = append(children, mount.path)
					}
				}
			}
			slices.Sort(children)
		case ProjectInstructionsRoot:
			children = []string{ProjectInstructionsPath}
		}
		items := make([]blob.Entry, 0, len(children))
		for _, child := range children {
			item, err := n.Stat(ctx, child)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		return items, nil
	}
	items, err := n.storage(entry).List(ctx, n.Account, entry.physical)
	if entry.virtual == SpaceRoot && errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	for i := range items {
		items[i].Path = path.Join(entry.virtual, path.Base(items[i].Path))
	}
	return items, err
}

func (n Namespace) Read(ctx context.Context, name string) ([]byte, error) {
	body, _, err := n.readVersion(ctx, name)
	return body, err
}

func (n Namespace) readVersion(ctx context.Context, name string) ([]byte, string, error) {
	entry, err := n.lookup(name)
	if err != nil {
		return nil, "", err
	}
	if entry.synthetic {
		return nil, "", fs.ErrInvalid
	}
	body, revision, err := n.storage(entry).ReadVersion(ctx, n.Account, entry.physical)
	if !entry.tracksRevision() {
		revision = ""
	}
	return body, revision, err
}

func (m mountEntry) tracksRevision() bool {
	return m.scope == blob.Memory || m.scope == blob.Index || m.scope == blob.ProjectInstructions
}

func (n Namespace) revision(ctx context.Context, name string) (string, error) {
	entry, err := n.lookup(name)
	if err != nil || !entry.tracksRevision() {
		return "", err
	}
	return n.storage(entry).Revision(ctx, n.Account, entry.physical)
}

func (n Namespace) Write(ctx context.Context, name string, body []byte, mode fs.FileMode, parents, overwrite bool) error {
	return n.write(ctx, name, body, mode, parents, overwrite, "")
}

func (n Namespace) write(ctx context.Context, name string, body []byte, mode fs.FileMode, parents, overwrite bool, revision string) error {
	entry, err := n.lookup(name)
	if err != nil {
		return err
	}
	if entry.protected && !entry.editable {
		return fs.ErrPermission
	}
	if !parents {
		if err := n.ensureProjectParent(ctx, entry); err != nil {
			return err
		}
	}
	if revision != "" {
		return n.storage(entry).WriteIfMatch(ctx, n.Account, entry.physical, body, mode, parents, revision)
	}
	return n.storage(entry).Write(ctx, n.Account, entry.physical, body, mode, parents, overwrite)
}

func (n Namespace) Mkdir(ctx context.Context, name string, mode fs.FileMode, parents bool) error {
	entry, err := n.lookup(name)
	if err != nil {
		return err
	}
	if entry.protected {
		if parents && !entry.editable {
			return nil
		}
		return fs.ErrPermission
	}
	if !parents {
		if err := n.ensureProjectParent(ctx, entry); err != nil {
			return err
		}
	}
	return n.storage(entry).Mkdir(ctx, n.Account, entry.physical, mode, parents)
}

func (n Namespace) Remove(ctx context.Context, name string, recursive bool) error {
	entry, err := n.lookup(name)
	if err != nil {
		return err
	}
	if entry.protected {
		return fs.ErrPermission
	}
	return n.storage(entry).Remove(ctx, n.Account, entry.physical, recursive)
}

func (n Namespace) Rename(ctx context.Context, from, to string) error {
	return n.rename(ctx, from, to, false)
}

func (n Namespace) rename(ctx context.Context, from, to string, overwrite bool) error {
	source, err := n.lookup(from)
	if err != nil {
		return err
	}
	destination, err := n.lookup(to)
	if err != nil {
		return err
	}
	if err := allowMove(source, destination); err != nil {
		return err
	}
	store := n.storage(source)
	if overwrite {
		return store.RenameReplacing(ctx, n.Account, source.physical, destination.physical)
	}
	return store.Rename(ctx, n.Account, source.physical, destination.physical)
}

func allowMove(source, destination mountEntry) error {
	if source.protected || destination.protected || source.scope != destination.scope {
		return fs.ErrPermission
	}
	return nil
}

func (n Namespace) SetMetadata(ctx context.Context, name string, mode *fs.FileMode, modified *time.Time) error {
	entry, err := n.lookup(name)
	if err != nil {
		return err
	}
	if entry.protected {
		return fs.ErrPermission
	}
	return n.storage(entry).SetMetadata(ctx, n.Account, entry.physical, mode, modified)
}
