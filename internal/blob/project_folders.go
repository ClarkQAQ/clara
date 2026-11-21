package blob

import (
	"context"
	"errors"
	"io/fs"
	"slices"

	"clara-cloud/ent"
	"clara-cloud/ent/contextoperation"
	"clara-cloud/ent/conversation"
	"clara-cloud/ent/file"
	"clara-cloud/ent/run"
	"clara-cloud/ent/sidebargroup"
)

var (
	ErrProjectFolderRequired = errors.New("请在项目设置中选择工作文件夹")
	ErrProjectFolderInUse    = errors.New("项目对话正在使用此文件夹，请等相关任务结束后重试")
)

func ParseProjectFolderID(raw string) (int64, error) {
	id, err := storageID(raw)
	if err != nil {
		return 0, ErrProjectFolderRequired
	}
	return id, nil
}

func ProjectFolder(ctx context.Context, client *ent.Client, account string, id int64) (string, error) {
	if id == 0 {
		return "", ErrProjectFolderRequired
	}
	node, err := client.File.Query().Where(file.IDEQ(id), file.AccountIDEQ(account), file.KindEQ(string(Space))).Only(ctx)
	if ent.IsNotFound(err) {
		return "", ErrProjectFolderRequired
	}
	if err != nil {
		return "", err
	}
	name := string(node.Path)
	if !fs.FileMode(node.Mode).IsDir() || name == "/" || underPath(name, "/.agents") {
		return "", ErrProjectFolderRequired
	}
	return name, nil
}

func (s *ScopedStore) checkProjectFolders(ctx context.Context, tx *ent.Tx, owner, root string) error {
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
	s.db.NotifyAccountActivityAfterCommit(tx, owner)
	return nil
}
