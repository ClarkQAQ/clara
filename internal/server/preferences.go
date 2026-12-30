package server

import (
	"context"
	"errors"

	"clara/internal/agent/host"
	"clara/internal/agent/preferences"
	"clara/internal/agent/projects"
	"clara/internal/agent/suggestions"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
)

// Account settings also work on an API server without Agent workers.
func (s *Server) accountPreferences() *preferences.Service {
	if s.Agents != nil {
		return s.Agents.Preferences
	}
	stored := &suggestions.Service{Persistence: &host.Persistence{DB: s.Auth.DB}}
	return &preferences.Service{DB: s.Auth.DB, ClearSuggestions: stored.Clear}
}

func (s *Server) preferenceError(ctx context.Context, err error) error {
	if errors.Is(err, preferences.ErrConflict) || errors.Is(err, projects.ErrSidebarConflict) {
		return connectError(connect.CodeAborted, err)
	}
	if errors.Is(err, preferences.ErrInvalid) || errors.Is(err, projects.ErrProjectSettingsInvalid) {
		return connectError(connect.CodeInvalidArgument, preferences.ErrInvalid)
	}
	return s.rpcError(ctx, err)
}

func (s *Server) UpdateComposerSettings(ctx context.Context, req *connect.Request[v1.UpdateComposerSettingsRequest]) (*connect.Response[v1.UpdateComposerSettingsResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.accountPreferences().Save(ctx, account.ID, req.Msg.Version, req.Msg.Composer)
	return response(&v1.UpdateComposerSettingsResponse{Preferences: result}, s.preferenceError(ctx, err))
}

func (s *Server) GetPreferences(ctx context.Context, req *connect.Request[v1.GetPreferencesRequest]) (*connect.Response[v1.GetPreferencesResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.accountPreferences().Read(ctx, account.ID)
	return response(&v1.GetPreferencesResponse{Preferences: result}, s.preferenceError(ctx, err))
}

func (s *Server) UpdateChatFolder(ctx context.Context, req *connect.Request[v1.UpdateChatFolderRequest]) (*connect.Response[v1.UpdateChatFolderResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.accountPreferences().SetChatFolder(ctx, account.ID, req.Msg.Version, req.Msg.FolderId)
	return response(&v1.UpdateChatFolderResponse{Preferences: result}, s.preferenceError(ctx, err))
}

func (s *Server) UpdateLocale(ctx context.Context, req *connect.Request[v1.UpdateLocaleRequest]) (*connect.Response[v1.UpdateLocaleResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.accountPreferences().SetLocale(ctx, account.ID, req.Msg.Version, req.Msg.Locale)
	return response(&v1.UpdateLocaleResponse{Preferences: result}, s.preferenceError(ctx, err))
}

func (s *Server) UpdateTimezone(ctx context.Context, req *connect.Request[v1.UpdateTimezoneRequest]) (*connect.Response[v1.UpdateTimezoneResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.accountPreferences().SetTimezone(ctx, account.ID, req.Msg.Version, req.Msg.Timezone)
	return response(&v1.UpdateTimezoneResponse{Preferences: result}, s.preferenceError(ctx, err))
}

func (s *Server) UpdateAppearance(ctx context.Context, req *connect.Request[v1.UpdateAppearanceRequest]) (*connect.Response[v1.UpdateAppearanceResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.accountPreferences().Save(ctx, account.ID, req.Msg.Version, req.Msg.Appearance)
	return response(&v1.UpdateAppearanceResponse{Preferences: result}, s.preferenceError(ctx, err))
}

func (s *Server) UpdateSidebarSettings(ctx context.Context, req *connect.Request[v1.UpdateSidebarSettingsRequest]) (*connect.Response[v1.UpdateSidebarSettingsResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.accountPreferences().Save(ctx, account.ID, req.Msg.Version, req.Msg.Sidebar)
	return response(&v1.UpdateSidebarSettingsResponse{Preferences: result}, s.preferenceError(ctx, err))
}
