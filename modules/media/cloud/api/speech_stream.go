package mediaapi

import (
	"context"
	"errors"

	ent "clara/ent/cloud"
	v1 "clara/internal/rpc/cloud/v1"
	billing "clara/internal/selected/billing/cloud"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/cloud/cloud/endpoint"
	"clara/pkg/tool/tts"
	"connectrpc.com/connect"
)

type MediaAPI struct{ *endpoint.Context }

func (s MediaAPI) StreamMessageSpeech(ctx context.Context, req *connect.Request[v1.StreamMessageSpeechRequest], stream *connect.ServerStream[v1.StreamMessageSpeechResponse]) error {
	stream.ResponseHeader().Set("Cache-Control", "no-store")
	stream.ResponseHeader().Set("X-Accel-Buffering", "no")

	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return err
	}
	session, err := s.Agents.Speech.SpeechSession(ctx, account.ID)
	if err != nil {
		return s.speechError(ctx, err)
	}
	voice := session.SelectedAlias(account.SpeechVoice)
	revision := session.CacheRevision(voice)
	started := false
	err = session.StreamMessageSpeech(ctx, req.Msg.GetConversationId(), req.Msg.GetMessageId(), voice,
		func(sampleRate int, pcm []byte, waitForCompletion bool) error {
			frame := &v1.StreamMessageSpeechResponse{Pcm: pcm}
			if !started {
				frame.SampleRate = uint32(sampleRate)
				frame.CacheRevision = revision
				frame.WaitForCompletion = waitForCompletion
				started = true
			}
			return stream.Send(frame)
		})
	return s.speechError(ctx, err)
}

func (s MediaAPI) speechError(ctx context.Context, err error) error {
	switch {
	case err == nil:
		return nil
	case ent.IsNotFound(err):
		return endpoint.PublicConnectError(connect.CodeNotFound, "speech_message_not_found", "No speakable message was found")
	case errors.Is(err, host.ErrInvalid), errors.Is(err, tts.ErrNoText):
		return endpoint.PublicConnectError(connect.CodeInvalidArgument, "speech_message_invalid", "The message cannot be read aloud")
	case errors.Is(err, tts.ErrNotConfigured):
		return endpoint.PublicConnectError(connect.CodeFailedPrecondition, "speech_not_configured", "The speech service is not configured")
	case errors.Is(err, tts.ErrUnknownVoice):
		return endpoint.PublicConnectError(connect.CodeFailedPrecondition, "speech_voice_unavailable", "The selected voice is unavailable")
	case errors.Is(err, billing.ErrInsufficient):
		return endpoint.ConnectError(connect.CodeResourceExhausted, err)
	case errors.Is(err, tts.ErrBusy):
		return endpoint.PublicConnectError(connect.CodeResourceExhausted, "speech_busy", "The speech service is busy. Try again later")
	case errors.Is(err, context.Canceled), connect.CodeOf(err) == connect.CodeCanceled:
		return connect.NewError(connect.CodeCanceled, context.Canceled)
	case errors.Is(err, context.DeadlineExceeded), connect.CodeOf(err) == connect.CodeDeadlineExceeded:
		return endpoint.PublicConnectError(connect.CodeDeadlineExceeded, "speech_timeout", "The speech request timed out. Try again")
	case errors.Is(err, tts.ErrUnavailable):
		return endpoint.PublicConnectError(connect.CodeUnavailable, "speech_unavailable", "Speech generation failed. Try again")
	default:
		return s.RPCError(ctx, err)
	}
}
