package agentfs

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	"clara/internal/selected/storage/cloud"
	corefs "clara/pkg/tool/fs"
)

// Namespace is the persistent filesystem used by Cloud file tools.
type Namespace struct {
	Store   *blob.Store
	Account string
	Root    string
	WorkspaceOptions
}

type WorkspaceOptions struct {
	ProjectID               string
	HideMemory              bool
	HideAccountInstructions bool
	ResidentInstructions    bool
	ShowHomeGreetings       bool
	Collaboration           Collaboration
	AgentName               string
	ConversationFiles       *ConversationFileAccess
}

type ConversationFileAccess struct {
	ConversationID string
	Resolve        func(context.Context, string) ([]blob.DownloadContent, error)
	ListFolder     func(context.Context, string) ([]blob.Entry, error)
	Search         func(context.Context, string, string, string, int) (blob.SearchPage, error)
}

type mountEntry struct {
	virtual, physical string
	scope             blob.Scope
	share             string
	attachment        bool
	synthetic         bool
	protected         bool
	editable          bool
}

type Collaboration interface {
	BeginAgentEdit(ctx context.Context, actor, fileID, agentName string, anchor, head uint32) (func(), error)
}

// Scoped workspaces without a project expose only their own folder.
func (n Namespace) storageRoot() string {
	if n.ProjectID != "" {
		return ""
	}
	return n.Root
}

func (n Namespace) outsideProject(name string) bool {
	return n.ProjectID != "" && n.Root != "" && !pathIn(name, n.Root)
}

// AccountPath resolves an Agent path to its backing account scope and path.
// Synthetic ancestors have no backing entry.
func (n Namespace) AccountPath(virtual string) (blob.Scope, string, bool) {
	entry, err := n.lookup(virtual)
	return entry.scope, entry.physical, err == nil && !entry.synthetic && !entry.attachment && entry.share == ""
}

func (n Namespace) lookup(name string) (mountEntry, error) {
	clean, err := blob.Clean(name)
	if err != nil {
		return mountEntry{}, err
	}
	name = clean
	entry := mountEntry{virtual: name}
	if n.ConversationFiles != nil {
		if pathIn(name, OutputRoot) && n.ConversationFiles.ConversationID != "" {
			entry.scope = blob.ChatOutputs(n.ConversationFiles.ConversationID)
			entry.physical = path.Join("/", strings.TrimPrefix(name, OutputRoot))
			entry.protected = name == OutputRoot
			return entry, nil
		}
		directory := blob.IsConversationFileDirectory(name)
		if directory || blob.IsLibraryAttachmentPath(name) {
			entry.attachment, entry.protected, entry.synthetic = true, true, directory
			return entry, nil
		}
		if pathIn(name, blob.LibraryFileRoot) {
			return mountEntry{}, fs.ErrNotExist
		}
	}
	if physical, ok := StoragePath(n.storageRoot(), name); ok {
		entry.physical, entry.protected = physical, name == MountRoot || n.outsideProject(physical) || (n.ProjectID != "" && physical == n.Root)
		return entry, nil
	}
	if name == "/" {
		entry.synthetic, entry.protected = true, true
		return entry, nil
	}
	if n.hasAccountMounts() {
		if name == SharedRoot {
			entry.synthetic, entry.protected = true, true
			return entry, nil
		}
		if share, physical, ok := SharedPath(name); ok {
			entry.share, entry.physical, entry.protected = share, physical, physical == "/"
			entry.editable = true
			return entry, nil
		}
		for _, mount := range accountMounts {
			if !n.allows(mount) || name != mount.path {
				continue
			}
			entry.scope, entry.physical = n.accountMountScope(mount), mount.path
			entry.protected, entry.editable = entry.scope != blob.HomeGreetings, true
			return entry, nil
		}
	}
	return mountEntry{}, fs.ErrNotExist
}

func (n Namespace) allows(mount accountMount) bool {
	switch mount.scope {
	case blob.Instructions:
		return !n.HideAccountInstructions
	case blob.Memory:
		return !n.HideMemory
	case blob.HomeGreetings:
		return n.ShowHomeGreetings
	default:
		return true
	}
}

func (n Namespace) hasAccountMounts() bool {
	return n.Root == "" || n.ProjectID != ""
}

func (n Namespace) accountMountScope(mount accountMount) blob.Scope {
	if n.ResidentInstructions && mount.scope == blob.Instructions {
		return blob.ResidentInstructions
	}
	return mount.scope
}

