package view_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"clara/ent/cloud/message"
	logrow "clara/ent/cloud/requestlog"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/channels/cloud/wire"
	chats "clara/internal/selected/chat/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/imagelimits"
	"clara/internal/selected/chat/cloud/prompting"
	"clara/internal/selected/chat/cloud/redaction"
	"clara/internal/selected/models/cloud"
	"clara/internal/selected/observability/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/model"
	"github.com/HugoSmits86/nativewebp"
)

type imageWireInput struct {
	Input []struct {
		Role    string
		Content json.RawMessage
	}
}

func (in imageWireInput) imageURLs(t *testing.T) []string {
	t.Helper()
	var images []string
	for _, message := range in.Input {
		if message.Role != "user" || len(message.Content) == 0 || message.Content[0] != '[' {
			continue
		}
		var content []struct {
			Type     string
			ImageURL string `json:"image_url"`
		}
		if err := json.Unmarshal(message.Content, &content); err != nil {
			t.Fatal(err)
		}
		for _, part := range content {
			if part.Type == "input_image" {
				images = append(images, part.ImageURL)
			}
		}
	}
	return images
}

func TestConversationImageAttachmentsReachRelayAndRetry(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	if err := s.DB.RequestSetting.UpdateOneID(1).SetRecordBodies(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	calls := make(chan imageWireInput, 8)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input imageWireInput
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case calls <- input:
		default:
			t.Error("unexpected number of image fixture calls")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg_fixture\",\"delta\":\"Image inspected\"}\n\n")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_fixture\",\"status\":\"completed\",\"output\":[{\"id\":\"msg_fixture\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"Image inspected\"}]}]}}\n\n")
	}))
	t.Cleanup(upstream.Close)
	agenttest.UseTestModelRelay(t, s, upstream.URL, "responses")

	wantSizes := []image.Point{{X: 8, Y: 5}, {X: 12, Y: 9}}
	paths := []string{"/\u622a\u56fe.png", "/\u7b2c\u4e8c\u5f20 \u56fe.png"}
	for i, name := range paths {
		agenttest.WriteInputImage(t, s, name, wantSizes[i])
	}
	first, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "\u67e5\u770b\u4e24\u5f20\u56fe\u7247", Paths: paths, Mode: "steer"})
	if err != nil {
		t.Fatal(err)
	}
	checkRequest := func(want []image.Point) {
		t.Helper()
		var input imageWireInput
		select {
		case input = <-calls:
		default:
			t.Fatal("agent request did not reach the model relay")
		}
		var sizes []image.Point
		for _, url := range input.imageURLs(t) {
			encoded, ok := strings.CutPrefix(url, "data:image/png;base64,")
			if !ok {
				t.Fatal("expected a PNG data URL in input_image")
			}
			bitmap, err := png.Decode(base64.NewDecoder(base64.StdEncoding, strings.NewReader(encoded)))
			if err != nil {
				t.Fatal(err)
			}
			if pixel := color.NRGBAModel.Convert(bitmap.At(0, 0)); pixel != (color.NRGBA{R: 40, G: 110, B: 210, A: 255}) {
				t.Fatalf("unexpected image pixel: %v", pixel)
			}
			sizes = append(sizes, bitmap.Bounds().Size())
		}
		if !slices.Equal(sizes, want) {
			t.Fatalf("model received images sized %v, want %v", sizes, want)
		}
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	checkRequest(wantSizes)
	agenttest.RequireNoPersistedInputImages(t, s, first.TurnID)
	regenerated, err := s.Conversations.Regenerate(ctx, "one", chat.ID, first.TurnID, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	checkRequest(wantSizes)
	agenttest.RequireNoPersistedInputImages(t, s, regenerated)

	old := agentfs.Target{Scheme: "local", Path: agenttest.SubmittedFilePath(t, s, first.MessageID, 0)}
	followup, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "\u4e0a\u4e00\u8f6e\u8bf4\u4e86\u4ec0\u4e48\uff1f\nAttachment: " + old.String(), Mode: "steer"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	checkRequest(nil)
	agenttest.RequireNoPersistedInputImages(t, s, followup.TurnID)

	logs := requestlog.New(s.DB)
	entries, err := s.DB.RequestLog.Query().Order(logrow.ByID()).All(ctx)
	if err != nil || len(entries) != 3 {
		t.Fatalf("expected three relay requests, got %d, %v", len(entries), err)
	}
	for _, entry := range entries[:2] {
		body, err := logs.Body(ctx, entry.ID, "input")
		if err != nil || body.State != requestlog.StateOmitted || len(body.Data) != 0 {
			t.Fatalf("image request body was retained: state = %q, size = %d, error = %v", body.State, len(body.Data), err)
		}
	}
}

func TestResidentQuotedChannelAttachmentsReachModelAfterQueueAndRetry(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Conversation.UpdateOneID(chat.ID).SetQueuePaused(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	const binding, text = "quote-telegram", "Inspect the quoted photo"
	credential := []byte{1}
	if err := s.DB.ChannelBinding.Create().SetID(binding).SetAccountID("one").SetPlatform("telegram").
		SetPeer("peer").SetCredential(credential).SetCredentialHash("hash").SetEnabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	files := []chatlog.MessageAttachment{
		{Path: "/current.txt", Name: "current.txt"},
		{Path: "/quoted.png", Name: "quoted.png", MIME: "image/png", Quoted: true},
	}
	if err := s.Blobs.Write(ctx, "one", files[0].Path, []byte("current attachment"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	agenttest.WriteInputImage(t, s, files[1].Path, image.Pt(7, 6))
	quote := strings.Repeat("\u732b", 1000) + "quoted suffix"
	source := wire.InboundSource{Platform: "telegram", Chat: wire.ChatGroup, SenderName: "Alice", QuotedText: quote}
	turn, err := s.Conversations.SendChannel(ctx, "one", chat.ID, text, "quote-request", binding, "reply", credential, files, &source, nil)
	if err != nil || turn != "" {
		t.Fatalf("queue channel input = %q, %v", turn, err)
	}
	if source.QuotedText != quote {
		t.Fatal("accepting a channel input modified its source")
	}
	retriedSource := source
	retriedSource.QuotedText = "changed quote"
	turn, err = s.Conversations.SendChannel(ctx, "one", chat.ID, text, "quote-request", binding, "reply", credential, files[:1], &retriedSource, nil)
	if err != nil || turn != "" {
		t.Fatalf("retry without the quoted file = %q, %v", turn, err)
	}
	if _, err := s.Conversations.SendChannel(ctx, "one", chat.ID, text, "quote-request", binding, "reply", credential, files[1:], &source, nil); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("retry without a direct file = %v, want invalid input", err)
	}
	queued := agenttest.QueueTest(t, s, chat.ID)
	if len(queued.Messages) != 1 || queued.Messages[0].Text != text {
		t.Fatalf("queued channel message = %+v", queued)
	}
	rows, err := s.DB.Message.Query().Where(chatlog.MessageBatchRows(queued.Messages[0].ID)).Order(message.ByID()).All(ctx)
	if err != nil || len(rows) != 3 {
		t.Fatalf("channel batch = %+v, %v", rows, err)
	}
	if rows[0].ChannelSource == nil || rows[0].ChannelSource.QuotedText != quote || rows[0].Body != text {
		t.Fatal("the root message lost the first quote or changed the original body")
	}
	attachments, err := chatlog.MessageBatchFiles(ctx, s.DB.Client, chat.ID, rows[0])
	if err != nil {
		t.Fatal(err)
	}
	stored := attachments[rows[0].Key]
	if len(stored) != 2 || stored[0].Quoted || !stored[1].Quoted || stored[1].MIME != "image/png" {
		t.Fatalf("stored attachments = %+v", stored)
	}
	for _, row := range rows[1:] {
		if row.ChannelSource == nil || row.ChannelSource.QuotedText != "" || row.ChannelSource.SenderName != source.SenderName {
			t.Fatal("an attachment row lost the sender or duplicated the quote")
		}
	}
	if _, err := s.Conversations.ChangeQueue(ctx, "one", chat.ID, "", "resume", queued.Version); err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.PromoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	capture := &agenttest.InputImageCapture{Modalities: []string{"text", "image"}}
	s.Model = capture
	j := agenttest.NextJob(t, s, chat.ID)
	capture.Reply = func(_ context.Context, call model.Call, _ int) (model.StreamResponse, error) {
		user := agenttest.PromptLayerText(call, model.MessageRoleUser)
		agenttest.RequirePromptText(t, user, "Replying to the following message:\n"+quote+"\n\n"+text,
			"\nAttachment: "+chatlog.InputAttachmentURI(stored[0])+"\nAttachments from the quoted message:\nAttachment: "+chatlog.InputAttachmentURI(stored[1]))
		if strings.Count(user, quote) != 1 || strings.Contains(user, retriedSource.QuotedText) {
			t.Error("the model received a duplicate or modified quote")
		}
		pictures := agenttest.ImageParts(call.Prompt)
		if len(pictures) != 1 || pictures[0].Filename != stored[1].Name || len(pictures[0].Data) == 0 {
			t.Errorf("model inputs contain %d images, want the quoted image", len(pictures))
		}
		return agenttest.ResidentTextStream(""), nil
	}
	if err := s.Execution.Execute(ctx, j, s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
		t.Fatal(err)
	}
	if len(capture.Calls) != 1 {
		t.Fatalf("model calls = %d, want one", len(capture.Calls))
	}
}

func TestResidentImageAttachmentsResumeAndSteer(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/\u6062\u590d.png", "/\u6e20\u9053.png", "/\u8865\u5145.png", "/\u6392\u961f.png"} {
		agenttest.WriteInputImage(t, s, path, image.Pt(7, 6))
	}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Paths: []string{"/\u6062\u590d.png"}, Mode: "steer"}); err != nil {
		t.Fatal(err)
	}
	const binding = "image-test-telegram"
	if err := s.DB.ChannelBinding.Create().SetID(binding).SetAccountID("one").SetPlatform("telegram").
		SetPeer("peer").SetCredential([]byte{1}).SetCredentialHash("hash").SetEnabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	channelFiles := []chatlog.MessageAttachment{{Path: "/\u6e20\u9053.png", Name: "\u6e20\u9053.png", MIME: "image/png"}}
	if _, err := s.Conversations.SendChannel(ctx, "one", chat.ID, "View image", "resume-channel-image", binding, "reply", []byte{1}, channelFiles, nil, nil); err != nil {
		t.Fatal(err)
	}
	j := agenttest.NextJob(t, s, chat.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("begin: %v", err)
	}
	if inputs, err := s.Execution.Receive(ctx, j, state); err != nil || len(inputs) != 2 {
		t.Fatalf("initial receive = %d inputs, %v", len(inputs), err)
	}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Paths: []string{"/\u6392\u961f.png"}, Mode: "queue"}); err != nil {
		t.Fatal(err)
	}
	capture := &agenttest.InputImageCapture{Modalities: []string{"text", "image"}}
	capture.Reply = func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
		var names []string
		for _, image := range agenttest.ImageParts(call.Prompt) {
			names = append(names, image.Filename)
		}
		want := [][]string{{"\u6062\u590d.png", "\u6e20\u9053.png"}, {"\u6062\u590d.png", "\u6e20\u9053.png", "\u8865\u5145.png"}, {"\u6392\u961f.png"}}
		if step > len(want) || !slices.Equal(names, want[step-1]) {
			t.Fatalf("unexpected images in model call %d: %v", step, names)
		}
		if step == 1 {
			if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Paths: []string{"/\u8865\u5145.png"}, Mode: "steer"}); err != nil {
				t.Fatal(err)
			}
			return agenttest.KnowledgeFixtureCall(t, "pwd", map[string]any{}), nil
		}
		return agenttest.ResidentTextStream(""), nil
	}
	s.Model = capture
	if err := s.Execution.Execute(ctx, j, s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
		t.Fatal(err)
	}
	if len(capture.Calls) != 2 {
		t.Fatalf("expected two model calls, got %d", len(capture.Calls))
	}
	agenttest.RequireNoPersistedInputImages(t, s, j.Turn)
	if err := s.Conversations.PromoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	queued := agenttest.NextJob(t, s, chat.ID)
	if err := s.Execution.Execute(ctx, queued, s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
		t.Fatal(err)
	}
	if len(capture.Calls) != 3 {
		t.Fatalf("the promoted message did not reach the model, got %d calls", len(capture.Calls))
	}
	agenttest.RequireNoPersistedInputImages(t, s, queued.Turn)
}

