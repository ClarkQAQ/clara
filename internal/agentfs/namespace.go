package agentfs

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	"clara/internal/blob"
)

// Namespace is the persistent filesystem shared by the Agent tools and Bash.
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
	Wiki                    WikiStorage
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
	wiki              bool
	synthetic         bool
	protected         bool
	editable          bool
	packRoot          bool
}

type WikiStorage interface {
	StorageCreate(ctx context.Context, actor, operationID, folderID, spaceID, title, markdown string) (blob.LibraryEntry, error)
	StorageStat(context.Context, string, string) (blob.Entry, error)
	StorageList(context.Context, string, string) ([]blob.Entry, error)
	StorageRead(context.Context, string, string) ([]byte, string, error)
	StorageDownloadMetadata(context.Context, string, string) (blob.DownloadContent, error)
	StorageWrite(context.Context, string, string, []byte, bool, bool, string, string) error
	StorageMkdir(context.Context, string, string, bool) error
	StorageRemove(context.Context, string, string, bool) error
	StorageRename(context.Context, string, string, string) error
	StoragePatchMeta(context.Context, string, string, map[string]any, int64) (blob.Entry, error)
	StorageSearch(context.Context, string, string, string, string, int) (blob.SearchPage, error)
	StorageSearchSpaces(context.Context, string, string, string, string, int) (blob.SearchPage, error)
}

// AccountPath resolves an Agent path to its backing account scope and path.
// Synthetic ancestors have no backing entry.
func (n Namespace) AccountPath(virtual string) (blob.Scope, string, bool) {
	entry, err := n.lookup(virtual)
	return entry.scope, entry.physical, err == nil && !entry.synthetic && !entry.wiki && entry.share == ""
}

func (n Namespace) lookup(name string) (mountEntry, error) {
	clean, err := blob.Clean(name)
	if err != nil {
		return mountEntry{}, err
	}
	name = virtualPath(n.Root, clean)
	entry := mountEntry{virtual: name}
	if n.ConversationFiles != nil {
		directory := blob.IsConversationFileDirectory(name)
		if directory || blob.IsConversationFilePath(name) || blob.IsLibraryAttachmentPath(name) {
			entry.scope, entry.physical, entry.protected, entry.synthetic = blob.ConversationFiles, name, true, directory
			return entry, nil
		}
		if pathIn(name, blob.LibraryFileRoot) {
			return mountEntry{}, fs.ErrNotExist
		}
	}
	if n.Root != "" && n.ProjectID != "" && pathIn(name, AccountLibraryRoot) {
		entry.physical, entry.protected = path.Join("/", strings.TrimPrefix(name, AccountLibraryRoot)), true
		return entry, nil
	}
	if physical, ok := StoragePath(n.Root, name); ok {
		entry.physical, entry.protected = physical, name == SpaceRoot
		return entry, nil
	}
	if name == "/" || name == MountRoot {
		entry.synthetic, entry.protected = true, true
		return entry, nil
	}
	if n.Wiki != nil && pathIn(name, WikiRoot) {
		entry.wiki, entry.protected = true, name == WikiRoot
		entry.physical = path.Join("/", strings.TrimPrefix(name, WikiRoot))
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
			if !n.allows(mount) || name != mount.path && (mount.file != "" || !pathIn(name, mount.path)) {
				continue
			}
			entry.scope = n.accountMountScope(mount)
			entry.protected = name == mount.path && entry.scope != blob.HomeGreetings
			entry.physical = path.Join("/", strings.TrimPrefix(name, mount.path))
			if entry.physical != "/" && path.Dir(entry.physical) == "/" &&
				(entry.scope == blob.SkillPacks || entry.scope == blob.StickerPacks) {
				entry.protected, entry.packRoot = true, true
			}
			if mount.file != "" {
				entry.physical = mount.file
				entry.editable = true
			}
			if entry.scope == blob.Index && entry.physical != "/" {
				if _, err := blob.CleanIndexDocumentPath(entry.physical); err != nil {
					return mountEntry{}, err
				}
			}
			return entry, nil
		}
	}
	return mountEntry{}, fs.ErrNotExist
}

