package messaging

import (
	"encoding/json"
	"testing"

	"clara/internal/selected/channels/cloud/wire"
	"clara/internal/selected/chat/cloud/history"
	"clara/pkg/tool"
)

func TestDeliveryJSONExcludesInternalReference(t *testing.T) {
	sent := history.SentMessage{ID: "#42", Status: "delivered", Reference: "internal"}
	raw, err := json.Marshal(sent)
	if err != nil || string(raw) != `{"message_id":"#42","status":"delivered"}` {
		t.Fatalf("sent message = %s, %v", raw, err)
	}
	raw, err = json.Marshal(deliveryResponse{SentMessage: sent, Types: []wire.AttachmentType{wire.AttachmentFile}})
	if err != nil || string(raw) != `{"message_id":"#42","status":"delivered","delivered_types":["file"]}` {
		t.Fatalf("delivery response = %s, %v", raw, err)
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(tool.ResultSchema[deliveryResponse](), &schema); err != nil {
		t.Fatal(err)
	}
	if p := schema.Properties; len(p) != 3 || p["message_id"] == nil || p["status"] == nil || p["delivered_types"] == nil {
		t.Fatalf("unexpected result schema: %s", tool.ResultSchema[deliveryResponse]())
	}
}
