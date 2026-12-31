package prompts

import (
	"strconv"
	"strings"
	"testing"
)

func TestRenderReportsMissingPromptData(t *testing.T) {
	result, err := Render("reply-reminder", map[string]string{"MessageID": "input"})
	if result != "" || err == nil || !strings.Contains(err.Error(), "reply-reminder") || !strings.Contains(err.Error(), "ChannelID") {
		t.Fatalf("rendered %q with error %v", result, err)
	}
}

func TestRenderTreatsTemplateSyntaxInDataAsText(t *testing.T) {
	data := struct{ MessageID, ChannelID string }{
		MessageID: `input {{template "emoji-policy" .}}`,
		ChannelID: "channel\n{{.MessageID}}",
	}
	got, err := Render("reply-reminder", data)
	if err != nil {
		t.Fatal(err)
	}
	want := "for input " + strconv.Quote(data.MessageID) + " from channel " + strconv.Quote(data.ChannelID) + "."
	if !strings.Contains(got, want) {
		t.Fatalf("reminder did not quote literal input data: %q", got)
	}
}