func (n Namespace) allows(mount accountMount) bool {
	switch mount.scope {
	case blob.Instructions:
		return !n.HideAccountInstructions
	case blob.Memory, blob.Index:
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
	if n.Root == "" || n.ProjectID != "" || path.Dir(entry.virtual) != SpaceRoot {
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
	if entry.scope == blob.ConversationFiles {
		return n.statConversationFile(ctx, entry)
	}
	if entry.synthetic || entry.virtual == SpaceRoot {
		return blob.Entry{Path: entry.virtual, Mode: fs.ModeDir | 0755}, nil
	}
	var item blob.Entry
	switch {
	case entry.wiki:
		item, err = n.Wiki.StorageStat(ctx, n.Account, entry.physical)
	case entry.share != "":
		item, err = n.Store.SharedStat(ctx, n.Account, entry.share, entry.physical)
	default:
		item, err = n.storage(entry).Stat(ctx, n.Account, entry.physical)
	}
	item.Path = entry.virtual
	if pathIn(entry.virtual, AccountLibraryRoot) {
		item.Mode &^= 0222
	}
	return item, err
}

func (n Namespace) List(ctx context.Context, name string) ([]blob.Entry, error) {
	entry, err := n.lookup(name)
	if err != nil {
		return nil, err
	}
	if entry.scope == blob.ConversationFiles {
		return n.listConversationFiles(ctx, entry)
	}
	if entry.synthetic {
		children := []string{MountRoot}
		switch entry.virtual {
		case MountRoot:
			children = []string{SpaceRoot}
			if n.ConversationFiles != nil {
				children = append(children, blob.LibraryFileRoot)
			}
			if n.Wiki != nil {
				children = append(children, WikiRoot)
			}
			if n.ProjectID != "" {
				children = append(children, ProjectInstructionsRoot)
				if n.Root != "" {
					children = append(children, AccountLibraryRoot)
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
		case ProjectInstructionsRoot:
			children = []string{ProjectInstructionsPath}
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
	case entry.wiki:
		items, err = n.Wiki.StorageList(ctx, n.Account, entry.physical)
	case entry.share != "":
		items, err = n.Store.SharedList(ctx, n.Account, entry.share, entry.physical)
	default:
		items, err = n.storage(entry).List(ctx, n.Account, entry.physical)
	}
	if entry.virtual == SpaceRoot && errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	for i := range items {
		items[i].Path = path.Join(entry.virtual, path.Base(items[i].Path))
		if pathIn(entry.virtual, AccountLibraryRoot) {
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
	if entry.scope == blob.ConversationFiles && !entry.synthetic {
		content, err := n.ConversationFile(ctx, entry.virtual)
		if err != nil {
			return nil, "", err
		}
		body, err := n.Store.ReadDownload(ctx, content)
		return body, "", err
	}
	if entry.synthetic {
		if entry.scope == blob.ConversationFiles {
			if _, err := n.statConversationFile(ctx, entry); err != nil {
				return nil, "", err
			}
		}
		return nil, "", fs.ErrInvalid
	}
	switch {
	case entry.wiki:
		return n.Wiki.StorageRead(ctx, n.Account, entry.physical)
	case entry.share != "":
		return n.Store.SharedReadVersion(ctx, n.Account, entry.share, entry.physical)
	}
	body, revision, err := n.storage(entry).ReadVersion(ctx, n.Account, entry.physical)
	if !entry.tracksRevision() {
		revision = ""
	}
	return body, revision, err
}

func (m mountEntry) tracksRevision() bool {
	return m.scope == blob.Memory || m.scope == blob.Index || m.scope == blob.ProjectInstructions ||
		m.scope == blob.HomeGreetings || m.scope == blob.SkillPacks || m.scope == blob.StickerPacks
}

func (m mountEntry) sensitive() bool {
	return m.wiki || m.share != ""
}

func (n Namespace) revision(ctx context.Context, name string) (string, error) {
	entry, err := n.lookup(name)
	if err != nil {
		return "", err
	}
	if entry.share != "" {
		return n.Store.SharedRevision(ctx, n.Account, entry.share, entry.physical)
	}
	if entry.sensitive() {
		_, revision, err := n.readVersion(ctx, name)
		return revision, err
	}
	if !entry.tracksRevision() {
		return "", nil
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
	switch {
	case entry.wiki:
		return n.Wiki.StorageWrite(ctx, n.Account, entry.physical, body, parents, overwrite, revision, OperationID(ctx))
	case entry.share != "":
		return n.Store.SharedWrite(ctx, n.Account, entry.share, entry.physical, body, mode, parents, overwrite, revision)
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
	if entry.scope == blob.ConversationFiles {
		if parents && entry.synthetic {
			if _, err := n.statConversationFile(ctx, entry); !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		return fs.ErrPermission
	}
	if entry.protected {
		if parents && !entry.editable {
			if entry.packRoot || pathIn(entry.virtual, AccountLibraryRoot) {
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
	case entry.wiki:
		return n.Wiki.StorageMkdir(ctx, n.Account, entry.physical, parents)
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
	case entry.wiki:
		return n.Wiki.StorageRemove(ctx, n.Account, entry.physical, recursive)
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
	if source.wiki {
		return n.Wiki.StorageRename(ctx, n.Account, source.physical, destination.physical)
	}
	if source.share != "" {
		return n.Store.SharedRename(ctx, n.Account, source.share, source.physical, destination.physical, overwrite)
	}
	store := n.storage(source)
	if overwrite {
		return store.RenameReplacing(ctx, n.Account, source.physical, destination.physical)
	}
	return store.Rename(ctx, n.Account, source.physical, destination.physical)
}

func allowMove(source, destination mountEntry) error {
	if source.protected || destination.protected || source.scope != destination.scope || source.wiki != destination.wiki ||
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
	case entry.wiki:
		result, err = n.Wiki.StoragePatchMeta(ctx, n.Account, entry.physical, patch, expected)
	case entry.share != "":
		result, err = n.Store.SharedPatchMeta(ctx, n.Account, entry.share, entry.physical, patch, expected)
	default:
		result, err = n.storage(entry).PatchMeta(ctx, n.Account, entry.physical, patch, expected)
	}
	result.Path = entry.virtual
	return result, err
}