func (n Namespace) storage(entry mountEntry) *blob.ScopedStore {
	if entry.scope == blob.Space && n.ConversationFiles != nil {
		return n.Store.ChatWorkspace(n.ConversationFiles.ConversationID)
	}
	return n.Store.Scope(entry.scope)
}

func (n Namespace) ensureProjectParent(ctx context.Context, entry mountEntry) error {
	if n.Root == "" || n.ProjectID != "" || path.Dir(entry.virtual) != MountRoot {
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
	if entry.attachment {
		return n.statConversationFile(ctx, entry)
	}
	if entry.synthetic || entry.virtual == MountRoot {
		return blob.Entry{Path: entry.virtual, Mode: fs.ModeDir | 0755}, nil
	}
	var item blob.Entry
	switch {
	case entry.share != "":
		item, err = n.Store.SharedStat(ctx, n.Account, entry.share, entry.physical)
	default:
		item, err = n.storage(entry).Stat(ctx, n.Account, entry.physical)
	}
	item.Path = entry.virtual
	if entry.scope == blob.Space && entry.share == "" && n.outsideProject(entry.physical) {
		item.Mode &^= 0222
	}
	return item, err
}

func (n Namespace) List(ctx context.Context, name string) ([]blob.Entry, error) {
	entry, err := n.lookup(name)
	if err != nil {
		return nil, err
	}
	if entry.attachment {
		return n.listConversationFiles(ctx, entry)
	}
	if entry.synthetic {
		children := []string{MountRoot}
		switch entry.virtual {
		case "/":
			if n.ConversationFiles != nil {
				children = append(children, blob.LibraryFileRoot)
				if n.ConversationFiles.ConversationID != "" {
					children = append(children, OutputRoot)
				}
			}
			if n.hasAccountMounts() {
				children = append(children, SharedRoot)
				for _, mount := range accountMounts {
					if n.allows(mount) {
						children = append(children, mount.path)
					}
				}
			}
			slices.Sort(children)
		case SharedRoot:
			roots, err := n.Store.SharedRoots(ctx, n.Account)
			if err != nil {
				return nil, err
			}
			children = children[:0]
			for _, root := range roots {
				children = append(children, root.Virtual)
			}
		}
		items := make([]blob.Entry, 0, len(children))
		for _, child := range children {
			item, err := n.Stat(ctx, child)
			if child == HomeGreetingsPath && errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		return items, nil
	}
	var items []blob.Entry
	switch {
	case entry.share != "":
		items, err = n.Store.SharedList(ctx, n.Account, entry.share, entry.physical)
	default:
		items, err = n.storage(entry).List(ctx, n.Account, entry.physical)
	}
	if entry.virtual == MountRoot && errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	for i := range items {
		items[i].Path = path.Join(entry.virtual, path.Base(items[i].Path))
		if entry.scope == blob.Space && entry.share == "" && n.outsideProject(path.Join(entry.physical, path.Base(items[i].Path))) {
			items[i].Mode &^= 0222
		}
	}
	return items, err
}

func (n Namespace) Read(ctx context.Context, name string) ([]byte, error) {
	body, _, err := n.readVersion(ctx, name)
	return body, err
}

func (n Namespace) readVersion(ctx context.Context, name string) ([]byte, string, error) {
	body, revision, err := n.readContent(ctx, name)
	if err == nil {
		if err := n.Store.CheckFile(body); err != nil {
			return nil, "", err
		}
	}
	return body, revision, err
}

func (n Namespace) readContent(ctx context.Context, name string) ([]byte, string, error) {
	entry, err := n.lookup(name)
	if err != nil {
		return nil, "", err
	}
	if entry.attachment && !entry.synthetic {
		content, err := n.ConversationFile(ctx, entry.virtual)
		if err != nil {
			return nil, "", err
		}
		body, err := n.Store.ReadDownload(ctx, content)
		return body, "", err
	}
	if entry.synthetic {
		if entry.attachment {
			if _, err := n.statConversationFile(ctx, entry); err != nil {
				return nil, "", err
			}
		}
		return nil, "", fs.ErrInvalid
	}
	if entry.share != "" {
		return n.Store.SharedReadVersion(ctx, n.Account, entry.share, entry.physical)
	}
	return n.storage(entry).ReadVersion(ctx, n.Account, entry.physical)
}

func (m mountEntry) sensitive() bool {
	return m.share != ""
}

func (n Namespace) revision(ctx context.Context, name string) (string, error) {
	entry, err := n.lookup(name)
	if err != nil {
		return "", err
	}
	if entry.share != "" {
		return n.Store.SharedRevision(ctx, n.Account, entry.share, entry.physical)
	}
	if entry.attachment || entry.synthetic {
		return "", nil
	}
	return n.storage(entry).Revision(ctx, n.Account, entry.physical)
}

func (n Namespace) Write(ctx context.Context, name string, body []byte, mode fs.FileMode, parents, overwrite bool) error {
	return n.write(ctx, name, body, nil, corefs.WriteOptions{Mode: mode, CreateDirs: parents, Overwrite: overwrite}, "")
}

func (n Namespace) write(ctx context.Context, name string, body []byte, stream io.Reader, options corefs.WriteOptions, revision string) error {
	mode, parents, overwrite := options.Mode, options.CreateDirs, options.Overwrite
	entry, err := n.lookup(name)
	if err != nil {
		return err
	}
	if entry.protected && !entry.editable {
		return fs.ErrPermission
	}
	if overwrite && revision == "" {
		revision, err = n.revision(ctx, name)
		if errors.Is(err, fs.ErrNotExist) {
			overwrite = false
		} else if err != nil {
			return err
		}
	}
	if entry.scope == blob.Space && n.Collaboration != nil && overwrite {
		current, err := n.Stat(ctx, name)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if current.ID != "" {
			start, end := editRange(ctx, name, body)
			finish, err := n.Collaboration.BeginAgentEdit(ctx, n.Account, current.ID, n.AgentName, start, end)
			if err != nil {
				return err
			}
			if finish != nil {
				defer finish()
			}
		}
	}
	if entry.share != "" {
		if stream != nil {
			_, err := n.Store.SharedWriteStream(ctx, n.Account, entry.share, entry.physical, stream, mode, parents, overwrite, revision)
			return err
		}
		return n.Store.SharedWrite(ctx, n.Account, entry.share, entry.physical, body, mode, parents, overwrite, revision)
	}
	if !parents {
		if err := n.ensureProjectParent(ctx, entry); err != nil {
			return err
		}
	}
	if stream != nil {
		_, err := n.storage(entry).WriteStream(ctx, n.Account, entry.physical, stream, mode, parents, overwrite, revision)
		return err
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
	if entry.attachment {
		if parents && entry.synthetic {
			if _, err := n.statConversationFile(ctx, entry); !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		return fs.ErrPermission
	}
	if entry.protected {
		if parents && !entry.editable {
			if entry.scope == blob.Space && n.outsideProject(entry.physical) {
				item, err := n.Stat(ctx, entry.virtual)
				if err != nil || !item.Mode.IsDir() {
					return fs.ErrPermission
				}
			}
			return nil
		}
		return fs.ErrPermission
	}
	switch {
	case entry.share != "":
		return n.Store.SharedMkdir(ctx, n.Account, entry.share, entry.physical, mode, parents)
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
	switch {
	case entry.share != "":
		return n.Store.SharedRemove(ctx, n.Account, entry.share, entry.physical, recursive)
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

	if source.share != "" {
		return n.Store.SharedRename(ctx, n.Account, source.share, source.physical, destination.physical, overwrite)
	}
	store := n.storage(source)
	if overwrite {
		return store.PublishTransfer(ctx, n.Account, source.physical, destination.physical)
	}
	return store.Rename(ctx, n.Account, source.physical, destination.physical)
}

func allowMove(source, destination mountEntry) error {
	if source.protected || destination.protected || source.scope != destination.scope ||
		source.share != destination.share {
		return fs.ErrPermission
	}
	return nil
}

func (n Namespace) SetMetadata(ctx context.Context, name string, mode *fs.FileMode, modified *time.Time) error {
	entry, err := n.lookup(name)
	if err != nil {
		return err
	}
	if entry.protected || entry.sensitive() {
		return fs.ErrPermission
	}
	return n.storage(entry).SetMetadata(ctx, n.Account, entry.physical, mode, modified)
}

func (n Namespace) PatchMeta(ctx context.Context, name string, patch map[string]any, expected int64) (blob.Entry, error) {
	entry, err := n.lookup(name)
	if err != nil {
		return blob.Entry{}, err
	}
	if entry.synthetic || entry.protected && !entry.editable {
		return blob.Entry{}, fs.ErrPermission
	}
	var result blob.Entry
	switch {
	case entry.share != "":
		result, err = n.Store.SharedPatchMeta(ctx, n.Account, entry.share, entry.physical, patch, expected)
	default:
		result, err = n.storage(entry).PatchMeta(ctx, n.Account, entry.physical, patch, expected)
	}
	result.Path = entry.virtual
	return result, err
}
