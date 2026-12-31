package channel

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"log/slog"
	"strings"
	"testing"
	"time"

	"clara/ent/cloud/message"
	"clara/internal/config"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/demo"
	"clara/internal/selected/channels/cloud/wire"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
	"clara/pkg/model"
)

const telegramQuoteRequest = "Summarize the material I replied to"

type telegramQuoteModel struct {
	demo.Fixture
	inputs chan model.Message
}

func (m telegramQuoteModel) ModelLimits() (int64, int64, []string) {
	return 128_000, 4096, []string{"text", "image"}
}

func (m telegramQuoteModel) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	for _, input := range call.Prompt {
		if input.Role != model.MessageRoleUser || len(input.Content) == 0 {
			continue
		}
		if part, ok := model.AsMessagePart[model.TextPart](input.Content[0]); ok && strings.Contains(part.Text, telegramQuoteRequest) {
			select {
			case m.inputs <- input:
			default:
			}
		}
	}
	return m.Fixture.Stream(ctx, call)
}

func TestTelegramInboundQuoteReachesAgent(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	const owner, peer = "owner", "-1000000000042"
	cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1024,
		SecretsConfigKey: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		TelegramBotToken: "123:" + strings.Repeat("a", 25), TelegramAPIID: 1, TelegramAPIHash: "test-api-hash"}
	database, err := store.Initialize(ctx, store.Config{DataRoot: cfg.DataRoot})
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := testutil.Account(ctx, database, owner, "owner@test.local"); err != nil {
		t.Fatal(err)
	}
	billingfixture.Enable(t, database, 512)
	blobs, err := blob.New(ctx, database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer blobs.Close()
	fixture := telegramQuoteModel{inputs: make(chan model.Message, 1)}
	agents := agent.New(database, blobs, nil, fixture, 1, slog.Default())
	channels, err := New(database, blobs, agents.Conversations, cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	if err := channels.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	code, err := channels.CreatePairing(ctx, owner, "telegram")
	if err != nil {
		t.Fatal(err)
	}
	ignoredQuote := func(context.Context) (wire.InboundQuote, error) {
		t.Error("quote resolved before the route and trigger were accepted")
		return wire.InboundQuote{}, nil
	}
	for _, update := range []wire.Inbound{
		{ID: "mtproto:1", Peer: peer, PairingText: code.Code, Group: true, Directed: true, PairingCommand: true, ResolveQuote: ignoredQuote},
		{ID: "mtproto:2", Peer: peer, Text: "original message", Group: true, ResolveQuote: ignoredQuote},
		{ID: "mtproto:3", Peer: "-99", Text: "unbound group", Group: true, Directed: true, ResolveQuote: ignoredQuote},
	} {
		if err := channels.botInbound(ctx, update); err != nil {
			t.Fatal(err)
		}
	}
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	update := wire.Inbound{
		ID: "mtproto:4", Peer: peer, Text: telegramQuoteRequest, Group: true, Directed: true, ReplyKey: "4",
		Files: []wire.File{{Name: "report.txt", Body: []byte("current report")}},
		ResolveQuote: func(context.Context) (wire.InboundQuote, error) {
			return wire.InboundQuote{Text: "original message", Files: []wire.File{
				{Name: "report.txt", Body: []byte("quoted report")},
				{Name: "image.png", Mime: "image/png", Body: picture.Bytes()},
				{Name: "quota.txt", Body: bytes.Repeat([]byte("q"), 512)},
				{Name: "oversized.txt", Body: bytes.Repeat([]byte("x"), 1025)},
			}}, errors.New("one quoted attachment could not be downloaded")
		},
	}
	if err := channels.botInbound(ctx, update); err != nil {
		t.Fatal(err)
	}
	root, err := database.Message.Query().Where(message.RoleEQ("channel"), message.SendKeyEQ("")).Only(ctx)
	if err != nil || root.Body != telegramQuoteRequest || root.ChannelSource == nil || !strings.HasPrefix(root.ChannelSource.QuotedText, "original message") || !strings.Contains(root.ChannelSource.QuotedText, "1024 bytes") {
		t.Fatalf("unexpected saved input: %+v, %v", root, err)
	}
	rows, err := database.Message.Query().Where(message.SendKeyEQ(root.Key)).Order(message.ByID()).All(ctx)
	if err != nil || len(rows) != 3 {
		t.Fatalf("saved %d attachments, want three: %v", len(rows), err)
	}
	paths := make([]string, 0, len(rows))
	for i, want := range [][]byte{[]byte("current report"), []byte("quoted report"), picture.Bytes()} {
		attachment, err := chatlog.MessageFile(rows[i])
		if err != nil || attachment == nil || attachment.Quoted != (i != 0) {
			t.Fatalf("attachment %d: %+v, %v", i, attachment, err)
		}
		content, err := blobs.ChatFileContent(ctx, owner, attachment.Path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := blobs.ReadDownload(ctx, content)
		if err != nil || !bytes.Equal(body, want) {
			t.Fatalf("attachment %d has unexpected contents: %v", i, err)
		}
		paths = append(paths, (agentfs.Target{Scheme: "local", Path: attachment.Path}).String())
	}
	if paths[0] == paths[1] {
		t.Fatal("the two reports share a storage path")
	}

	done := make(chan struct{})
	go func() { defer close(done); agents.Workers.Run(ctx) }()
	defer func() { cancel(); <-done }()
	select {
	case input := <-fixture.inputs:
		part, _ := model.AsMessagePart[model.TextPart](input.Content[0])
		before, quoted, ok := strings.Cut(part.Text, "Attachments from the quoted message:")
		if !ok || strings.Count(before, "original message") != 1 || !strings.Contains(before, paths[0]) ||
			!strings.Contains(quoted, paths[1]) || !strings.Contains(quoted, paths[2]) || strings.Contains(quoted, paths[0]) {
			t.Fatalf("unexpected model input: %q", part.Text)
		}
		if len(input.Content) != 2 {
			t.Fatalf("model input has %d parts, want text and image", len(input.Content))
		}
		image, ok := model.AsMessagePart[model.FilePart](input.Content[1])
		if !ok || image.MediaType != "image/png" || len(image.Data) == 0 {
			t.Fatal("the quoted image was not included in the model request")
		}
	case <-ctx.Done():
		t.Fatal("missing agent request")
	}
}