func TestInputImageFallbackPreservesAttachmentPaths(t *testing.T) {
	for _, test := range []struct {
		name       string
		modalities []string
		wantImages int
	}{
		{name: "image model", modalities: []string{"text", "image"}, wantImages: 1},
		{name: "text-only model", modalities: []string{"text"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			s := agenttest.New(t)
			capture := &agenttest.InputImageCapture{Modalities: test.modalities}
			capture.Reply = func(context.Context, model.Call, int) (model.StreamResponse, error) {
				return agenttest.ResidentTextStream("Finished"), nil
			}
			s.Model = capture
			chat := agenttest.OrdinaryTest(t, s)
			agenttest.WriteInputImage(t, s, "/valid.png", image.Pt(8, 6))
			agenttest.WriteInputImage(t, s, "/removed.png", image.Pt(8, 6))
			for path, data := range map[string][]byte{
				"/broken.png": []byte("\x89PNG\r\n\x1a\ntruncated"),
				"/notes.txt":  []byte("Notes"),
			} {
				if err := s.Blobs.Write(ctx, "one", path, data, 0600, false, false); err != nil {
					t.Fatal(err)
				}
			}
			sent, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{
				Text: "Inspect attachments", Paths: []string{"/valid.png", "/broken.png", "/notes.txt", "/removed.png"}, Mode: "steer",
			})
			if err != nil {
				t.Fatal(err)
			}

			if err := s.Blobs.Remove(ctx, "one", "/removed.png", false); err != nil {
				t.Fatal(err)
			}
			if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			if len(capture.Calls) != 1 {
				t.Fatalf("expected one model call, got %d", len(capture.Calls))
			}
			call := capture.Calls[0]
			if files := agenttest.ImageParts(call.Prompt); len(files) != test.wantImages || len(files) != 0 && files[0].Filename != "valid.png" {
				t.Fatalf("expected %d valid image parts, got %d", test.wantImages, len(files))
			}
			user := agenttest.PromptLayerText(call, model.MessageRoleUser)
			for i := range 4 {
				uri := agentfs.Target{Scheme: "local", Path: agenttest.SubmittedFilePath(t, s, sent.MessageID, i)}
				agenttest.RequirePromptText(t, user, "Attachment: "+uri.String())
			}
			agenttest.RequirePromptText(t, user, "The file is unavailable.")
			if test.wantImages == 0 {
				agenttest.RequirePromptText(t, user, "The current model does not accept image inputs.")
			} else {
				agenttest.RequirePromptText(t, user, "The file could not be decoded as a supported static image.")
			}
			agenttest.RequireNoPersistedInputImages(t, s, sent.TurnID)
		})
	}
}

