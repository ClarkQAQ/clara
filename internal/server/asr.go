package server

import (
	"context"
	"errors"

	"clara/internal/asr"
	"clara/internal/billing"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/toolchannel"
	"connectrpc.com/connect"
)

func (s *Server) RecognizeSpeech(ctx context.Context, req *connect.Request[v1.RecognizeSpeechRequest]) (*connect.Response[v1.RecognizeSpeechResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.Agents.RecognizeSpeech(ctx, account.ID, req.Msg.Audio)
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
