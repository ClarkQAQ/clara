package server

import (
	"context"
	"errors"

	"clara-cloud/ent"
	"clara-cloud/internal/agent"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/speech"
	"connectrpc.com/connect"
)

func (s *Server) StreamMessageSpeech(ctx context.Context, req *connect.Request[v1.StreamMessageSpeechRequest], stream *connect.ServerStream[v1.StreamMessageSpeechResponse]) error {
	stream.ResponseHeader().Set("Cache-Control", "no-store")
	stream.ResponseHeader().Set("X-Accel-Buffering", "no")

	account, err := s.account(ctx, req.Header())
	if err != nil {
		return err
	}
	var client *speech.Client
	if s.Agents != nil {
		client = s.Agents.SpeechClient()
	}
	if !client.Enabled() {
		return s.speechStreamError(ctx, speech.ErrNotConfigured)
	}

	ctx, cancel := context.WithTimeout(ctx, client.Timeout())
	defer cancel()
	voice := client.SelectedAlias(account.SpeechVoice)
	revision := client.CacheRevision(voice)
	started := false
	err = s.Agents.StreamMessageSpeech(ctx, client, account.ID, req.Msg.GetConversationId(), req.Msg.GetMessageId(), voice,
		func(sampleRate int, pcm []byte) error {
			frame := &v1.StreamMessageSpeechResponse{Pcm: pcm}
			if !started {
				frame.SampleRate = uint32(sampleRate)
				frame.CacheRevision = revision
				started = true
			}
			return stream.Send(frame)
		})
	return s.speechStreamError(ctx, err)
}

func (s *Server) speechStreamError(ctx context.Context, err error) error {
	switch {
	case err == nil:
		return nil
	case ent.IsNotFound(err):
		return connect.NewError(connect.CodeNotFound, errors.New("未找到可朗读的消息。"))
	case errors.Is(err, agent.ErrInvalid):
		return connect.NewError(connect.CodeInvalidArgument, errors.New("此消息无法朗读。"))
	case errors.Is(err, speech.ErrNotConfigured):
		return connect.NewError(connect.CodeFailedPrecondition, errors.New("部署尚未配置语音服务。"))
	case errors.Is(err, speech.ErrUnknownVoice):
		return connect.NewError(connect.CodeFailedPrecondition, errors.New("所选语音不可用。"))
	case errors.Is(err, speech.ErrBusy):
		return connect.NewError(connect.CodeResourceExhausted, errors.New("语音服务正忙，请稍后重试。"))
	case errors.Is(err, context.Canceled), connect.CodeOf(err) == connect.CodeCanceled:
		return connect.NewError(connect.CodeCanceled, context.Canceled)
	case errors.Is(err, context.DeadlineExceeded), connect.CodeOf(err) == connect.CodeDeadlineExceeded:
		return connect.NewError(connect.CodeDeadlineExceeded, errors.New("朗读请求超时，请重试。"))
	case errors.Is(err, speech.ErrUnavailable):
		return connect.NewError(connect.CodeUnavailable, errors.New("朗读失败，请重试。"))
	default:
		return s.rpcError(ctx, err)
	}
}
