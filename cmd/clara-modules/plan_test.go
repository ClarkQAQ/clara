package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}
func loadSelection(t *testing.T) *selection {
	t.Helper()
	all, err := discover()
	if err != nil {
		t.Fatal(err)
	}
	s, err := resolve(all)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSymmetricComposition(t *testing.T) {
	for _, roots := range [][2]string{{"modules", "custom"}, {"custom", "modules"}, {"custom", "custom"}} {
		t.Run(strings.Join(roots[:], "-"), func(t *testing.T) {
			t.Chdir(t.TempDir())
			host, provider := roots[0]+"/host", roots[1]+"/site"
			fixture(t, host+"/module.json", `{"id":"host","points":{
    "rules.retry":{"go":"cloud","type":"Delay","name":"retry"},
    "files.views":{"web":"web","name":"views","many":true,"lazy":true}},
    "provides":[{"point":"rules.retry","from":"cloud","symbol":"fallback"}]}`)
			fixture(t, host+"/cloud/host.go", "package host\ntype Delay func() int\nfunc fallback() int{return 30}\n")
			fixture(t, provider+"/module.json", `{"id":"site","requires":["host"],"provides":[
    {"point":"rules.retry","from":"cloud","symbol":"Delay","replace":true},
    {"point":"files.views","key":"record","from":"web/view","symbol":"Page"}],
    "routes":{"pages":{"record":"/record"}}}`)
			fixture(t, provider+"/cloud/rule.go", "package site\nfunc Delay() int{return 300}\n")
			fixture(t, provider+"/web/view.ts", "export const Page = () => null\n")
			s := loadSelection(t)
			if s.Routes["pages"]["record"] != "/record" {
				t.Fatal("lost route")
			}
			if err := s.bindings(); err != nil {
				t.Fatal(err)
			}
			file := host + "/cloud/zz_modules.gen.go"
			source := read(t, file)
			if !strings.Contains(source, "clara/internal/selected/site/cloud") || !strings.Contains(read(t, "internal/selected/site/cloud/zz_modules.gen.go"), provider+"/cloud") || strings.Contains(source, "fallback") || !strings.Contains(read(t, host+"/web/modules.gen.ts"), "site/web/view") {
				t.Fatal("wrong source selected")
			}
			if err := s.bindings(); err != nil || read(t, file) != source {
				t.Fatalf("unstable assembly: %v", err)
			}
			if err := os.Remove(provider + "/module.json"); err != nil {
				t.Fatal(err)
			}
			if err := loadSelection(t).bindings(); err != nil || !strings.Contains(read(t, file), "= fallback") {
				t.Fatalf("default not restored: %v", err)
			}
		})
	}
}

func TestConflicts(t *testing.T) {
	for _, tc := range []struct {
		kind string
		a, b module
	}{
		{"page/home", module{Provides: []binding{{Point: "page", Key: "home", From: "web", Symbol: "Home"}}}, module{Provides: []binding{{Point: "page", Key: "home", From: "web", Symbol: "Custom"}}}},
		{"retry", module{Provides: []binding{{Point: "retry", From: "cloud", Symbol: "Delay", Replace: true}}}, module{Provides: []binding{{Point: "retry", From: "cloud", Symbol: "Other", Replace: true}}}},
		{"retry", module{Points: map[string]point{"retry": {Go: "cloud", Type: "Delay", Name: "a"}}}, module{}},
		{"/record", module{Routes: map[string]map[string]string{"pages": {"a": "/record"}}}, module{Routes: map[string]map[string]string{"pages": {"b": "/record"}}}},
		{"agent.tools/x", module{Tools: []string{"x"}}, module{Tools: []string{"x"}}},
		{"shared", module{Dependencies: map[string]string{"shared": "1"}}, module{Dependencies: map[string]string{"shared": "2"}}},
	} {
		host := &module{ID: "host", Dir: "modules/host", Points: map[string]point{"page": {Web: "web", Name: "pages", Many: true}, "retry": {Go: "cloud", Name: "retry", Type: "Delay"}}}
		tc.a.ID, tc.a.Dir, tc.b.ID, tc.b.Dir = "a", "modules/a", "b", "custom/b"
		_, err := resolve([]*module{host, &tc.a, &tc.b, {ID: "agent", Dir: "modules/agent"}})
		other := "custom/b"
		if len(tc.a.Points) > 0 {
			other = host.Dir
		}
		if err == nil || !strings.Contains(err.Error(), tc.kind) || !strings.Contains(err.Error(), tc.a.Dir) || !strings.Contains(err.Error(), other) {
			t.Errorf("missing conflict details at %s: %v", tc.kind, err)
		}
	}
}

func TestDependencyClosureAndReplacement(t *testing.T) {
	s, err := resolve([]*module{
		{ID: "base", Dir: "modules/base", Dependencies: map[string]string{"removed": "1"}},
		{ID: "base", Dir: "custom/site", Replaces: "modules/base", Dependencies: map[string]string{"used": "1"}, Provides: []binding{{Point: "extra", When: []string{"third"}}}},
		{ID: "second", Dir: "custom/second", Requires: []string{"third", "base"}},
		{ID: "third", Dir: "modules/third", Requires: []string{"second", "missing"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	s.report(&b)
	for _, want := range []string{"second -> third -> missing", "modules/base: replaced by custom/site", "custom/site#extra"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %s in %s", want, b.String())
		}
	}
	deps, _ := s.packages(false)
	if len(s.Active) != 1 || s.Active["base"].Dir != "custom/site" || len(deps) != 1 || deps["used"] != "1" {
		t.Fatal("inactive source leaked")
	}
}

func TestSchemaOwnershipAndRemoval(t *testing.T) {
	t.Chdir(t.TempDir())
	fixture(t, "modules/account/module.json", `{"id":"account","schemaExtensions":{"cloud.Account":["edges"]}}`)
	fixture(t, "modules/account/schema/cloud/account.go", "package schema\ntype Account struct{ent.Schema}")
	fixture(t, "custom/notes/module.json", `{"id":"notes","requires":["account"]}`)
	fixture(t, "custom/notes/schema/cloud/note.go", "package schema\ntype Note struct{ent.Schema}\nfunc ExtendAccount() []ent.Edge{return nil}")
	const path = "ent/cloud/schema/zz_modules.gen.go"
	fixture(t, path, "<<<<<<< HEAD\nold generation\n=======\nupstream generation\n>>>>>>> upstream\n")
	for _, active := range []bool{true, false, true} {
		if !active {
			if err := os.Rename("custom/notes", "notes"); err != nil {
				t.Fatal(err)
			}
		} else if _, err := os.Stat("notes"); err == nil {
			if err := os.Rename("notes", "custom/notes"); err != nil {
				t.Fatal(err)
			}
		}
		s := loadSelection(t)
		if err := s.schema("cloud"); err != nil {
			t.Fatal(err)
		}
		output := read(t, path)
		if !strings.Contains(output, "type Account struct") || strings.Contains(output, "type Note struct") != active || strings.Contains(output, ".ExtendAccount()") != active || strings.Contains(output, "<<<<<<<") {
			t.Fatal(output)
		}
	}
}