func TestInputImageOverContextBudgetKeepsItsPath(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	agenttest.WriteInputImage(t, s, "/over-budget.png", image.Pt(8, 6))
	sent, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Paths: []string{"/over-budget.png"}, Mode: "steer"})
	if err != nil {
		t.Fatal(err)
	}
	j := agenttest.NextJob(t, s, chat.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	language := &agenttest.InputImageCapture{Modalities: []string{"text", "image"}, Window: 5_000}
	messages, sentImages, err := s.Images.AttachInputImages(ctx, j, imagelimits.ForModel(language), prompting.Request{}, state.History, nil)
	if err != nil || sentImages || len(agenttest.ImageParts(messages)) != 0 {
		t.Fatalf("sent image despite model context budget: %t, %v", sentImages, err)
	}
	uri := agentfs.Target{Scheme: "local", Path: agenttest.SubmittedFilePath(t, s, sent.MessageID, 0)}
	agenttest.RequirePromptText(t, agenttest.PromptLayerText(model.Call{Prompt: messages}, model.MessageRoleUser),
		"Attachment: "+uri.String(), "The image exceeds the remaining model request budget.")
}

func TestInputImagesUseSelectedModelLimits(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	paths := []string{"/first.png", "/second.png"}
	for _, path := range paths {
		agenttest.WriteInputImage(t, s, path, image.Pt(16, 8))
	}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Paths: paths, Mode: "steer"}); err != nil {
		t.Fatal(err)
	}
	j := agenttest.NextJob(t, s, chat.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	agenttest.UseModelCatalog(t, s,
		relay.Model{ID: "small", InternalEnabled: true, Modalities: []string{"image"},
			Limits: runtimesettings.ModelLimits{InputImages: 1, ImageOutputPixels: 8, ImageEdge: 6}},
		relay.Model{ID: "medium", InternalEnabled: true, Modalities: []string{"image"},
			Limits: runtimesettings.ModelLimits{ImageEdge: 6}},
		relay.Model{ID: "large", InternalEnabled: true, Modalities: []string{"image"}},
	)
	for _, tc := range []struct {
		alias string
		count int
		size  image.Point
	}{
		{"small", 1, image.Pt(4, 2)},
		{"medium", 2, image.Pt(6, 3)},
		{"large", 2, image.Pt(16, 8)},
	} {
		language, err := s.ResolveModel(ctx, "one", tc.alias, "")
		if err != nil {
			t.Fatal(err)
		}
		messages, _, err := s.Images.AttachInputImages(ctx, j, imagelimits.ForModel(language), prompting.Request{}, state.History, nil)
		parts := agenttest.ImageParts(messages)
		if err != nil || len(parts) != tc.count {
			t.Fatalf("%s delivered %d images: %v", tc.alias, len(parts), err)
		}
		for _, part := range parts {
			config, _, err := image.DecodeConfig(bytes.NewReader(part.Data))
			if err != nil || image.Pt(config.Width, config.Height) != tc.size {
				t.Fatalf("%s image %dx%d, want %v: %v", tc.alias, config.Width, config.Height, tc.size, err)
			}
		}
	}
}

