package agentfs

import (
	"bytes"
	"fmt"
	"io"
	"testing"

	"clara/pkg/model"
)

func BenchmarkWorkspace(b *testing.B) {
	ctx := b.Context()
	const size = 64<<20 + 1
	store, _, _ := workspaceStoreLimit(b, size)
	files := Files{Store: store, Account: "one", Cwd: DefaultCwd}
	const tail = 4096
	data := bytes.Repeat([]byte{5}, size)
	data[size-1] = 7
	if err := store.Write(ctx, "one", "/source.bin", data, 0644, false, false); err != nil {
		b.Fatal(err)
	}
	b.Run("Tail4KiB", func(b *testing.B) {
		b.SetBytes(tail)
		for b.Loop() {
			got, err := files.ReadAt(ctx, "/mnt/source.bin", size-tail, tail)
			if err != nil || !bytes.Equal(got, data[size-tail:]) {
				b.Fatalf("read %d bytes: %v", len(got), err)
			}
		}
	})
	b.Run("Open", func(b *testing.B) {
		b.SetBytes(size)
		for b.Loop() {
			reader, err := files.Open(ctx, "/mnt/source.bin")
			if err != nil {
				b.Fatal(err)
			}
			n, err := io.Copy(io.Discard, reader)
			if closeErr := reader.Close(); err != nil || closeErr != nil || n != size {
				b.Fatalf("read %d: %v, %v", n, err, closeErr)
			}
		}
	})
	var i int
	b.Run("Copy", func(b *testing.B) {
		item := files.Tools().Copy()
		b.SetBytes(size)
		for b.Loop() {
			i++
			reply, err := item.Run(ctx, model.ToolCall{Input: fmt.Sprintf(`{"from":"source.bin","to":"copy-%d.bin"}`, i)})
			if err != nil || reply.IsError {
				b.Fatalf("copy: %s %v", reply.Content, err)
			}
		}
	})
}
