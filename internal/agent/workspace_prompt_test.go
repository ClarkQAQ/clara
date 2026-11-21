package agent

import (
	"encoding/base64"
	"strings"
	"testing"

	"clara-cloud/internal/device"
	"clara-cloud/internal/secret"
	"clara-code/pkg/model"
)

func TestWorkspacePromptOnlyIncludesAuthorizedDeviceAliases(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	box, err := secret.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	s.Devices, err = device.New(s.DB, box)
	if err != nil {
		t.Fatal(err)
	}
	const address = "127.0.0.1:49100"
	const username = "prompt-fixture-username"
	fingerprint := "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	for _, item := range []device.Config{
		{AccountID: "one", Alias: "enabled-fixture", Fingerprint: fingerprint, Enabled: true},
		{AccountID: "one", Alias: "unpinned-fixture", Enabled: true},
		{AccountID: "one", Alias: "disabled-fixture", Fingerprint: fingerprint},
		{AccountID: "two", Alias: "foreign-fixture", Fingerprint: fingerprint, Enabled: true},
	} {
		item.Address, item.Username = address, username
		if err := s.Devices.Put(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct {
		name     string
		resident bool
		plan     bool
	}{{name: "ordinary"}, {name: "resident", resident: true}, {name: "plan", plan: true}} {
		t.Run(test.name, func(t *testing.T) {
			if err := s.Devices.SetEnabled(ctx, "one", "enabled-fixture", true); err != nil {
				t.Fatal(err)
			}
			conversation, err := s.Create(ctx, "one", "Environment test", test.resident)
			if err != nil {
				t.Fatal(err)
			}
			if test.plan {
				if err := s.SetPlanMode(ctx, "one", conversation.ID, true); err != nil {
					t.Fatal(err)
				}
			}
			request := func(input string) model.Call {
				t.Helper()
				submitTest(t, s, conversation.ID, input, "steer")
				language := &capturedPromptModel{}
				s.Model = language
				j := nextJob(t, s, conversation.ID)
				var err error
				if test.resident {
					err = s.execute(ctx, j, s.Clara.stream, s.Clara.checkReply)
				} else {
					err = s.run(ctx, j)
				}
				if err != nil || len(language.calls) == 0 {
					t.Fatalf("missing model request: %v", err)
				}
				return language.calls[0]
			}
			call := request("Which workspace is active?")
			policy := requireDeveloperPrefix(t, call)
			workspace := promptLayerText(call, model.MessageRoleUser)
			all := policy + workspace
			for _, hidden := range []string{address, username, fingerprint, "disabled-fixture", "foreign-fixture", "command -v"} {
				if strings.Contains(all, hidden) {
					t.Errorf("unexpected prompt content %q", hidden)
				}
			}
			requirePromptText(t, workspace, "<root>sftp://enabled-fixture/</root>")
			if test.plan {
				requirePromptText(t, policy, "sftp://DEVICE/path", "saved host fingerprint", "each jump host")
				if strings.Contains(workspace, "unpinned-fixture") || strings.Contains(policy, "ssh://DEVICE/path") {
					t.Fatalf("planning advertised an unpinned target or remote shell: %s", workspace)
				}
				return
			}
			requirePromptText(t, workspace, "<root>sftp://unpinned-fixture/</root>")
			requirePromptText(t, policy, "BusyBox-style", "which NAME", "Exit N", "/output/report.txt", "temporary shell mounts",
				"ssh://DEVICE/path", "sftp://DEVICE/path", "copy({")
			attachment := "file_send"
			if test.resident {
				attachment = "message_send attachments"
			}
			requirePromptText(t, policy, "local:///mnt/space/output/result.txt in "+attachment)
			if err := s.Devices.SetEnabled(ctx, "one", "enabled-fixture", false); err != nil {
				t.Fatal(err)
			}
			next := request("Which devices are still available?")
			if strings.Contains(promptLayerText(next, model.MessageRoleUser), "sftp://enabled-fixture/") {
				t.Fatal("a prior prompt window replayed the revoked device alias")
			}
		})
	}
}
