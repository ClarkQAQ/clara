package coding

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	session "clara/internal/selected/coding/code/store"
	"clara/internal/selected/settings/code"
	"clara/pkg/model"
)

func TestCloudImageBudgetFollowsSelectedModel(t *testing.T) {
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/desktop/tools":
			fmt.Fprint(w, "{}")
		case "/api/desktop/models":
			fmt.Fprint(w, `{"default_alias":"large","models":[
			{"alias":"large","modalities":["image"],"limits":{"image_bytes":100000000,"image_pixels":90000000,"image_edge":4096,"image_output_pixels":8000000,"input_images":5,"model_request_bytes":100000000}},
			{"alias":"small","modalities":["image"],"limits":{"image_bytes":1000000,"image_pixels":10000,"image_edge":4,"image_output_pixels":12,"input_images":1,"model_request_bytes":2000000}}
		]}`)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer cloud.Close()
	home, project := t.TempDir(), t.TempDir()
	cloudFixtureLogin(t, home, cloud.URL, "fixture-session")
	writeTestFile(t, home, "settings.json", `{"model_provider":"clara-cloud","images":{"max_source_bytes":1,"max_pixels":2,"max_attachments":1,"max_total_bytes":3}}`)
	h, ws := cloudFixtureHost(t, home, project)
	chat, err := h.Open(t.Context(), ws, session.NewDraft(home, session.Meta{Project: ws.Root, Cwd: ws.Cwd}), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer chat.Close()
	limits := chat.ImageLimits()
	if limits.MaxSourceBytes != 100000000 || limits.MaxPixels != 8000000 || limits.MaxDecodePixels != 90000000 || limits.MaxDimension != 4096 || limits.MaxAttachments != 5 || limits.RequestBytes != 100000000 {
		t.Fatalf("large: %+v", limits)
	}
	item, err := AttachBytes(t.Context(), home, "test.png", imageFixture(t), limits)
	if err != nil || item.Width != 8 || item.Height != 6 {
		t.Fatalf("attachment: %+v %v", item, err)
	}
	if err := chat.ChangeModel(t.Context(), "small", ""); err != nil {
		t.Fatal(err)
	}
	files, err := chat.prepareAttachments(t.Context(), []session.Attachment{item})
	if err != nil || len(files) != 1 || len(files[0].Data) == 0 || chat.ImageLimits().MaxDimension != 4 {
		t.Fatalf("small: %v %v", chat.ImageLimits(), err)
	}
	if _, err = chat.prepareAttachments(t.Context(), []session.Attachment{item, item}); err == nil {
		t.Fatal("ignored smaller image count")
	}
}

func TestHistoryUsesModelImageBudget(t *testing.T) {
	history := []model.Message{{Content: []model.MessagePart{
		model.FilePart{MediaType: "image/png", Data: make([]byte, 17<<20)},
		model.ToolResultPart{Output: model.ToolResultOutputContentMedia{Data: "YQ==", MediaType: "image/jpeg"}},
	}}}
	for _, tc := range []struct {
		limits setting.Images
		want   bool
	}{
		{setting.Images{}, false}, {setting.Images{RequestBytes: 32 << 20}, false}, {setting.Images{RequestBytes: 20 << 20}, true},
		{setting.Images{RequestBytes: 32 << 20, MaxAttachments: 1}, true},
	} {
		if got := exceedsImageBudget(history, nil, tc.limits); got != tc.want {
			t.Fatalf("budget %+v: %v", tc.limits, got)
		}
	}
}
