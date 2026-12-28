package main

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestExplorerConsole(t *testing.T) {
	if !privateConsole(0, 0, 0, 0) || !privateConsole(1, 0, 0, 0) {
		t.Fatal("detached or private launch rejected")
	}
	if privateConsole(2, 0, 0, 0) {
		t.Fatal("shared console accepted")
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	file, err := os.Create(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	for _, count := range []uintptr{0, 1} {
		if privateConsole(count, windows.Handle(reader.Fd()), 0, 0) ||
			privateConsole(count, 0, windows.Handle(writer.Fd()), 0) ||
			privateConsole(count, 0, 0, windows.Handle(file.Fd())) {
			t.Fatalf("redirected launch accepted with %d console processes", count)
		}
	}
}
