package tools

import (
	"context"
	"net/http"
	"path"
	"strings"

	"clara/internal/agent/prompts"
	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/internal/channel/wire"
	"clara/pkg/tool"
	"clara/pkg/util/id"
)

var (
	fileSendDescription = prompts.MustRender("tool-file_send", nil)
	fileLinkLabel       = strings.NewReplacer(
		`\`, `\\`, `[`, `\[`, `]`, `\]`, `*`, `\*`, `_`, `\_`, "`", "\\`", `~`, `\~`,
		`<`, `\<`, `>`, `\>`, `&`, `\&`, "\r", " ", "\n", " ",
	)
)

type Attachment struct {
	Key, Path, Name, MIME, Revision string
	Type                            wire.AttachmentType
}

func FileSend(namespace agentfs.Namespace, cwd func() string, publish func(context.Context, Attachment) (string, error)) tool.Tool {
	return tool.Func(tool.Definition{Name: "file_send", OutputSchema: tool.TextSchema(), Description: fileSendDescription, Effects: []tool.Effect{tool.EffectState}},
		func(ctx context.Context, in struct {
			Path string              `json:"path"`
			Type wire.AttachmentType `json:"type,omitempty" enum:"file,sticker" description:"Use sticker to display an image as a sticker in this message."`
		}) (tool.Result, error) {
			if in.Type != "" && in.Type != wire.AttachmentFile && in.Type != wire.AttachmentSticker {
				return tool.ErrorResult("type must be file or sticker"), nil
			}
			target, err := agentfs.ResolveWorkspace(in.Path, cwd(), namespace.Root)
			if err != nil || target.Scheme != "local" || target.Path == "/" {
				return tool.ErrorResult("path must name a local workspace file"), nil
			}
			content, err := namespace.DownloadMetadata(ctx, target.Path)
			if err != nil {
				return tool.Result{}, err
			}
			prefix, err := namespace.Store.ReadScanRange(ctx, content, 0, 512)
			if err != nil {
				return tool.Result{}, err
			}
			if in.Type == wire.AttachmentSticker && blob.FileKind(prefix) != "image" {
				return tool.ErrorResult("A sticker requires an image file."), nil
			}
			file := Attachment{
				Key: id.New("file"), Path: target.Path, Name: path.Base(target.Path),
				MIME: http.DetectContentType(prefix), Type: in.Type, Revision: content.Revision,
			}
			if _, relative, shared := agentfs.SharedPath(target.Path); shared && relative == "/" {
				file.Name = path.Base(content.Path)
			}
			name, err := publish(ctx, file)
			if err != nil {
				return tool.Result{}, err
			}
			label := "File attached"
			if file.Type == wire.AttachmentSticker {
				label = "Sticker attached"
			}
			return tool.TextResult(label + ": [" + fileLinkLabel.Replace(name) + "](attachment:" + file.Key + ")"), nil
		})
}
