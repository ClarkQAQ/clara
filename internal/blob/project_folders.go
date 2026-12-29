package blob

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"unicode"

	ent "clara/ent/cloud"
	"clara/ent/cloud/contextoperation"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/file"
	"clara/ent/cloud/run"
	"clara/ent/cloud/sidebargroup"
	"clara/internal/apperror"
)

var (
	ErrProjectFolderRequired = apperror.New("project_folder_required", "Select a working folder in project settings")
	ErrProjectFolderInUse    = apperror.New("project_folder_in_use", "Active project chats are using this folder. Wait for them to finish and try again.")
)

func ParseProjectFolderID(ctx context.Context, client *ent.Client, raw string) (int64, error) {
	id, err := ResolveFileID(ctx, client, raw)
	if errors.Is(err, fs.ErrInvalid) || errors.Is(err, fs.ErrNotExist) {
		return 0, ErrProjectFolderRequired
	}
	return id, err
}

func ProjectFolder(ctx context.Context, client *ent.Client, account string, id int64) (string, error) {
	if id == 0 {
		return "", ErrProjectFolderRequired
	}
	node, err := client.File.Query().Where(file.IDEQ(id), file.AccountIDEQ(account), file.NamespaceEQ(string(Space))).Only(ctx)
	if ent.IsNotFound(err) {
		return "", ErrProjectFolderRequired
	}
	if err != nil {
		return "", err
	}
	name := string(node.Path)
	if !fs.FileMode(node.Mode).IsDir() || name == "/" {
		return "", ErrProjectFolderRequired
	}
	return name, nil
}

// CreateProjectFolder creates a workspace directory in the caller's account-locked transaction.
func (s *Store) CreateProjectFolder(ctx context.Context, tx *ent.Tx, account, title string) (int64, error) {
	label := strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || unicode.IsControl(r) {
			return '-'
		}
		return r
	}, title)
	label = strings.TrimSpace(label)
	switch label {
	case "", ".", "..":
		label = "Project"
	}
	client := tx.Client()
	name, err := s.freeProjectPath(ctx, client, account, label)
	if err != nil {
		return 0, err
	}
	if err := s.createDirectory(ctx, tx, account, name, 0755); err != nil {
		return 0, err
	}
	return s.nodes(client, account).Where(filePath(name)).OnlyID(ctx)
}

func (s *Store) freeProjectPath(ctx context.Context, client *ent.Client, account, label string) (string, error) {
	for number := 1; ; number++ {
		name := "/" + label
		if number > 1 {
			name = fmt.Sprintf("%s-%d", name, number)
		}
		err := s.checkMissing(ctx, client, account, name)
		if !errors.Is(err, fs.ErrExist) {
			return name, err
		}
	}
}

func (s *ScopedStore) checkProjectFolders(ctx context.Context, tx *ent.Tx, owner, root string) error {
	return s.validateProjectFolders(ctx, tx, owner, root, true)
}

func (s *ScopedStore) validateProjectFolders(ctx context.Context, tx *ent.Tx, owner, root string, notify bool) error {
	if s.kind != Space {
		return nil
	}
	client := tx.Client()
	groups, err := client.SidebarGroup.Query().Where(sidebargroup.AccountIDEQ(owner), sidebargroup.WorkspaceFolderIDGT(0)).
		Select(sidebargroup.FieldID, sidebargroup.FieldWorkspaceFolderID).All(ctx)
	if err != nil || len(groups) == 0 {
		return err
	}
	ids := make([]int64, 0, len(groups))
	for _, group := range groups {
		ids = append(ids, group.WorkspaceFolderID)
	}
	nodes := make(map[int64]bool, len(groups))
	for batch := range slices.Chunk(ids, fileBatchSize) {
		bound, err := s.nodes(client, owner).Where(file.IDIn(batch...), pathTree(root)).IDs(ctx)
		if err != nil {
			return err
		}
		for _, id := range bound {
			nodes[id] = true
		}
	}
	if len(nodes) == 0 {
		return nil
	}
	affected := make([]string, 0, len(groups))
	for _, group := range groups {
		if nodes[group.WorkspaceFolderID] {
			affected = append(affected, group.ID)
		}
	}
	for batch := range slices.Chunk(affected, fileBatchSize) {
		active, err := tx.Conversation.Query().Where(conversation.AccountIDEQ(owner), conversation.GroupIDIn(batch...), conversation.Or(
			conversation.HasRunsWith(run.StateIn(run.StateQueued, run.StateRunning)),
			conversation.HasContextOperationsWith(contextoperation.StateEQ(contextoperation.StateRunning)),
		)).Exist(ctx)
		if err != nil {
			return err
		}
		if active {
			return ErrProjectFolderInUse
		}
	}
	if notify {
		s.db.NotifyAccountActivityAfterCommit(tx, owner)
	}
	return nil
}
