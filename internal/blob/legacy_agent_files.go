package blob

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/trashfile"
	"clara/internal/db/ent/trashitem"
)

const legacyAgentRoot = "/.agents"

func legacyOutputRoot(name string) string {
	const outputs = legacyAgentRoot + "/outputs"
	if name == outputs || strings.HasPrefix(name, outputs+"/") {
		return outputs
	}
	if tail, ok := strings.CutPrefix(name, legacyAgentRoot+"/projects/"); ok {
		project, rest, nested := strings.Cut(tail, "/")
		if nested && (rest == strings.TrimPrefix(outputs, "/") || strings.HasPrefix(rest, strings.TrimPrefix(outputs, "/")+"/")) {
			return legacyAgentRoot + "/projects/" + project + outputs
		}
	}
	return ""
}

func (s *Store) LegacyConversationOutputs(ctx context.Context, tx *ent.Tx, account string) ([]Entry, error) {
	var outputs []Entry
	query := s.nodes(tx.Client(), account).Where(pathTree(legacyAgentRoot), file.DigestNotNil()).Order(ent.Asc(file.FieldID)).Limit(200)
	var after int64
	for {
		rows, err := query.Clone().Where(file.IDGT(after)).All(ctx)
		if err != nil || len(rows) == 0 {
			return outputs, err
		}
		for _, row := range rows {
			if legacyOutputRoot(string(row.Path)) != "" {
				outputs = append(outputs, nodeEntry(row).Entry)
			}
			after = row.ID
		}
	}
}

func (s *Store) RetireLegacyConversationOutputs(ctx context.Context, tx *ent.Tx, account string, outputs []Entry) error {
	roots := make(map[string]bool)
	var removed []fileEntry
	for _, output := range outputs {
		root := legacyOutputRoot(output.Path)
		if root == "" {
			continue
		}
		roots[root] = true
		entry, err := s.findFile(ctx, tx.Client(), account, output.Path)
		if err != nil {
			return err
		}
		if err := s.deleteTree(ctx, tx, account, output.Path); err != nil {
			return err
		}
		removed = append(removed, entry)
	}
	for root := range roots {
		parent := path.Dir(root)
		if parent != legacyAgentRoot {
			root = parent
		}
		files, err := s.nodes(tx.Client(), account).Where(pathTree(root), file.DigestNotNil()).Exist(ctx)
		if err != nil {
			return err
		}
		if !files {
			if err := s.deleteTree(ctx, tx, account, root); err != nil {
				return err
			}
		}
	}
	return s.releaseBlobs(ctx, tx, fileDigests(removed), time.Now().UnixMilli())
}

func (s *Store) archiveLegacyTrash(ctx context.Context, tx *ent.Tx, account, destination string) error {
	items, err := tx.TrashItem.Query().Where(trashitem.AccountIDEQ(account), trashitem.KindEQ(string(Space)),
		trashitem.Or(trashitem.PathEQ(legacyAgentRoot), trashitem.PathHasPrefix(legacyAgentRoot+"/"))).WithTrashFiles().All(ctx)
	if err != nil {
		return err
	}
	for _, item := range items {
		newRoot := destination + strings.TrimPrefix(item.Path, legacyAgentRoot)
		if err := tx.TrashItem.UpdateOneID(item.ID).SetPath(newRoot).Exec(ctx); err != nil {
			return err
		}
		for _, node := range item.Edges.TrashFiles {
			suffix, ok := strings.CutPrefix(string(node.Path), legacyAgentRoot)
			if ok {
				if err := tx.TrashFile.Update().Where(trashfile.IDEQ(node.ID)).SetPath([]byte(destination + suffix)).Exec(ctx); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// ArchiveLegacyAgentTree preserves any files that could not be attributed to a
// managed output or a project before retiring the old root.
func (s *Store) ArchiveLegacyAgentTree(ctx context.Context, account string) error {
	return s.writeAccount(ctx, account, false, func(tx *ent.Tx) error {
		nodes := s.nodes(tx.Client(), account).Where(pathTree(legacyAgentRoot))
		files, err := nodes.Clone().Where(file.DigestNotNil()).Exist(ctx)
		if err != nil {
			return err
		}
		for index := 1; ; index++ {
			destination := "/Legacy Agent Files"
			if index > 1 {
				destination = fmt.Sprintf("%s %d", destination, index)
			}
			err := s.checkMissing(ctx, tx.Client(), account, destination)
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			if err != nil {
				return err
			}
			if err := s.archiveLegacyTrash(ctx, tx, account, destination); err != nil {
				return err
			}
			if !files {
				return s.deleteTree(ctx, tx, account, legacyAgentRoot)
			}
			return s.renameTree(ctx, tx, account, legacyAgentRoot, destination)
		}
	})
}
