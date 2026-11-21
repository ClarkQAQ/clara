package blob

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"clara-cloud/ent"
	"clara-cloud/ent/conversation"
	"clara-cloud/ent/file"
	"clara-cloud/ent/message"
	"clara-cloud/ent/sidebargroup"
	"clara-cloud/ent/submission"
	"clara-cloud/ent/trashfile"
	"clara-cloud/ent/trashitem"
)

const legacyProjectsRoot = "/.agents/projects"

// MigrateProjectFolders moves legacy project workspaces into the ordinary file
// tree after conversation outputs have been moved to their own storage.
func (s *Store) MigrateProjectFolders(ctx context.Context) error {
	groups, err := s.db.SidebarGroup.Query().Where(sidebargroup.WorkspaceAccessEQ(false), sidebargroup.WorkspaceFolderIDEQ(0)).All(ctx)
	if err != nil {
		return err
	}
	var accounts []string
	if err := s.db.File.Query().Where(file.KindEQ(string(Space)), filePath(legacyProjectsRoot)).
		Select(file.FieldAccountID).Scan(ctx, &accounts); err != nil {
		return err
	}
	for _, group := range groups {
		accounts = append(accounts, group.AccountID)
	}
	slices.Sort(accounts)
	for _, account := range slices.Compact(accounts) {
		if err := s.writeAccount(ctx, account, false, func(tx *ent.Tx) error {
			return s.migrateAccountProjectFolders(ctx, tx, account)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) migrateAccountProjectFolders(ctx context.Context, tx *ent.Tx, account string) error {
	client := tx.Client()
	root, err := s.findFile(ctx, client, account, legacyProjectsRoot)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if root.id != 0 && !root.Mode.IsDir() {
		destination, err := s.freeMigratedProjectPath(ctx, client, account, "旧项目资料")
		if err != nil {
			return err
		}
		if err := s.renameTree(ctx, tx, account, legacyProjectsRoot, destination); err != nil {
			return err
		}
	}
	groups, err := client.SidebarGroup.Query().Where(sidebargroup.AccountIDEQ(account)).All(ctx)
	if err != nil {
		return err
	}
	byPath := make(map[string]*ent.SidebarGroup, len(groups))
	roots := make(map[string]bool)
	for _, group := range groups {
		name := path.Join(legacyProjectsRoot, group.ID)
		byPath[name] = group
		if !group.WorkspaceAccess && group.WorkspaceFolderID == 0 {
			roots[name] = true
		}
	}
	legacy, err := s.listFiles(ctx, client, account, s.children(legacyProjectsRoot+"/"), 0)
	if err != nil {
		return err
	}
	for _, entry := range legacy {
		roots[entry.Path] = true
	}
	paths := make(map[string]string, len(roots))
	for _, previous := range slices.Sorted(maps.Keys(roots)) {
		project := byPath[previous]
		label := path.Base(previous)
		if project != nil {
			label = strings.NewReplacer("/", "-", "\\", "-", "\x00", "-").Replace(project.Title) + "-" + label
		}
		destination, err := s.freeMigratedProjectPath(ctx, client, account, "项目-"+label)
		if err != nil {
			return err
		}
		entry, err := s.findFile(ctx, client, account, previous)
		switch {
		case err == nil:
			err = s.renameTree(ctx, tx, account, previous, destination)
			if errors.Is(err, fs.ErrInvalid) && project != nil {
				// The descriptive name may be longer than the old root.
				destination, err = s.freeMigratedProjectPath(ctx, client, account, "项目-"+path.Base(previous))
				if err == nil {
					err = s.renameTree(ctx, tx, account, previous, destination)
				}
			}
			if err != nil {
				return err
			}
		case errors.Is(err, fs.ErrNotExist):
			if err := s.createDirectory(ctx, tx, account, destination, 0755); err != nil {
				return err
			}
		default:
			return err
		}
		if project != nil && !project.WorkspaceAccess && project.WorkspaceFolderID == 0 {
			if entry.id == 0 {
				entry, err = s.findFile(ctx, client, account, destination)
				if err != nil {
					return err
				}
			}
			if entry.Mode.IsDir() {
				if err := tx.SidebarGroup.UpdateOneID(project.ID).SetWorkspaceFolderID(entry.id).Exec(ctx); err != nil {
					return err
				}
			}
		}
		paths[previous] = destination
	}
	if err := migrateProjectReferences(ctx, tx, account, paths); err != nil {
		return err
	}
	return s.deleteTree(ctx, tx, account, legacyProjectsRoot)
}

func (s *Store) freeMigratedProjectPath(ctx context.Context, client *ent.Client, account, label string) (string, error) {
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

func migrateProjectReferences(ctx context.Context, tx *ent.Tx, account string, roots map[string]string) error {
	if len(roots) == 0 {
		return nil
	}
	owner := conversation.AccountIDEQ(account)
	const size = 200
	for cursor := int64(0); ; {
		rows, err := tx.Message.Query().Where(message.IDGT(cursor), message.HasConversationWith(owner)).
			Select(message.FieldID, message.FieldRole, message.FieldBody, message.FieldAttachments).
			Order(ent.Asc(message.FieldID)).Limit(size).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			update := tx.Message.UpdateOneID(row.ID)
			var changed bool
			if raw, updated := migrateProjectAttachmentList(row.Attachments, roots); updated {
				update.SetAttachments(raw)
				changed = true
			}
			if row.Role == "attachment" {
				if raw, updated := migrateProjectAttachment(json.RawMessage(row.Body), roots); updated {
					update.SetBody(string(raw))
					changed = true
				}
			}
			if changed {
				if err := update.Exec(ctx); err != nil {
					return err
				}
			}
			cursor = row.ID
		}
		if len(rows) < size {
			break
		}
	}
	for cursor := ""; ; {
		rows, err := tx.Submission.Query().Where(submission.KeyGT(cursor), submission.HasConversationWith(owner)).
			Select(submission.FieldKey, submission.FieldAttachments).Order(ent.Asc(submission.FieldKey)).Limit(size).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if raw, changed := migrateProjectAttachmentList(row.Attachments, roots); changed {
				if err := tx.Submission.Update().Where(submission.KeyEQ(row.Key)).SetAttachments(raw).Exec(ctx); err != nil {
					return err
				}
			}
			cursor = row.Key
		}
		if len(rows) < size {
			break
		}
	}
	trash, err := tx.TrashItem.Query().Where(trashitem.AccountIDEQ(account), trashitem.KindEQ(string(Space)),
		trashitem.PathHasPrefix(legacyProjectsRoot+"/")).WithTrashFiles().All(ctx)
	if err != nil {
		return err
	}
	for _, item := range trash {
		if replacement := movedProjectPath(item.Path, roots); replacement != item.Path {
			if err := tx.TrashItem.UpdateOneID(item.ID).SetPath(replacement).Exec(ctx); err != nil {
				return err
			}
		}
		for _, entry := range item.Edges.TrashFiles {
			if replacement := movedProjectPath(string(entry.Path), roots); replacement != string(entry.Path) {
				if err := tx.TrashFile.Update().Where(trashfile.IDEQ(entry.ID)).SetPath([]byte(replacement)).Exec(ctx); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func movedProjectPath(previous string, roots map[string]string) string {
	if tail, ok := strings.CutPrefix(previous, legacyProjectsRoot+"/"); ok {
		project, rest, nested := strings.Cut(tail, "/")
		if destination, ok := roots[legacyProjectsRoot+"/"+project]; ok {
			if nested {
				return destination + "/" + rest
			}
			return destination
		}
	}
	return previous
}

func migrateProjectAttachment(raw json.RawMessage, roots map[string]string) (json.RawMessage, bool) {
	var item map[string]json.RawMessage
	if json.Unmarshal(raw, &item) != nil {
		return raw, false
	}
	var previous string
	if json.Unmarshal(item["path"], &previous) != nil {
		return raw, false
	}
	replacement := movedProjectPath(previous, roots)
	if replacement == previous {
		return raw, false
	}
	item["path"], _ = json.Marshal(replacement)
	result, _ := json.Marshal(item)
	return result, true
}

func migrateProjectAttachmentList(raw json.RawMessage, roots map[string]string) (json.RawMessage, bool) {
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return raw, false
	}
	changed := false
	for i, item := range items {
		if updated, ok := migrateProjectAttachment(item, roots); ok {
			items[i] = updated
			changed = true
		}
	}
	if !changed {
		return raw, false
	}
	result, _ := json.Marshal(items)
	return result, true
}
