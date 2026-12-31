package view_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"path"
	"strings"
	"testing"

	"clara/ent/cloud/event"
	viewtools "clara/internal/selected/agent/agent/view"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/activity"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/knowledge/cloud"
	"clara/internal/selected/sharing/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/internal/testutil/sharefixture"
	"clara/pkg/model"
)

func imageViewWikiFixture(t *testing.T) (*agent.Service, string, func() error) {
	t.Helper()
	ctx := t.Context()
	s, space, _ := agenttest.TestKnowledge(t, "Image source fixture")
	const filename = "private-wiki-image.png"
	agenttest.WriteInputImage(t, s, path.Join(space.Path, filename), image.Pt(13, 9))
	sharefixture.Join(t, ctx, s.Blobs, "one", "two", sharing.ShareTarget{EntryID: space.ID}, knowledge.RoleViewer)
	return s, path.Join(agentfs.SharedRoot, space.ID, filename), func() error {
		return s.Blobs.RemoveMember(ctx, "one", space.ID, "two")
	}
}

func imageViewSharedFixture(t *testing.T, replace bool) (*agent.Service, string, func() error) {
	t.Helper()
	ctx := t.Context()
	s := agenttest.New(t)
	const folder, filename = "/shared-images", "private-shared-image.png"
	if err := s.Blobs.Mkdir(ctx, "one", folder, 0700, false); err != nil {
		t.Fatal(err)
	}
	imagePath := path.Join(folder, filename)
	agenttest.WriteInputImage(t, s, imagePath, image.Pt(13, 9))
	entry, err := s.Blobs.Stat(ctx, "one", folder)
	if err != nil {
		t.Fatal(err)
	}
	sharefixture.Join(t, ctx, s.Blobs, "one", "two", sharing.ShareTarget{EntryID: entry.ID}, blob.ShareViewer)
	change := func() error { return s.Blobs.RemoveMember(ctx, "one", entry.ID, "two") }
	if replace {
		const replacement = "/replacement-image.png"
		agenttest.WriteInputImage(t, s, replacement, image.Pt(15, 11))
		data, err := s.Blobs.Read(ctx, "one", replacement)
		if err != nil {
			t.Fatal(err)
		}
		change = func() error { return s.Blobs.Write(ctx, "one", imagePath, data, 0600, false, true) }
	}
	return s, path.Join(agentfs.SharedRoot, entry.ID, filename), change
}

func requireImageViewPrivacy(t *testing.T, s *agent.Service, conversation, turn, source string, imageData []byte) {
	t.Helper()
	ctx := t.Context()
	encodedImage := base64.StdEncoding.EncodeToString(imageData)
	check := func(where string, raw []byte) {
		t.Helper()
		if bytes.Contains(raw, []byte(source)) || bytes.Contains(raw, []byte(path.Base(source))) {
			t.Errorf("protected image path leaked into %s", where)
		}
		if bytes.Contains(raw, []byte(encodedImage)) {
			t.Errorf("image data leaked into %s", where)
		}
	}
	saved, err := s.DB.Run.Get(ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	check("run checkpoint", saved.Checkpoint)
	working, err := chatlog.WorkingContext(ctx, s.DB.Client, conversation)
	if err != nil {
		t.Fatal(err)
	}
	check("working history", working.History)
	check("prompt window", working.PromptWindow)
	events, err := s.DB.Event.Query().Where(event.ConversationIDEQ(conversation), event.TurnIDEQ(turn),
		event.KindIn("tool.call", "tool.result")).All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var imageCall int64
	results := make(map[int64]bool)
	for _, row := range events {
		check(row.Kind, []byte(row.Body))
		var activity activity.ToolActivity
		if err := json.Unmarshal([]byte(row.Body), &activity); err != nil {
			t.Fatal(err)
		}
		if row.Kind == "tool.call" && activity.Name == "view" {
			imageCall = row.ID
		} else if row.Kind == "tool.result" {
			results[activity.Call] = true
		}
	}
	if imageCall == 0 || !results[imageCall] {
		t.Fatal("persisted activity is missing the image tool call or result")
	}
}

func TestImageViewStopsReplayingAfterAccessOrContentChanges(t *testing.T) {
	for _, test := range []struct {
		name  string
		tool  string
		setup func(*testing.T) (*agent.Service, string, func() error)
	}{
		{"wiki_revoked", "view", imageViewWikiFixture},
		{"share_revoked", "codemode", func(t *testing.T) (*agent.Service, string, func() error) { return imageViewSharedFixture(t, false) }},
		{"share_replaced", "view", func(t *testing.T) (*agent.Service, string, func() error) { return imageViewSharedFixture(t, true) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			s, source, change := test.setup(t)
			conversation, err := s.Conversations.Create(ctx, "two", "Image tool privacy", false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Conversations.Submit(ctx, "two", conversation.ID, chats.SubmitInput{Text: "Inspect the authorized image", Mode: "steer"}); err != nil {
				t.Fatal(err)
			}
			turn := agenttest.NextJob(t, s, conversation.ID)
			var imageData []byte
			capture := &agenttest.InputImageCapture{Modalities: []string{"text", "image"}}
			capture.Reply = func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
				switch step {
				case 1:
					if !agenttest.PromptTool(call, "view") {
						t.Fatal("vision model was not offered view")
					}
					uri := agentfs.Target{Scheme: "local", Path: source}
					if test.tool == "codemode" {
						return agenttest.KnowledgeFixtureCall(t, "codemode", map[string]any{"code": fmt.Sprintf("image(await tools.view({path:%q}))", uri.String())}), nil
					}
					return agenttest.KnowledgeFixtureCall(t, "view", map[string]any{"path": uri.String()}), nil
				case 2:
					parts := agenttest.ImageParts(call.Prompt)
					if len(parts) != 1 || !strings.HasPrefix(parts[0].MediaType, "image/") || len(parts[0].Data) == 0 {
						t.Fatal("authorized image did not reach the vision model")
					}
					imageData = bytes.Clone(parts[0].Data)
					requireImageViewPrivacy(t, s, conversation.ID, turn.Turn, source, imageData)
					if err := change(); err != nil {
						t.Fatal(err)
					}
					return agenttest.KnowledgeFixtureCall(t, "stat", map[string]any{"path": "local:///mnt"}), nil
				case 3:
					if parts := agenttest.ImageParts(call.Prompt); len(parts) != 0 {
						t.Fatalf("model received %d stale image parts", len(parts))
					}
					result := agenttest.QuestionTestResults(call)[test.tool+"-fixture"]
					unavailable, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](result)
					if !ok || unavailable.Error == nil || !strings.Contains(unavailable.Error.Error(), "Call view again") {
						t.Fatalf("model was not told to reopen the unavailable image: %v", result)
					}
					return agenttest.ResidentTextStream("Image no longer available."), nil
				default:
					t.Fatalf("unexpected model request %d", step)
					return nil, nil
				}
			}
			s.Model = capture
			if err := s.Execution.Run(ctx, turn); err != nil {
				t.Fatal(err)
			}
			if len(capture.Calls) != 3 {
				t.Fatalf("expected three model requests, got %d", len(capture.Calls))
			}
			agenttest.RequireNoPersistedInputImages(t, s, turn.Turn)
			requireImageViewPrivacy(t, s, conversation.ID, turn.Turn, source, imageData)
		})
	}
}

