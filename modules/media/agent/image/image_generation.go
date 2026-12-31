package image

import (
	"context"
	"errors"

	ent "clara/ent/cloud"
	"clara/internal/selected/channels/cloud/tools"
	runevents "clara/internal/selected/chat/cloud/events"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/tool"
	"clara/pkg/tool/media"
	"clara/pkg/tool/sdcpp"
)

func (s *Service) GenerateImage(ctx context.Context, account string, in media.ImageInput, reference []byte) ([]byte, error) {
	channel, err := s.ToolChannels.Resolve(ctx, account, toolchannel.Image)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, channel.EffectiveLimits().ImageTimeout)
	defer cancel()
	return s.generate(ctx, account, channel, in, reference)
}

func (s *Service) generate(ctx context.Context, account string, channel toolchannel.Channel, in media.ImageInput, reference []byte) ([]byte, error) {
	charge, err := s.ToolChannels.Start(ctx, account, channel, toolchannel.Image)
	if err != nil {
		return nil, err
	}
	client := sdcpp.Client{Endpoint: channel.Endpoint, Model: channel.Model, Key: channel.Secret}
	data, err := client.Generate(ctx, in.Prompt, in.Size, reference)
	var quantity int64
	if err == nil {
		quantity = 1
	}
	return data, errors.Join(err, charge.Finish(ctx, quantity, err))
}

func (s *Service) ImageTool(j turnstate.Job, cwd func() string) tool.Tool {
	return tool.ManagedTimeout(tool.WithTimeout(media.Image(func(ctx context.Context, in media.ImageInput) (string, error) {
		channel, err := s.ToolChannels.Resolve(ctx, j.Account, toolchannel.Image)
		if err != nil {
			return "", err
		}
		ctx, cancel := context.WithTimeout(ctx, channel.EffectiveLimits().ImageTimeout)
		defer cancel()
		var reference []byte
		if in.Path != "" {
			files := s.Workspace.RunWorkspaceFiles(j, cwd)
			input, err := files.ReadFileSource(ctx, in.Path, s.Blobs.FileLimit("image"))
			if err != nil {
				return "", err
			}
			reference = input.Data
			if len(reference) == 0 {
				return "", errors.New("empty image reference")
			}
		}
		data, err := s.generate(ctx, j.Account, channel, in, reference)
		if err != nil {
			return "", err
		}
		file, err := s.Blobs.CreateChatOutput(ctx, j.Account, j.Conversation, "image.png", data, func(tx *ent.Tx, _ blob.ChatFile) error {
			if _, err := runevents.LockOwnedConversation(ctx, s.DB, tx, j.Account, j.Conversation); err != nil {
				return err
			}
			if j.Turn == "" {
				return nil
			}
			return EnsureFileSendRunning(ctx, tx, j.Conversation, j.Turn)
		})
		if err != nil {
			return "", err
		}
		return (agentfs.Target{Scheme: "local", Path: file.Path}).String(), nil
	}), j.ImageTimeout))
}
