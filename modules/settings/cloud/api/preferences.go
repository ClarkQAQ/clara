package settingsapi

import (
	"context"
	"errors"

	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/projects"
	"clara/internal/selected/chat/cloud/suggestions"
	"clara/internal/selected/cloud/cloud/endpoint"
	"clara/internal/selected/settings/cloud/preferences"
	"connectrpc.com/connect"
)

// Account settings also work on an API server without Agent workers.
func (s SettingsAPI) AccountPreferences() *preferences.Service {
	if s.Agents != nil {
		return s.Agents.Preferences
	}
	stored := &suggestions.Service{Persistence: &host.Persistence{DB: s.Auth.DB}}
	return &preferences.Service{DB: s.Auth.DB, ClearSuggestions: stored.Clear}
}

func (s SettingsAPI) PreferenceError(ctx context.Context, err error) error {
	if errors.Is(err, preferences.ErrConflict) || errors.Is(err, projects.ErrSidebarConflict) {
		return endpoint.ConnectError(connect.CodeAborted, err)
	}
	if errors.Is(err, preferences.ErrInvalid) || errors.Is(err, projects.ErrProjectSettingsInvalid) {
		return endpoint.ConnectError(connect.CodeInvalidArgument, preferences.ErrInvalid)
	}
	return s.RPCError(ctx, err)
}

func (s SettingsAPI) UpdateComposerSettings(ctx context.Context, req *connect.Request[v1.UpdateComposerSettingsRequest]) (*connect.Response[v1.UpdateComposerSettingsResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.AccountPreferences().Save(ctx, account.ID, req.Msg.Version, req.Msg.Composer)
	return endpoint.Response(&v1.UpdateComposerSettingsResponse{Preferences: result}, s.PreferenceError(ctx, err))
}

func (s SettingsAPI) GetPreferences(ctx context.Context, req *connect.Request[v1.GetPreferencesRequest]) (*connect.Response[v1.GetPreferencesResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.AccountPreferences().Read(ctx, account.ID)
	return endpoint.Response(&v1.GetPreferencesResponse{Preferences: result}, s.PreferenceError(ctx, err))
}

func (s SettingsAPI) UpdateChatFolder(ctx context.Context, req *connect.Request[v1.UpdateChatFolderRequest]) (*connect.Response[v1.UpdateChatFolderResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.AccountPreferences().SetChatFolder(ctx, account.ID, req.Msg.Version, req.Msg.FolderId)
	return endpoint.Response(&v1.UpdateChatFolderResponse{Preferences: result}, s.PreferenceError(ctx, err))
}

func (s SettingsAPI) UpdateLocale(ctx context.Context, req *connect.Request[v1.UpdateLocaleRequest]) (*connect.Response[v1.UpdateLocaleResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.AccountPreferences().SetLocale(ctx, account.ID, req.Msg.Version, req.Msg.Locale)
	return endpoint.Response(&v1.UpdateLocaleResponse{Preferences: result}, s.PreferenceError(ctx, err))
}

func (s SettingsAPI) UpdateTimezone(ctx context.Context, req *connect.Request[v1.UpdateTimezoneRequest]) (*connect.Response[v1.UpdateTimezoneResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.AccountPreferences().SetTimezone(ctx, account.ID, req.Msg.Version, req.Msg.Timezone)
	return endpoint.Response(&v1.UpdateTimezoneResponse{Preferences: result}, s.PreferenceError(ctx, err))
}

func (s SettingsAPI) UpdateAppearance(ctx context.Context, req *connect.Request[v1.UpdateAppearanceRequest]) (*connect.Response[v1.UpdateAppearanceResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.AccountPreferences().Save(ctx, account.ID, req.Msg.Version, req.Msg.Appearance)
	return endpoint.Response(&v1.UpdateAppearanceResponse{Preferences: result}, s.PreferenceError(ctx, err))
}

func (s SettingsAPI) UpdateSidebarSettings(ctx context.Context, req *connect.Request[v1.UpdateSidebarSettingsRequest]) (*connect.Response[v1.UpdateSidebarSettingsResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.AccountPreferences().Save(ctx, account.ID, req.Msg.Version, req.Msg.Sidebar)
	return endpoint.Response(&v1.UpdateSidebarSettingsResponse{Preferences: result}, s.PreferenceError(ctx, err))
}
