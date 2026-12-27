package cloud

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clara/ent/cloud/migrate"
)

func TestInstallationSnapshot(t *testing.T) {
	source := os.Getenv("CLARA_INSTALLATION_SNAPSHOT")
	if source == "" {
		t.Skip("CLARA_INSTALLATION_SNAPSHOT is not configured")
	}
	info, err := os.Stat(source)
	if err != nil || !info.IsDir() {
		t.Fatalf("snapshot is not a directory: %v", err)
	}
	dst := t.TempDir()
	sourceDB := filepath.Join(source, SQLiteFilename)
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(sourceDB + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected a stopped, checkpointed snapshot: %s %v", suffix, err)
		}
	}
	if err := copySnapshotDatabase(sourceDB, filepath.Join(dst, SQLiteFilename)); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(dst, "blobs"), os.DirFS(filepath.Join(source, "blobs"))); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	cfg := Config{DataRoot: dst}
	layout := make(map[string][]string)
	before := snapshotContents(t, ctx, dst, layout)
	for pass := range 2 {
		store, err := Initialize(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := verifySnapshotBlobs(ctx, dst, store); err != nil {
			store.Close()
			t.Fatal(err)
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
		after := snapshotContents(t, ctx, dst, layout)
		if !maps.Equal(before, after) {
			for name, original := range before {
				if after[name] != original {
					t.Errorf("table %s changed during initialization %d", name, pass+1)
				}
			}
		}
		if pass == 0 {
			// Include the newly populated columns in the restart comparison.
			clear(layout)
			before = snapshotContents(t, ctx, dst, layout)
		}
	}
}

func copySnapshotDatabase(source, target string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(output, input)
	return errors.Join(err, output.Close())
}

type snapshotTable struct {
	rows int64
	sum  [sha256.Size]byte
}

func snapshotContents(t *testing.T, ctx context.Context, root string, layout map[string][]string) map[string]snapshotTable {
	t.Helper()
	_, pool, err := connect(root, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var result string
	if err := pool.QueryRowContext(ctx, "PRAGMA integrity_check(1)").Scan(&result); err != nil || result != "ok" {
		t.Fatalf("SQLite integrity check: %q (%v)", result, err)
	}
	var violations int64
	if err := pool.QueryRowContext(ctx, "SELECT count(*) FROM pragma_foreign_key_check").Scan(&violations); err != nil || violations != 0 {
		t.Fatalf("SQLite foreign key check: %d violations (%v)", violations, err)
	}
	contents := make(map[string]snapshotTable)
	discover := len(layout) == 0
	for _, table := range migrate.Tables {
		if discover {
			rows, err := pool.QueryContext(ctx, "SELECT name FROM pragma_table_info(?) ORDER BY cid", table.Name)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var name string
				if err := rows.Scan(&name); err != nil {
					rows.Close()
					t.Fatal(err)
				}
				layout[table.Name] = append(layout[table.Name], snapshotIdentifier(name))
			}
			if err := errors.Join(rows.Err(), rows.Close()); err != nil {
				t.Fatal(err)
			}
		}
		columns := layout[table.Name]
		if len(columns) == 0 {
			continue
		}
		order := make([]string, 0, len(table.PrimaryKey))
		for _, key := range table.PrimaryKey {
			order = append(order, snapshotIdentifier(key.Name))
		}
		query := "SELECT " + strings.Join(columns, ", ") + " FROM " + snapshotIdentifier(table.Name) + " ORDER BY " + strings.Join(order, ", ")
		rows, err := pool.QueryContext(ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		var data snapshotTable
		hash := sha256.New()
		encoder := json.NewEncoder(hash)
		values := make([]any, len(columns))
		targets := make([]any, len(columns))
		for index := range values {
			targets[index] = &values[index]
		}
		for rows.Next() {
			if err := rows.Scan(targets...); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			if err := encoder.Encode(values); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			data.rows++
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			t.Fatal(err)
		}
		copy(data.sum[:], hash.Sum(nil))
		contents[table.Name] = data
	}
	return contents
}

func snapshotIdentifier(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func verifySnapshotBlobs(ctx context.Context, root string, store *Store) error {
	blobs, err := store.Blob.Query().All(ctx)
	if err != nil {
		return err
	}
	for _, blob := range blobs {
		if len(blob.ID) != 2*sha512.Size || strings.ToLower(blob.ID) != blob.ID {
			return errors.New("unexpected stored blob ID")
		}
		if _, err := hex.DecodeString(blob.ID); err != nil {
			return errors.New("invalid stored blob ID")
		}
		path := filepath.Join(root, "blobs", blob.ID[:2], blob.ID[2:])
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		hash := sha512.New()
		crc := crc32.NewIEEE()
		size, err := io.Copy(io.MultiWriter(hash, crc), file)
		if err := errors.Join(err, file.Close()); err != nil {
			return err
		}
		if size != blob.Size || int64(crc.Sum32()) != blob.Checksum || hex.EncodeToString(hash.Sum(nil)) != blob.ID {
			return errors.New("stored blob failed size or integrity verification")
		}
	}
	return nil
}
