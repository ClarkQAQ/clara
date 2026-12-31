package main

import (
	"os"
	"strings"
	"testing"
)

func TestCloudServiceComposition(t *testing.T) {
	t.Chdir(t.TempDir())
	fixture(t, "modules/cloud/module.json", `{"id":"cloud"}`)
	fixture(t, "modules/cloud/proto/cloud/v1/cloud.proto.tmpl", "{{.Imports}}\nservice CloudService {\n{{.Methods}}}\n")
	fixture(t, "modules/account/module.json", `{"id":"account"}`)
	fixture(t, "custom/identity/module.json", `{"id":"account","replaces":"modules/account"}`)
	fixture(t, "custom/site/module.json", `{"id":"site"}`)
	const upstream = "modules/account/proto/cloud/v1/cloud.rpc"
	const fork = "custom/identity/proto/cloud/v1/cloud.rpc"
	const site = "custom/site/proto/cloud/v1/cloud.rpc"
	const shared = "import \"cloud/v1/accounts.proto\";\n"
	fixture(t, upstream, shared+"  rpc Account(Key) returns (Profile);\n")
	fixture(t, fork, shared+"  rpc Account(Key) returns (Profile);\n  rpc Fork(Key) returns (Profile);")
	fixture(t, site, shared+"  // Watch changes.\n  rpc Watch(Key) returns (stream Profile);\n")
	for _, selected := range []bool{true, false} {
		if !selected {
			if err := os.Rename("custom/identity", "removed"); err != nil {
				t.Fatal(err)
			}
		}
		s := loadSelection(t)
		b, err := s.cloudService()
		if err != nil {
			t.Fatal(err)
		}
		data := string(b)
		if strings.Count(data, shared) != 1 || strings.Count(data, "rpc Account(") != 1 ||
			strings.Contains(data, "rpc Fork(") != selected || !strings.Contains(data, "// Watch changes.\n  rpc Watch(Key) returns (stream Profile);") {
			t.Fatalf("wrong descriptor input:\n%s", data)
		}
	}
	fixture(t, site, shared+"  rpc Account(Key) returns (Profile);\n")
	_, err := loadSelection(t).cloudService()
	if err == nil || !strings.Contains(err.Error(), "CloudService.Account") || !strings.Contains(err.Error(), upstream) || !strings.Contains(err.Error(), site) {
		t.Fatalf("expected both conflicting sources: %v", err)
	}
}
