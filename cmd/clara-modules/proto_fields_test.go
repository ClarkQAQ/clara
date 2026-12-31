package main

import (
	"strings"
	"testing"
)

func TestExtendSharedMessage(t *testing.T) {
	t.Chdir(t.TempDir())
	fixture(t, "modules/base/module.json", `{"id":"base"}`)
	const path = "modules/base/proto/demo/v1/items.proto"
	const initial = "syntax = \"proto3\";\npackage demo.v1;\nmessage Item {\n  string id = 1;\n  // clara:fields\n}\n"
	fixture(t, path, initial)
	fixture(t, "custom/site/module.json", `{"id":"site","requires":["base"],"protoFields":{"demo.v1.Item":[{"name":"site_id","number":2,"type":"string"}]}}`)
	s := loadSelection(t)
	for _, test := range []struct {
		extra string
		fail  bool
	}{{"string label = 3;", false}, {"string label = 2;", true}, {"string site_id = 5;", true}} {
		fixture(t, path, strings.Replace(initial, "// clara:fields", test.extra+"\n  // clara:fields", 1))
		_, files, err := s.protoInputs()
		if test.fail {
			if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "custom/site") {
				t.Fatalf("unexpected conflict: %v", err)
			}
		} else if out := string(files["demo/v1/items.proto"]); err != nil || !strings.Contains(out, test.extra) || !strings.Contains(out, "string site_id = 2;") {
			t.Fatalf("%v %s", err, out)
		}
	}
	fixture(t, path, strings.Replace(initial, "  // clara:fields\n", "", 1))
	if _, _, err := s.protoInputs(); err == nil {
		t.Fatal("injection into closed message")
	}
	delete(s.Active, "site")
	fixture(t, path, initial)
	_, files, err := s.protoInputs()
	if err != nil || string(files["demo/v1/items.proto"]) != strings.Replace(initial, "  // clara:fields\n", "", 1) {
		t.Fatalf("failed removal: %v", err)
	}
}

func TestSchemaExtensionsAreOptIn(t *testing.T) {
	t.Chdir(t.TempDir())
	fixture(t, "modules/base/module.json", `{"id":"base","schemaExtensions":{"cloud.Note":["fields","indexes"]}}`)
	fixture(t, "modules/base/schema/cloud/note.go", "package schema\ntype Note struct{ent.Schema}\n")
	fixture(t, "custom/site/module.json", `{"id":"site","requires":["base"]}`)
	const extension = "custom/site/schema/cloud/note.go"
	fixture(t, extension, "package schema\nfunc ExtendNoteFields() []ent.Field{return nil}\nfunc ExtendNoteIndexes() []ent.Index{return nil}")
	s := loadSelection(t)
	source, err := s.schemaSource("cloud")
	if err != nil || !strings.Contains(source, ".ExtendNoteFields()") || !strings.Contains(source, ".ExtendNoteIndexes()") {
		t.Fatalf("%v %s", err, source)
	}
	fixture(t, extension, "package schema\nfunc ExtendNote() []ent.Edge{return nil}")
	if _, err := s.schemaSource("cloud"); err == nil || !strings.Contains(err.Error(), "modules/base") || !strings.Contains(err.Error(), extension) {
		t.Fatal(err)
	}
	delete(s.Active, "site")
	if source, err := s.schemaSource("cloud"); err != nil || strings.Contains(source, "ExtendNote") {
		t.Fatal(err, source)
	}
}
