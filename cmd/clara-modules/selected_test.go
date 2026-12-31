package main

import (
	"fmt"
	"go/build"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestSharedModuleTakeover(t *testing.T) {
	t.Chdir(t.TempDir())
	fixture(t, "go.mod", "module clara\ngo 1.24\n")
	fixture(t, "modules/cloud/module.json", `{"id":"cloud","points":{
		"cloud.methods":{"go":"../../internal/server","name":"methods","type":"Context","many":true,"embed":true}
	}}`)
	fixture(t, "internal/server/server.go", `package server
import "clara/internal/selected/account/cloud"
type Context = auth.Account
type Server struct{ methods }
type Handler interface{ Read() string }
var _ Handler = (*Server)(nil)`)
	fixture(t, "modules/storage/module.json", `{"id":"storage","requires":["account"],"provides":[
		{"point":"cloud.methods","key":"storage","from":"cloud","symbol":"Files","state":"Tickets"}
	]}`)
	fixture(t, "modules/storage/cloud/files.go", `package storage
import "clara/internal/selected/account/cloud"
type Tickets struct{ n int }
type Files struct{ Context *auth.Account; State *Tickets }
func (h Files) Read() string {
	h.State.n++
	return auth.Join[any](h.Context.Name, auth.Source, h.State.n)
}`)
	for dir, source := range map[string]string{"modules/account": "upstream", "custom/identity": "fork"} {
		fixture(t, dir+"/cloud/account.go", fmt.Sprintf(`package auth
import "fmt"
type Account struct{ Name string }
const Source = %q
func Join[T any](name string, values ...T) string { return fmt.Sprint(name,values[0],values[1]) }`, source))
	}
	fixture(t, "modules/account/module.json", `{"id":"account"}`)
	fixture(t, "custom/identity/module.json", `{"id":"account","replaces":"modules/account"}`)
	fixture(t, "internal/server/server_test.go", `package server
import ("os";"testing")
func TestMethods(t *testing.T) {
	ctx := &Context{Name:"user"}
	var state methodsState
	for _, n := range []string{"1","2"} {
		server := Server{state.bind(ctx)}
		if got := server.Read(); got != "user"+os.Getenv("SOURCE")+n { t.Fatal(got) }
	}
}`)
	for _, source := range []string{"fork", "upstream"} {
		if source == "upstream" {
			if err := os.Rename("custom/identity", "removed"); err != nil {
				t.Fatal(err)
			}
		}
		s := loadSelection(t)
		if err := s.bindings(); err != nil {
			t.Fatal(err)
		}
		if err := s.web(); err != nil {
			t.Fatal(err)
		}
		dir := s.Active["account"].Dir
		for _, file := range []string{"web/tsconfig.modules.json", "internal/selected/account/cloud/zz_modules.gen.go"} {
			if !strings.Contains(read(t, file), dir+"/") {
				t.Fatalf("%s did not select %s", file, dir)
			}
		}
		cmd := exec.Command("go", "test", "./internal/server")
		cmd.Env = append(os.Environ(), "SOURCE="+source)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
}

func TestMethodGroupConflicts(t *testing.T) {
	host := &module{ID: "cloud", Dir: "modules/cloud", Points: map[string]point{
		"methods": {Go: "cloud", Type: "Context", Name: "methods", Embed: true, Many: true},
	}}
	base := &module{ID: "account", Dir: "modules/account", Provides: []binding{{Point: "methods", Key: "account", From: "cloud", Symbol: "AccountAPI"}}}
	fork := &module{ID: "site", Dir: "custom/site", Provides: []binding{{Point: "methods", Key: "site", From: "cloud", Symbol: "AccountAPI"}}}
	all := []*module{host, base, fork}
	_, err := resolve(all)
	if err == nil || !strings.Contains(err.Error(), "methods.AccountAPI") || !strings.Contains(err.Error(), base.Dir) || !strings.Contains(err.Error(), fork.Dir) {
		t.Fatalf("unexpected conflict: %v", err)
	}
	fork.Provides[0].Key = "account"
	fork.Provides[0].Replace = true
	s, err := resolve(all)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Values["methods"]) != 1 || s.Values["methods"][0].Dir != fork.Dir {
		t.Fatal("method override ignored")
	}
}

func TestSelectedPackageBuildConstraints(t *testing.T) {
	t.Chdir(t.TempDir())
	fixture(t, "modules/cli/module.json", `{"id":"cli"}`)
	fixture(t, "cmd/desktop/main.go", "package main\nimport _ \"clara/internal/selected/cli/code\"")
	fixture(t, "modules/cli/code/cli.go", "package cli\nfunc Run() {}")
	fixture(t, "modules/cli/code/device_windows.go", "package cli\nfunc Tray() {}")
	fixture(t, "modules/cli/code/mobile.go", "//go:build mobile\n\npackage cli\nfunc Touch() {}")
	s := loadSelection(t)
	if err := s.bindings(); err != nil {
		t.Fatal(err)
	}
	const dir = "internal/selected/cli/code"
	for _, tc := range []struct {
		os          string
		tags        []string
		tray, touch bool
	}{
		{"linux", nil, false, false},
		{"windows", nil, true, false},
		{"linux", []string{"mobile"}, false, true},
	} {
		ctx := build.Default
		ctx.GOOS, ctx.BuildTags = tc.os, tc.tags
		pkg, err := ctx.ImportDir(dir, build.IgnoreVendor)
		if err != nil {
			t.Fatal(err)
		}
		var sources string
		for _, file := range pkg.GoFiles {
			sources += read(t, dir+"/"+file)
		}
		if !strings.Contains(sources, "impl.Run") || strings.Contains(sources, "impl.Tray") != tc.tray || strings.Contains(sources, "impl.Touch") != tc.touch {
			t.Fatalf("wrong selection for %+v: %s", tc, sources)
		}
	}
	if err := os.Remove("modules/cli/code/mobile.go"); err != nil {
		t.Fatal(err)
	}
	if err := s.bindings(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir + "/zz_modules_gen_mobile.go"); !os.IsNotExist(err) {
		t.Fatal("stale build tag binding")
	}
}

func TestMethodOverrideKeepsOtherHandlers(t *testing.T) {
	t.Chdir(t.TempDir())
	fixture(t, "go.mod", "module clara\ngo 1.24\n")
	fixture(t, "modules/cloud/module.json", `{"id":"cloud","points":{
		"methods":{"go":"../../internal/server","name":"methods","type":"Context","many":true,"embed":true}
	}}`)
	fixture(t, "internal/server/server.go", "package server\ntype Context = string")
	fixture(t, "modules/account/module.json", `{"id":"account","provides":[
		{"point":"methods","from":"cloud","symbol":"AccountAPI","key":"account"}
	]}`)
	fixture(t, "modules/account/cloud/api.go", `package auth
type AccountAPI struct{ Context *string }
func (a AccountAPI) Name() string { return *a.Context }
func (a AccountAPI) Other() string { return *a.Context }`)
	fixture(t, "custom/site/module.json", `{"id":"site","provides":[
		{"point":"methods","from":"cloud","symbol":"SiteAPI","key":"account","replace":true,"factory":"New"}
	]}`)
	fixture(t, "custom/site/cloud/api.go", `package site
import "clara/internal/selected/account/cloud"
type SiteAPI struct{ auth.AccountAPI }
func New(ctx *string) SiteAPI { return SiteAPI{auth.AccountAPI{Context: ctx}} }
func (a SiteAPI) Name() string { return "site:" + a.AccountAPI.Name() }`)
	fixture(t, "internal/server/server_test.go", `package server
import "testing"
func TestHandlers(t *testing.T) {
	ctx := "upstream"
	var state methodsState
	m := state.bind(&ctx)
	if m.Name() != "site:upstream" || m.Other() != "upstream" { t.Fatal("wrong handler selection") }
}`)
	if err := loadSelection(t).bindings(); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "test", "./internal/server").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
