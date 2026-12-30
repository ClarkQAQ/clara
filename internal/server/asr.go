package server

import (
	"context"
	"errors"

	"clara/internal/apperror"
	"clara/internal/billing"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/toolchannel"
	"clara/pkg/tool/asr"
	"connectrpc.com/connect"
)

func publicASRError(err error) error {
	if err == nil {
		return nil
	}
	for _, item := range []struct {
		cause  error
		reason string
	}{
		{asr.ErrInvalid, "asr_audio_invalid"},
		{asr.ErrTooLarge, "asr_audio_too_large"},
		{asr.ErrTooLong, "asr_audio_too_long"},
		{asr.ErrBusy, "asr_busy"},
		{asr.ErrTimeout, "asr_timeout"},
		{asr.ErrUnavailable, "asr_unavailable"},
	} {
		if errors.Is(err, item.cause) {
			return apperror.Wrap(err, item.reason, item.cause.Error(), nil)
		}
	}
	return err
}

func (s *Server) RecognizeSpeech(ctx context.Context, req *connect.Request[v1.RecognizeSpeechRequest]) (*connect.Response[v1.RecognizeSpeechResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.Agents.Recognition.RecognizeSpeech(ctx, account.ID, req.Msg.Audio)
	err = publicASRError(err)
	switch {
	case err == nil:
		return connect.NewResponse(&v1.RecognizeSpeechResponse{Text: result.Text, DurationMs: result.DurationMS}), nil
	case errors.Is(err, asr.ErrInvalid), errors.Is(err, asr.ErrTooLarge), errors.Is(err, asr.ErrTooLong):
		return nil, connectError(connect.CodeInvalidArgument, err)
	case errors.Is(err, toolchannel.ErrUnavailable):
		return nil, connectError(connect.CodeFailedPrecondition, err)
	case errors.Is(err, billing.ErrInsufficient), errors.Is(err, asr.ErrBusy):
		return nil, connectError(connect.CodeResourceExhausted, err)
	case errors.Is(err, asr.ErrTimeout):
		return nil, connectError(connect.CodeDeadlineExceeded, err)
	case errors.Is(err, asr.ErrUnavailable):
		return nil, connectError(connect.CodeUnavailable, err)
	default:
		return nil, s.rpcError(ctx, err)
	}
}
