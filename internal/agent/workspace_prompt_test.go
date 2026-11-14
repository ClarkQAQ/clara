package agent

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/pem"
	"strings"
	"testing"

	"clara-cloud/internal/db/query"
	"clara-cloud/internal/device"
	"clara-code/pkg/model"
	"golang.org/x/crypto/ssh"
)

func TestWorkspacePromptOnlyIncludesAuthorizedDeviceAliases(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(key, "workspace prompt fixture")
	if err != nil {
		t.Fatal(err)
	}
	s.Devices, err = device.New(s.DB, base64.StdEncoding.EncodeToString(pem.EncodeToMemory(block)))
	if err != nil {
		t.Fatal(err)
	}
	const address = "127.0.0.1:49100"
	const username = "prompt-fixture-username"
	fingerprint := "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	for _, item := range []query.Device{
		{AccountID: "one", Alias: "enabled-fixture", Enabled: 1},
		{AccountID: "one", Alias: "disabled-fixture"},
		{AccountID: "two", Alias: "foreign-fixture", Enabled: 1},
	} {
		item.Address, item.Username, item.Fingerprint = address, username, fingerprint
		if err := s.Devices.Put(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct {
		name     string
		resident bool
	}{{name: "ordinary"}, {name: "resident", resident: true}} {
		t.Run(test.name, func(t *testing.T) {
			conversation, err := s.Create(ctx, "one", "Environment test", test.resident)
			if err != nil {
				t.Fatal(err)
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
			policy := promptLayerText(call, model.MessageRoleDeveloper)
			workspace := promptLayerText(call, model.MessageRoleUser)
			all := promptLayerText(call, model.MessageRoleSystem) + policy + workspace
			for _, hidden := range []string{address, username, fingerprint, "disabled-fixture", "foreign-fixture", "command -v"} {
				if strings.Contains(all, hidden) {
					t.Errorf("unexpected prompt content %q", hidden)
				}
			}
			requirePromptText(t, policy, "BusyBox-style", "which NAME", "Exit N", "/output/report.txt", "temporary shell mounts")
			if test.resident {
				requirePromptText(t, workspace, "<root>sftp://enabled-fixture/</root>")
				requirePromptText(t, policy, "ssh://DEVICE/path", "sftp://DEVICE/path", "copy({", "local:///mnt/space/output/result.txt in message_send attachments")
				if err := s.Devices.Put(ctx, query.Device{AccountID: "one", Alias: "enabled-fixture"}); err != nil {
					t.Fatal(err)
				}
				next := request("Which devices are still available?")
				if strings.Contains(promptLayerText(next, model.MessageRoleUser), "sftp://enabled-fixture/") {
					t.Fatal("a prior prompt window replayed the revoked device alias")
				}
			} else if strings.Contains(all, "enabled-fixture") || strings.Contains(policy, "ssh://DEVICE/path") || strings.Contains(policy, "sftp://DEVICE/path") {
				t.Fatal("ordinary Agent received resident device guidance")
			}
		})
	}
}
