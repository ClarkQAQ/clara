package core

import (
	"context"
	"reflect"
	"testing"
	"testing/synctest"

	"clara/pkg/model"
	sdk "github.com/coder/acp-go-sdk"
)

func TestACPToolImagesLiveAndReplay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		language := streamAttemptModel{open: func() (StreamResponse, error) {
			calls++
			if calls == 1 {
				return streamParts(
					StreamPart{Type: StreamPartTypeToolCall, ID: "shot", ToolCallName: "view", ToolCallInput: "{}"},
					StreamPart{Type: StreamPartTypeFinish, FinishReason: FinishReasonToolCalls},
				), nil
			}
			return streamParts(StreamPart{Type: StreamPartTypeFinish, FinishReason: FinishReasonStop}), nil
		}}
		view := model.NewAgentTool("view", "Show pictures", func(context.Context, struct{}, model.ToolCall) (ToolResponse, error) {
			result := model.NewImageResponse([]byte("a"), "image/png")
			result.Content = "甲乙尾"
			result.ImageOffsets = []int{len("甲"), len("甲乙")}
			result.AdditionalImages = []model.FilePart{{Data: []byte("b"), MediaType: "image/jpeg"}}
			return result, nil
		})
		session, err := NewSession(t.Context(), NewAgent(language, WithTools(view)), nil)
		if err != nil {
			t.Fatal(err)
		}
		client, id := acpStreamTestClient(t, ACPBinding{Session: session})
		if _, _, err := client.Prompt(t.Context(), id, "Inspect images"); err != nil {
			t.Fatal(err)
		}
		want := []sdk.ToolCallContent{
			sdk.ToolContent(sdk.TextBlock("甲")),
			sdk.ToolContent(sdk.ImageBlock("YQ==", "image/png")),
			sdk.ToolContent(sdk.TextBlock("乙")),
			sdk.ToolContent(sdk.ImageBlock("Yg==", "image/jpeg")),
			sdk.ToolContent(sdk.TextBlock("尾")),
		}
		synctest.Wait()
		updates := client.Updates(id)
		if len(updates) != 2 {
			t.Fatalf("live updates: %d", len(updates))
		}
		start, finish := (<-updates).ToolCall, (<-updates).ToolCallUpdate
		if start == nil || start.Kind != sdk.ToolKindRead || finish == nil || !reflect.DeepEqual(finish.Content, want) {
			t.Fatalf("invalid live images: start=%+v finish=%+v", start, finish)
		}
		_, err = client.conn.LoadSession(t.Context(), sdk.LoadSessionRequest{SessionId: id, Cwd: "/workspace", McpServers: []sdk.McpServer{}})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(updates) != 2 || (<-updates).UserMessageChunk == nil {
			t.Fatal("expected prompt before restored tool result")
		}
		restored := (<-updates).ToolCall
		if restored == nil || restored.Title != "view" || restored.Status != sdk.ToolCallStatusCompleted || restored.ToolCallId != start.ToolCallId || !reflect.DeepEqual(restored.Content, want) {
			t.Fatalf("invalid restored images: %+v", restored)
		}
	})
}
