package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"path"
	"strings"
	"testing"

	"clara-cloud/ent/event"
	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/knowledge"
	"clara-code/pkg/model"
)

func imageViewWikiFixture(t *testing.T) (*Service, string, func() error) {
	t.Helper()
	ctx := t.Context()
	s, space, page := testKnowledge(t, "Image source fixture")
	const filename = "private-wiki-image.png"
	writeInputImage(t, s, "/"+filename, image.Pt(13, 9))
	if _, err := s.Knowledge.CopyAttachment(ctx, "one", space.ID, page.ID, "/"+filename); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Knowledge.InviteMember(ctx, "one", space.ID, "two@test.local", knowledge.RoleViewer); err != nil {
		t.Fatal(err)
	}
	if err := s.Knowledge.RespondInvitation(ctx, "two", space.ID, true); err != nil {
		t.Fatal(err)
	}
	pagePath, err := s.Knowledge.StoragePath(ctx, "two", space.ID, page.ID)
	if err != nil {
		t.Fatal(err)
	}
	return s, path.Join(agentfs.WikiRoot, pagePath, "attachments", filename), func() error {
		return s.Knowledge.RemoveMember(ctx, "one", space.ID, "two")
	}
}

func imageViewSharedFixture(t *testing.T, replace bool) (*Service, string, func() error) {
	t.Helper()
	ctx := t.Context()
	s := testService(t)
	const folder, filename = "/shared-images", "private-shared-image.png"
	if err := s.Blobs.Mkdir(ctx, "one", folder, 0700, false); err != nil {
		t.Fatal(err)
	}
	imagePath := path.Join(folder, filename)
	writeInputImage(t, s, imagePath, image.Pt(13, 9))
	entry, err := s.Blobs.Stat(ctx, "one", folder)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Blobs.InviteMember(ctx, "one", entry.ID, "two@test.local", blob.ShareViewer); err != nil {
		t.Fatal(err)
	}
	if err := s.Blobs.RespondToInvite(ctx, "two", entry.ID, true); err != nil {
		t.Fatal(err)
	}
	change := func() error { return s.Blobs.RemoveMember(ctx, "one", entry.ID, "two") }
	if replace {
		const replacement = "/replacement-image.png"
		writeInputImage(t, s, replacement, image.Pt(15, 11))
		data, err := s.Blobs.Read(ctx, "one", replacement)
		if err != nil {
			t.Fatal(err)
		}
		change = func() error { return s.Blobs.Write(ctx, "one", imagePath, data, 0600, false, true) }
	}
	return s, path.Join(agentfs.SharedRoot, entry.ID, filename), change
}

