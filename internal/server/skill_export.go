package server

import (
	"archive/zip"
	"context"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"

	"clara/internal/blob"
)

type archiveLimit struct {
	file      *os.File
	remaining int64
}

func (l *archiveLimit) Write(body []byte) (int, error) {
	if int64(len(body)) > l.remaining {
		return 0, blob.ErrTreeLimit
	}
	n, err := l.file.Write(body)
	l.remaining -= int64(n)
	return n, err
}

func skillExportRoots(ids []string) ([]string, string, error) {
	if len(ids) == 0 || len(ids) > blob.MaxTreeEntries {
		return nil, "", fs.ErrInvalid
	}
	roots := make([]string, 0, len(ids))
	for _, id := range ids {
		if !skillID(id) {
			return nil, "", fs.ErrInvalid
		}
		roots = append(roots, "/"+id)
	}
	slices.Sort(roots)
	roots = slices.Compact(roots)
	name := "skills.zip"
	if len(roots) == 1 {
		name = strings.TrimPrefix(roots[0], "/") + ".zip"
	}
	return roots, name, nil
}

func (s *Server) buildLibraryArchive(ctx context.Context, walk func(func(string, blob.Entry, io.Reader) error) error) (*os.File, error) {
	file, err := os.CreateTemp(s.Auth.Config.DataRoot, ".clara-export-*.zip")
	if err != nil {
		return nil, err
	}
	output := &archiveLimit{file: file, remaining: blob.MaxTreeBytes}
	archive := zip.NewWriter(output)
	err = walk(func(root string, entry blob.Entry, body io.Reader) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := strings.TrimPrefix(root, "/")
		if entry.Path != "/" {
			if name == "" {
				name = strings.TrimPrefix(entry.Path, "/")
			} else {
				name += entry.Path
			}
		}
		if name == "" {
			return nil
		}
		header := zip.FileHeader{Name: name, Method: zip.Deflate}
		if entry.Mode.IsDir() {
			header.Name += "/"
			header.Method = zip.Store
		}
		header.SetMode(entry.Mode)
		writer, err := archive.CreateHeader(&header)
		if err != nil || body == nil {
			return err
		}
		_, err = io.Copy(writer, body)
		return err
	})
	if err == nil {
		err = archive.Close()
	}
	if err == nil {
		_, err = file.Seek(0, io.SeekStart)
	}
	if err != nil {
		removeLibraryArchive(file)
		return nil, err
	}
	return file, nil
}

func removeLibraryArchive(file *os.File) {
	_ = file.Close()
	_ = os.Remove(file.Name())
}
