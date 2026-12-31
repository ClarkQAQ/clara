package agenttest

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	"clara/ent/cloud/run"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/pkg/model"
)

func WriteInputImage(t *testing.T, s *agent.Service, path string, size image.Point) {
	t.Helper()
	bitmap := image.NewNRGBA(image.Rectangle{Max: size})
	bitmap.SetNRGBA(0, 0, color.NRGBA{R: 40, G: 110, B: 210, A: 255})
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, bitmap); err != nil {
		t.Fatal(err)
	}
	if err := s.Blobs.Write(t.Context(), "one", path, encoded.Bytes(), 0600, false, false); err != nil {
		t.Fatal(err)
	}
}

func ImageParts(messages []model.Message) []model.FilePart {
	var images []model.FilePart
	for _, message := range messages {
		for _, part := range message.Content {
			if file, ok := model.AsMessagePart[model.FilePart](part); ok {
				images = append(images, file)
			}
		}
	}
	return images
}

func RequireNoPersistedInputImages(t *testing.T, s *agent.Service, turn string) {
	t.Helper()
	saved, err := s.DB.Run.Get(t.Context(), turn)
	if err != nil || saved.State != run.StateCompleted {
		t.Fatalf("turn %s did not complete: %+v, %v", turn, saved, err)
	}
	state, err := checkpoint.ReadRunCheckpoint(t.Context(), s.DB.Client, saved.ConversationID, saved.Checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	if files := ImageParts(state.History); len(files) != 0 {
		t.Fatalf("persisted %d image parts in turn history", len(files))
	}
}

type InputImageCapture struct {
	CapturedPromptModel
	Modalities []string
	Window     int64
}

func (m *InputImageCapture) ModelLimits() (int64, int64, []string) {
	window := m.Window
	if window == 0 {
		window = 128_000
	}
	return window, 4096, m.Modalities
}