func TestPersistentImageViewRechecksSourceAcrossTurns(t *testing.T) {
	for _, replace := range []bool{false, true} {
		name := "revoked"
		if replace {
			name = "replaced"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s, source, change := imageViewSharedFixture(t, replace)
			setTestImageReferenceSecrets(t, s)
			chat, err := s.Conversations.Create(ctx, "two", "Persistent image", false)
			if err != nil {
				t.Fatal(err)
			}
			var data []byte
			capture := &agenttest.InputImageCapture{Modalities: []string{"text", "image"}}
			capture.Reply = func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
				if step == 1 {
					uri := agentfs.Target{Scheme: "local", Path: source}
					return agenttest.KnowledgeFixtureCall(t, agenttest.ImageViewTestName, map[string]any{"path": uri.String(), "lifetime": viewtools.ImagePersistent}), nil
				}
				parts := agenttest.ImageParts(call.Prompt)
				if len(parts) != 1 {
					t.Fatalf("initial request contains %d images", len(parts))
				}
				data = bytes.Clone(parts[0].Data)
				return agenttest.ResidentTextStream("Opened the image."), nil
			}
			s.Model = capture
			if _, err := s.Conversations.Submit(ctx, "two", chat.ID, chats.SubmitInput{Text: "Keep this image for later", Mode: "steer"}); err != nil {
				t.Fatal(err)
			}
			first := agenttest.NextJob(t, s, chat.ID)
			if err := s.Execution.Run(ctx, first); err != nil {
				t.Fatal(err)
			}
			requireImageViewPrivacy(t, s, chat.ID, first.Turn, source, data)
			if err := change(); err != nil {
				t.Fatal(err)
			}

			capture = &agenttest.InputImageCapture{Modalities: []string{"text", "image"}}
			capture.Reply = func(_ context.Context, call model.Call, _ int) (model.StreamResponse, error) {
				if got := len(agenttest.ImageParts(call.Prompt)); got != 0 {
					t.Fatalf("later turn received %d images after the source changed", got)
				}
				output, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](agenttest.QuestionTestResults(call)[agenttest.ImageViewTestName+"-fixture"])
				if !ok || output.Error == nil || !strings.Contains(output.Error.Error(), "unavailable") || strings.Contains(output.Error.Error(), source) {
					t.Fatal("later turn did not report the image as unavailable")
				}
				return agenttest.ResidentTextStream("The original image is unavailable."), nil
			}
			s.Model = capture
			if _, err := s.Conversations.Submit(ctx, "two", chat.ID, chats.SubmitInput{Text: "Review it", Mode: "steer"}); err != nil {
				t.Fatal(err)
			}
			second := agenttest.NextJob(t, s, chat.ID)
			if err := s.Execution.Run(ctx, second); err != nil {
				t.Fatal(err)
			}
			agenttest.RequireNoPersistedInputImages(t, s, second.Turn)
		})
	}
}
