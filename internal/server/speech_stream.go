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
		return publicConnectError(connect.CodeNotFound, "speech_message_not_found", "No speakable message was found")
	case errors.Is(err, agent.ErrInvalid):
		return publicConnectError(connect.CodeInvalidArgument, "speech_message_invalid", "The message cannot be read aloud")
	case errors.Is(err, speech.ErrNotConfigured):
		return publicConnectError(connect.CodeFailedPrecondition, "speech_not_configured", "The speech service is not configured")
	case errors.Is(err, speech.ErrUnknownVoice):
		return publicConnectError(connect.CodeFailedPrecondition, "speech_voice_unavailable", "The selected voice is unavailable")
	case errors.Is(err, speech.ErrBusy):
		return publicConnectError(connect.CodeResourceExhausted, "speech_busy", "The speech service is busy. Try again later")
	case errors.Is(err, context.Canceled), connect.CodeOf(err) == connect.CodeCanceled:
		return connect.NewError(connect.CodeCanceled, context.Canceled)
	case errors.Is(err, context.DeadlineExceeded), connect.CodeOf(err) == connect.CodeDeadlineExceeded:
		return publicConnectError(connect.CodeDeadlineExceeded, "speech_timeout", "The speech request timed out. Try again")
	case errors.Is(err, speech.ErrUnavailable):
		return publicConnectError(connect.CodeUnavailable, "speech_unavailable", "Speech generation failed. Try again")
	default:
		return s.rpcError(ctx, err)
	}
}