func requireImageViewPrivacy(t *testing.T, s *Service, conversation, turn, source string, imageData []byte) {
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
	working, err := workingContext(ctx, s.DB.Client, conversation)
	if err != nil {
		t.Fatal(err)
	}
	check("working history", working.History)
	events, err := s.DB.Event.Query().Where(event.ConversationIDEQ(conversation), event.TurnIDEQ(turn),
		event.KindIn("tool.call", "tool.result")).All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var imageCall int64
	results := make(map[int64]bool)
	for _, row := range events {
		check(row.Kind, []byte(row.Body))
		var activity ToolActivity
		if err := json.Unmarshal([]byte(row.Body), &activity); err != nil {
			t.Fatal(err)
		}
		if row.Kind == "tool.call" && activity.Name == "image_view" {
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
		setup func(*testing.T) (*Service, string, func() error)
	}{
		{"wiki_revoked", imageViewWikiFixture},
		{"share_revoked", func(t *testing.T) (*Service, string, func() error) { return imageViewSharedFixture(t, false) }},
		{"share_replaced", func(t *testing.T) (*Service, string, func() error) { return imageViewSharedFixture(t, true) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			s, source, change := test.setup(t)
			conversation, err := s.Create(ctx, "two", "Image tool privacy", false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Submit(ctx, "two", conversation.ID, SubmitInput{Text: "Inspect the authorized image", Mode: "steer"}); err != nil {
				t.Fatal(err)
			}
			turn := nextJob(t, s, conversation.ID)
			var imageData []byte
			capture := &inputImageCapture{modalities: []string{"text", "image"}}
			capture.reply = func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
				switch step {
				case 1:
					if !promptTool(call, "image_view") {
						t.Fatal("vision model was not offered image_view")
					}
					uri := agentfs.Target{Scheme: "local", Path: source}
					return knowledgeFixtureCall(t, "image_view", map[string]any{"path": uri.String()}), nil
				case 2:
					parts := imageParts(call.Prompt)
					if len(parts) != 1 || !strings.HasPrefix(parts[0].MediaType, "image/") || len(parts[0].Data) == 0 {
						t.Fatal("authorized image did not reach the vision model")
					}
					imageData = bytes.Clone(parts[0].Data)
					requireImageViewPrivacy(t, s, conversation.ID, turn.turn, source, imageData)
					if err := change(); err != nil {
						t.Fatal(err)
					}
					return knowledgeFixtureCall(t, "stat", map[string]any{"path": "local:///mnt/space"}), nil
				case 3:
					if parts := imageParts(call.Prompt); len(parts) != 0 {
						t.Fatalf("model received %d stale image parts", len(parts))
					}
					result := questionTestResults(call)["image_view-fixture"]
					unavailable, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](result)
					if !ok || unavailable.Error == nil || !strings.Contains(unavailable.Error.Error(), "Call image_view again") {
						t.Fatalf("model was not told to reopen the unavailable image: %v", result)
					}
					return residentTextStream("Image no longer available."), nil
				default:
					t.Fatalf("unexpected model request %d", step)
					return nil, nil
				}
			}
			s.Model = capture
			if err := s.run(ctx, turn); err != nil {
				t.Fatal(err)
			}
			if len(capture.calls) != 3 {
				t.Fatalf("expected three model requests, got %d", len(capture.calls))
			}
			requireNoPersistedInputImages(t, s, turn.turn)
			requireImageViewPrivacy(t, s, conversation.ID, turn.turn, source, imageData)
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
			chat, err := s.Create(ctx, "two", "Persistent image", false)
			if err != nil {
				t.Fatal(err)
			}
			var data []byte
			capture := &inputImageCapture{modalities: []string{"text", "image"}}
			capture.reply = func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
				if step == 1 {
					uri := agentfs.Target{Scheme: "local", Path: source}
					return knowledgeFixtureCall(t, imageViewTestName, map[string]any{"path": uri.String(), "lifetime": imagePersistent}), nil
				}
				parts := imageParts(call.Prompt)
				if len(parts) != 1 {
					t.Fatalf("initial request contains %d images", len(parts))
				}
				data = bytes.Clone(parts[0].Data)
				return residentTextStream("Opened the image."), nil
			}
			s.Model = capture
			if _, err := s.Submit(ctx, "two", chat.ID, SubmitInput{Text: "Keep this image for later", Mode: "steer"}); err != nil {
				t.Fatal(err)
			}
			first := nextJob(t, s, chat.ID)
			if err := s.run(ctx, first); err != nil {
				t.Fatal(err)
			}
			requireImageViewPrivacy(t, s, chat.ID, first.turn, source, data)
			if err := change(); err != nil {
				t.Fatal(err)
			}

			capture = &inputImageCapture{modalities: []string{"text", "image"}}
			capture.reply = func(_ context.Context, call model.Call, _ int) (model.StreamResponse, error) {
				if got := len(imageParts(call.Prompt)); got != 0 {
					t.Fatalf("later turn received %d images after the source changed", got)
				}
				output, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](questionTestResults(call)[imageViewTestName+"-fixture"])
				if !ok || output.Error == nil || !strings.Contains(output.Error.Error(), "unavailable") || strings.Contains(output.Error.Error(), source) {
					t.Fatal("later turn did not report the image as unavailable")
				}
				return residentTextStream("The original image is unavailable."), nil
			}
			s.Model = capture
			if _, err := s.Submit(ctx, "two", chat.ID, SubmitInput{Text: "Review it", Mode: "steer"}); err != nil {
				t.Fatal(err)
			}
			second := nextJob(t, s, chat.ID)
			if err := s.run(ctx, second); err != nil {
				t.Fatal(err)
			}
			requireNoPersistedInputImages(t, s, second.turn)
		})
	}
}
