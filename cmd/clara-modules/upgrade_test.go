package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestTakeoverReplacesBusinessSourcesAndRestoresUpstream(t *testing.T) {
	t.Chdir(t.TempDir())
	fixture(t, "modules/cloud/module.json", `{"id":"cloud","points":{"api":{"go":"rpc","name":"open","type":"Factory"},"pages":{"web":"web","name":"pages","many":true}}}`)
	fixture(t, "modules/cloud/rpc/server.go", "package rpc\ntype Factory func() string")
	fixture(t, "web/package.base.json", `{"scripts":{},"dependencies":{"shared":"1"},"overrides":{}}`)
	fixture(t, "web/package.json", "<<<<<<< downstream\n=======\n>>>>>>> upstream\n")
	fixture(t, "modules/calendar/module.json", `{"id":"calendar","dependencies":{"old-ui":"1"},"provides":[{"point":"api","from":"cloud","symbol":"Open"},{"point":"pages","from":"web/page","key":"calendar","symbol":"Calendar"}]}`)
	fixture(t, "custom/site/module.json", `{"id":"calendar","replaces":"modules/calendar","dependencies":{"local-ui":"2"},"provides":[{"point":"api","from":"cloud","symbol":"Open"},{"point":"pages","from":"web/page","key":"calendar","symbol":"Calendar"}]}`)
	for _, dir := range []string{"custom/site", "modules/calendar"} {
		fixture(t, dir+"/cloud/open.go", "package calendar\nfunc Open() string {return \"open\"}\n")
	}
	fixture(t, "modules/calendar/cloud/zz_modules.gen.go", header+"package calendar\n")
	fixture(t, "modules/cloud/old/zz_modules.gen.go", header+"package old\n")
	fixture(t, "modules/cloud/old/modules.gen.ts", header+"export const old = true\n")
	fixture(t, "custom/site/web/modules.gen.ts", "export const handwritten = true\n")
	for _, downstream := range []bool{true, false} {
		chosen, omitted, used, unused := "custom/site", "modules/calendar", "local-ui", "old-ui"
		if !downstream {
			if err := os.Rename("custom/site", "removed"); err != nil {
				t.Fatal(err)
			}
			chosen, omitted, used, unused = omitted, chosen, unused, used
		}
		s := loadSelection(t)
		if err := s.bindings(); err != nil {
			t.Fatal(err)
		}
		if downstream && read(t, "modules/calendar/cloud/zz_modules.gen.go") != header+"package calendar\n" {
			t.Fatal("changed original module")
		}
		if changed, err := s.webPackages(); err != nil || !changed {
			t.Fatalf("web dependencies: %v %v", changed, err)
		}
		if changed, err := s.webPackages(); err != nil || changed {
			t.Fatalf("unstable dependencies: %v %v", changed, err)
		}
		if err := s.web(); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(read(t, "modules/cloud/web/modules.gen.ts"), "@clara/calendar/web/page") {
			t.Fatal("page import must follow module selection")
		}
		for _, file := range []string{"internal/selected/calendar/cloud/zz_modules.gen.go", "web/tsconfig.modules.json"} {
			data := read(t, file)
			if !strings.Contains(data, "/"+chosen+"/") || strings.Contains(data, "/"+omitted+"/") {
				t.Fatal(data)
			}
		}
		data := read(t, "web/package.json")
		if !strings.Contains(data, used) || strings.Contains(data, unused) || !strings.Contains(data, `"scripts":{}`) || !strings.Contains(data, `"shared": "1"`) {
			t.Fatal(data)
		}
	}
	for _, path := range []string{"modules/cloud/old/modules.gen.ts", "modules/cloud/old/zz_modules.gen.go"} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("obsolete %s remains", path)
		}
	}
	if !strings.Contains(read(t, "removed/web/modules.gen.ts"), "handwritten") {
		t.Fatal("lost handwritten source")
	}
}

func TestMergeReviewUsesLastPortAndIncludesLocalWork(t *testing.T) {
	t.Chdir(t.TempDir())
	git := func(args ...string) string {
		t.Helper()
		out, err := gitOutput(args...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	git("init", "-q")
	git("config", "user.name", "Module fixture")
	git("config", "user.email", "fixture@example.test")
	save := func(label string) string {
		git("add", "--all")
		git("-c", "commit.gpgsign=false", "commit", "-q", "-m", label)
		return git("rev-parse", "HEAD")
	}
	fixture(t, "rule.go", "first")
	fixture(t, "old name.go", "original")
	fixture(t, "modules/notes/note.go", "upstream")
	base := save("test: establish a shared ancestor")
	fixture(t, "rule.go", "integrated")
	fixture(t, "already-ported", "upstream")
	integrated := save("test: record a ported revision")
	fixture(t, "rule.go", "new rule")
	fixture(t, "new file", "completely new upstream content")
	if err := os.Rename("old name.go", "renamed.go"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove("modules/notes/note.go"); err != nil {
		t.Fatal(err)
	}
	target := save("test: change the upstream interface")
	git("checkout", "-q", "--detach", base)
	fixture(t, "rule.go", "integrated")
	fixture(t, "already-ported", "upstream")
	save("test: integrate by copying the change")
	fixture(t, "rule.go", "downstream rule")
	git("add", "rule.go")
	fixture(t, "new file", "untracked customization")
	before := git("status", "--porcelain")
	var out bytes.Buffer
	err := review(&out, []*module{{Dir: "custom/site", Replaces: "modules/notes", Tracks: []string{"old name.go"}}}, integrated, target)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"merge-base " + base, "integrated " + integrated, "old name.go -> renamed.go", "D modules/notes/note.go [tracked by custom/site]", "rule.go [changed downstream]", "new file [changed downstream]"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in %s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "already-ported") || git("status", "--porcelain") != before || read(t, "new file") != "untracked customization" {
		t.Fatal("wrong comparison range or review changed local work")
	}
}
