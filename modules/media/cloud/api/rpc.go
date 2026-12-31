package mediaapi

import (
	"context"
	"errors"

	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/cloud/cloud/endpoint"
	"clara/pkg/tool/tts"
	"connectrpc.com/connect"
)

func (s MediaAPI) GetSpeech(ctx context.Context, req *connect.Request[v1.GetSpeechRequest]) (*connect.Response[v1.GetSpeechResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	session, err := s.Agents.Speech.SpeechSession(ctx, account.ID)
	if errors.Is(err, tts.ErrNotConfigured) {
		return connect.NewResponse(&v1.GetSpeechResponse{}), nil
	}
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	selected := session.SelectedAlias(account.SpeechVoice)
	return connect.NewResponse(&v1.GetSpeechResponse{
		Voices: session.Aliases(), Selected: selected, CacheRevision: session.CacheRevision(selected),
	}), nil
}

func (s MediaAPI) SetSpeech(ctx context.Context, req *connect.Request[v1.SetSpeechRequest]) (*connect.Response[v1.SetSpeechResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	session, err := s.Agents.Speech.SpeechSession(ctx, account.ID)
	if err != nil {
		return nil, s.speechError(ctx, err)
	}
	if _, err := session.Resolve(req.Msg.Voice); err != nil {
		return nil, s.RPCError(ctx, host.ErrInvalid)
	}
	err = s.Auth.DB.Account.UpdateOneID(account.ID).SetSpeechVoice(req.Msg.Voice).Exec(ctx)
	return endpoint.Response(&v1.SetSpeechResponse{}, s.RPCError(ctx, err))
}

func (s MediaAPI) SynthesizeSpeech(ctx context.Context, req *connect.Request[v1.SynthesizeSpeechRequest]) (*connect.Response[v1.SynthesizeSpeechResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	path, err := s.Agents.Speech.Synthesize(ctx, account.ID, req.Msg.ConversationId, "", req.Msg.Text)
	return endpoint.Response(&v1.SynthesizeSpeechResponse{Path: path}, s.speechError(ctx, err))
}
