package main

import (
	"strings"
	"testing"
)

func TestReviewIncludesCleanRenamesAndTakeovers(t *testing.T) {
	up, err := changes("R095\x00rules/old.go\x00rules/new.go\x00D\x00modules/demo/client.ts\x00M\x00api.proto\x00M\x00outside.ts\x00")
	if err != nil {
		t.Fatal(err)
	}
	local, err := changes("M\x00api.proto\x00")
	if err != nil {
		t.Fatal(err)
	}
	var report strings.Builder
	reviewFiles(&report, []*module{{Dir: "custom/demo", Replaces: "modules/demo", Tracks: []string{"rules/old.go"}}}, up, local)
	for _, want := range []string{"rules/old.go -> rules/new.go", "D modules/demo/client.ts", "tracked by custom/demo", "api.proto [changed downstream]"} {
		if !strings.Contains(report.String(), want) {
			t.Error(report.String())
		}
	}
	if strings.Contains(report.String(), "outside.ts") {
		t.Fatal(report.String())
	}
}
