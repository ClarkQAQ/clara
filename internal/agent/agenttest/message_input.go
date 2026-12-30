package agenttest

import (
	"encoding/json"
	"strings"
	"testing"

	"clara/pkg/model"
)

type ExpectedModelInput struct {
	Channel, ID, Event, Timestamp, Body string
}

func (want ExpectedModelInput) Check(t *testing.T, message model.Message) string {
	t.Helper()
	if message.Role != model.MessageRoleUser || len(message.Content) != 1 {
		t.Fatalf("expected a single model input, got %+v", message)
	}
	part, ok := model.AsMessagePart[model.TextPart](message.Content[0])
	if !ok {
		t.Fatalf("expected text, got %+v", message.Content[0])
	}
	header, body, hasBody := strings.Cut(part.Text, "\n")
	fields, ok := strings.CutPrefix(header, "[channel="+want.Channel+" message_id=")
	if !hasBody || !ok || body != want.Body {
		t.Fatalf("unexpected model input: %q", part.Text)
	}
	var id string
	decoder := json.NewDecoder(strings.NewReader(fields))
	if err := decoder.Decode(&id); err != nil || id != want.ID {
		t.Fatalf("model input ID = %q, want %q: %v", id, want.ID, err)
	}
	if suffix := fields[decoder.InputOffset():]; suffix != " timestamp="+want.Timestamp+" event="+want.Event+"]" {
		t.Fatalf("unexpected model input fields: %q", suffix)
	}
	return id
}
