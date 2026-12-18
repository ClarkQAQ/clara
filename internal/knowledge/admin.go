package knowledge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"fmt"
	"path"
	"slices"
	"time"

	"clara/internal/blob"
	"clara/internal/db/ent"
)

// ResetSpaceDocument preserves the original front matter, including custom
// fields. An already empty home page still needs a different backing object.
func (s *Service) ResetSpaceDocument(ctx context.Context, tx *ent.Tx, writer *blob.KnowledgeWriter, spaceID string, selected []string) error {
	name := spaceDocumentPath(spaceID)
	raw, err := writer.Read(name)
	if err != nil {
		return err
	}
	doc, err := parseOKF(raw, spaceDocumentType)
	if err != nil {
		return err
	}
	raw = raw[:len(raw)-len(doc.body)]
	for {
		_, modern := slices.BinarySearch(selected, fmt.Sprintf("%x", sha512.Sum512(raw)))
		_, legacy := slices.BinarySearch(selected, fmt.Sprintf("%x", sha256.Sum256(raw)))
		if !modern && !legacy {
			break
		}
		// Switch between equivalent YAML terminators when a digest is selected.
		header := bytes.TrimRight(raw, "\r\n")
		end := len(header) - 3
		if header[end] == '-' {
			copy(header[end:], "...")
		} else {
			raw = append(header[:end], '\n', '-', '-', '-', '\n')
		}
	}
	if err := writer.Replace(name, raw); err != nil {
		return err
	}
	if err := tx.WikiSpace.UpdateOneID(spaceID).AddMetadataRevision(1).SetUpdatedAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
		return err
	}
	return s.Blobs.RefreshKnowledgeNode(ctx, tx, path.Dir(name))
}