func TestInputImageReadBeyondFirstBatch(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	paths := make([]string, 33)
	for i := range paths {
		paths[i] = fmt.Sprintf("/image-%02d.png", i+1)
		agenttest.WriteInputImage(t, s, paths[i], image.Pt(i+1, 2))
	}
	sent, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "Check every image", Paths: paths, Mode: "steer"})
	if err != nil {
		t.Fatal(err)
	}
	late := chatlog.InputAttachmentURI(chatlog.MessageAttachment{Path: agenttest.SubmittedFilePath(t, s, sent.MessageID, 32)})
	language := &agenttest.InputImageCapture{Modalities: []string{"text", "image"}}
	language.Reply = func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		parts := agenttest.ImageParts(call.Prompt)
		if len(parts) != 32 {
			t.Fatalf("step %d delivered %d images", step, len(parts))
		}
		omitted := "Image attachment " + late + " was omitted."
		text := agenttest.PromptLayerText(call, model.MessageRoleUser)
		if step == 1 {
			agenttest.RequirePromptText(t, text, omitted, "view")
			return agenttest.KnowledgeFixtureCall(t, redaction.ImageViewToolName, map[string]any{"path": late}), nil
		}
		if step != 2 || strings.Contains(text, omitted) {
			t.Fatalf("unexpected step %d or misleading omission", step)
		}
		count := 0
		for _, part := range parts {
			config, err := png.DecodeConfig(bytes.NewReader(part.Data))
			if err != nil {
				t.Fatal(err)
			}
			if config.Width == 33 {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("last image delivered %d times", count)
		}
		return agenttest.ResidentTextStream("Checked"), nil
	}
	s.Model = language
	if err = s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil || len(language.Calls) != 2 {
		t.Fatalf("calls=%d error=%v", len(language.Calls), err)
	}
	agenttest.RequireNoPersistedInputImages(t, s, sent.TurnID)
}

func TestInputImagePixelOverrides(t *testing.T) {
	limits := imagelimits.ForModel(nil)
	limits.ImageOutputPixels, limits.ImageEdge = 16, 5
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 12, 10))); err != nil {
		t.Fatal(err)
	}
	view, err := limits.Normalize(buf.Bytes(), "preview.png", int64(buf.Len()), 120)
	if err != nil || view.Width*view.Height > 16 || max(view.Width, view.Height) > 5 {
		t.Fatalf("image %dx%d: %v", view.Width, view.Height, err)
	}
	if _, err := limits.Normalize(buf.Bytes(), "preview.png", int64(buf.Len()), 119); err == nil {
		t.Fatal("oversize source decoded")
	}
}

func TestInputImageAnimatedPreviewPreservesSource(t *testing.T) {
	frame := image.NewPaletted(image.Rect(0, 0, 32, 24), color.Palette{color.White, color.Black})
	second := image.NewPaletted(frame.Rect, frame.Palette)
	second.SetColorIndex(1, 1, 1)
	var gifData, webpData bytes.Buffer
	if err := gif.EncodeAll(&gifData, &gif.GIF{Image: []*image.Paletted{frame, second}, Delay: []int{1, 1}}); err != nil {
		t.Fatal(err)
	}
	if err := nativewebp.EncodeAll(&webpData, &nativewebp.Animation{
		Images: []image.Image{frame, second}, Durations: []uint{10, 10}, Disposals: []uint{0, 0},
	}, nil); err != nil {
		t.Fatal(err)
	}
	for mime, source := range map[string][]byte{"image/gif": gifData.Bytes(), "image/webp": webpData.Bytes()} {
		original := bytes.Clone(source)
		view, err := imagelimits.ForModel(nil).Normalize(source, "", int64(len(source)), runtimesettings.DefaultLimits().ImagePixels)
		if err != nil || view.Width != 32 || view.Height != 24 || !bytes.Equal(original, source) {
			t.Fatalf("%s preview: %dx%d, %v", mime, view.Width, view.Height, err)
		}
	}
}
