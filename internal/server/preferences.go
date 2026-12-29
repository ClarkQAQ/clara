package server

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/accountpreference"
	"clara/internal/agent"
	"clara/internal/apperror"
	"clara/internal/blob"
	"clara/internal/i18n"
	v1 "clara/internal/rpc/cloud/v1"
	store "clara/internal/store/cloud"
	"clara/pkg/util/localtime"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

var errPreferencesConflict = apperror.New("preferences_conflict", "Settings were updated on another device. Reload them and try again")
var errPreferencesInvalid = apperror.New("preferences_invalid", "The settings format or value is invalid")
var colorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func (s *Server) preferenceError(ctx context.Context, err error) error {
	if errors.Is(err, errPreferencesConflict) || errors.Is(err, agent.ErrSidebarConflict) {
		return connectError(connect.CodeAborted, err)
	}
	if errors.Is(err, errPreferencesInvalid) || errors.Is(err, agent.ErrProjectSettingsInvalid) {
		return connectError(connect.CodeInvalidArgument, errPreferencesInvalid)
	}
	return s.rpcError(ctx, err)
}

func validAppearance(a *v1.AppearanceSettings) bool {
	if a == nil || !slices.Contains([]string{"dark", "light", "system"}, a.Mode) || !slices.Contains([]string{"system", "on", "off"}, a.ReducedMotion) || !slices.Contains([]string{"color", "sign"}, a.DiffStyle) {
		return false
	}
	for _, p := range []*v1.AppearanceProfile{a.Shared, a.Light, a.Dark} {
		if p == nil || !slices.Contains([]string{"clara", "neutral", "paper"}, p.Preset) || (!colorPattern.MatchString(p.Accent) && !slices.Contains([]string{"gray", "blue", "yellow", "pink", "lime", "purple"}, p.Accent)) {
			return false
		}
		if p.InterfaceSize < 12 || p.InterfaceSize > 20 || p.ContentSize < 12 || p.ContentSize > 24 || p.CodeSize < 10 || p.CodeSize > 20 || p.Contrast < 0 || p.Contrast > 100 {
			return false
		}
		for _, c := range []string{p.LightBackground, p.LightForeground, p.DarkBackground, p.DarkForeground} {
			if c != "" && !colorPattern.MatchString(c) {
				return false
			}
		}
	}
	return true
}

func readPreferences(ctx context.Context, client *ent.Client, account string) (*v1.Preferences, error) {
	row, err := client.AccountPreference.Query().Where(accountpreference.AccountIDEQ(account)).Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return nil, err
	}
	result := &v1.Preferences{Timezone: store.AccountTimezoneName(row), ChatFolderPath: blob.DefaultChatFolder}
	if row == nil {
		return result, nil
	}
	result.AppearanceVersion, result.SidebarVersion, result.ComposerVersion = row.AppearanceVersion, row.SidebarVersion, row.ComposerVersion
	result.DeleteConversationFiles = row.DeleteConversationFiles
	result.ChatFolderVersion = row.ChatFolderVersion
	if row.ChatFolderID != "" {
		folder, err := blob.ChatFolder(ctx, client, account, row.ChatFolderID)
		if err != nil {
			return nil, err
		}
		if folder != nil {
			result.ChatFolderId = folder.PublicID
			result.ChatFolderPath = strings.ToValidUTF8(string(folder.Path), "\uFFFD")
		}
	}
	result.TimezoneVersion = row.CalendarVersion
	result.Locale, result.LocaleVersion = row.Locale, row.LocaleVersion
	if len(row.Appearance) > 0 && string(row.Appearance) != "null" {
		result.Appearance = &v1.AppearanceSettings{}
		if err = protojson.Unmarshal(row.Appearance, result.Appearance); err != nil {
			return nil, err
		}
	}
	result.Sidebar, err = decodeSidebarSettings(row.Sidebar)
	if err != nil {
		return nil, err
	}
	if len(row.Composer) > 0 && string(row.Composer) != "null" {
		result.Composer = &v1.ComposerSettings{}
		// Account preferences store protobuf JSON names, not field numbers.
		raw := bytes.Replace(row.Composer, []byte(`"showUltraMode"`), []byte(`"showSwarmMode"`), 1)
		raw = bytes.Replace(raw, []byte(`"show_ultra_mode"`), []byte(`"show_swarm_mode"`), 1)
		// Stored settings can still include retired fields such as toolGroups.
		decoder := protojson.UnmarshalOptions{DiscardUnknown: true}
		if err := decoder.Unmarshal(raw, result.Composer); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func decodeSidebarSettings(raw []byte) (*v1.SidebarSettings, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	settings := &v1.SidebarSettings{}
	return settings, protojson.Unmarshal(raw, settings)
}

func (s *Server) UpdateComposerSettings(ctx context.Context, req *connect.Request[v1.UpdateComposerSettingsRequest]) (*connect.Response[v1.UpdateComposerSettingsResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if req.Msg.Composer == nil || !slices.Contains([]string{"steer", "queue"}, req.Msg.Composer.FollowupMode) {
		return nil, s.preferenceError(ctx, errPreferencesInvalid)
	}
	result, err := s.savePreference(ctx, account.ID, "composer", req.Msg.Version, req.Msg.Composer)
	return response(&v1.UpdateComposerSettingsResponse{Preferences: result}, err)
}

func (s *Server) GetPreferences(ctx context.Context, req *connect.Request[v1.GetPreferencesRequest]) (*connect.Response[v1.GetPreferencesResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := readPreferences(ctx, s.Auth.DB.Client, account.ID)
	return response(&v1.GetPreferencesResponse{Preferences: result}, s.preferenceError(ctx, err))
}

func (s *Server) UpdateChatFolder(ctx context.Context, req *connect.Request[v1.UpdateChatFolderRequest]) (*connect.Response[v1.UpdateChatFolderResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.updatePreference(ctx, account.ID, func(tx *ent.Tx, update *ent.AccountPreferenceUpdate) error {
		id := req.Msg.FolderId
		folder, err := blob.ChatFolder(ctx, tx.Client(), account.ID, id)
		if err != nil {
			return err
		}
		if folder != nil {
			id = folder.PublicID
		} else if id != "" {
			return errPreferencesInvalid
		}
		update.Where(accountpreference.ChatFolderVersionEQ(req.Msg.Version)).SetChatFolderID(id).AddChatFolderVersion(1)
		return nil
	})
	return response(&v1.UpdateChatFolderResponse{Preferences: result}, err)
}

func (s *Server) UpdateLocale(ctx context.Context, req *connect.Request[v1.UpdateLocaleRequest]) (*connect.Response[v1.UpdateLocaleResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	locale := req.Msg.Locale
	if locale != "" && locale != i18n.English && locale != i18n.SimplifiedChinese {
		return nil, s.preferenceError(ctx, errPreferencesInvalid)
	}
	result, err := s.updatePreference(ctx, account.ID, func(_ *ent.Tx, update *ent.AccountPreferenceUpdate) error {
		update.Where(accountpreference.LocaleVersionEQ(req.Msg.Version)).SetLocale(locale).AddLocaleVersion(1)
		return nil
	})
	return response(&v1.UpdateLocaleResponse{Preferences: result}, err)
}

func (s *Server) UpdateTimezone(ctx context.Context, req *connect.Request[v1.UpdateTimezoneRequest]) (*connect.Response[v1.UpdateTimezoneResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if _, err := localtime.Load(req.Msg.Timezone); err != nil {
		return nil, s.preferenceError(ctx, errPreferencesInvalid)
	}
	result, err := s.updatePreference(ctx, account.ID, func(_ *ent.Tx, update *ent.AccountPreferenceUpdate) error {
		update.Where(accountpreference.CalendarVersionEQ(req.Msg.Version)).SetCalendarTimezone(req.Msg.Timezone).AddCalendarVersion(1)
		return nil
	})
	return response(&v1.UpdateTimezoneResponse{Preferences: result}, err)
}

func (s *Server) updatePreference(ctx context.Context, account string, apply func(*ent.Tx, *ent.AccountPreferenceUpdate) error) (*v1.Preferences, error) {
	var result *v1.Preferences
	err := s.Auth.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.Auth.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		if err := tx.AccountPreference.Create().SetAccountID(account).
			OnConflictColumns(accountpreference.FieldAccountID).Ignore().Exec(ctx); err != nil {
			return err
		}
		update := tx.AccountPreference.Update().Where(accountpreference.AccountIDEQ(account))
		if err := apply(tx, update); err != nil {
			return err
		}
		count, err := update.Save(ctx)
		if err != nil {
			return err
		}
		if count != 1 {
			return errPreferencesConflict
		}
		result, err = readPreferences(ctx, tx.Client(), account)
		return err
	})
	return result, s.preferenceError(ctx, err)
}

func (s *Server) savePreference(ctx context.Context, account, field string, version int64, value proto.Message) (*v1.Preferences, error) {
	return s.updatePreference(ctx, account, func(tx *ent.Tx, update *ent.AccountPreferenceUpdate) error {
		saved := value
		if composer, ok := value.(*v1.ComposerSettings); ok {
			current, err := readPreferences(ctx, tx.Client(), account)
			if err != nil {
				return err
			}
			if current.ComposerVersion != version {
				return errPreferencesConflict
			}
			if composer.PromptSuggestions != nil && !composer.GetPromptSuggestions() &&
				(current.Composer == nil || current.Composer.PromptSuggestions == nil || current.Composer.GetPromptSuggestions()) {
				if err := s.Agents.ClearPromptSuggestions(ctx, tx, account); err != nil {
					return err
				}
			}
			if current.Composer != nil {
				proto.Merge(current.Composer, composer)
				saved = current.Composer
			}
		}
		raw, err := protojson.Marshal(saved)
		if err != nil {
			return err
		}
		switch field {
		case "appearance":
			update.Where(accountpreference.AppearanceVersionEQ(version)).SetAppearance(raw).AddAppearanceVersion(1)
		case "sidebar":
			update.Where(accountpreference.SidebarVersionEQ(version)).SetSidebar(raw).AddSidebarVersion(1)
			s.Auth.DB.NotifyAccountActivityAfterCommit(tx, account)
		case "composer":
			update.Where(accountpreference.ComposerVersionEQ(version)).SetComposer(raw).AddComposerVersion(1)
			s.Auth.DB.NotifyAccountActivityAfterCommit(tx, account)
		default:
			return errPreferencesInvalid
		}
		return nil
	})
}

func (s *Server) UpdateAppearance(ctx context.Context, req *connect.Request[v1.UpdateAppearanceRequest]) (*connect.Response[v1.UpdateAppearanceResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if !validAppearance(req.Msg.Appearance) {
		return nil, s.preferenceError(ctx, errPreferencesInvalid)
	}
	result, err := s.savePreference(ctx, account.ID, "appearance", req.Msg.Version, req.Msg.Appearance)
	return response(&v1.UpdateAppearanceResponse{Preferences: result}, err)
}

func (s *Server) UpdateSidebarSettings(ctx context.Context, req *connect.Request[v1.UpdateSidebarSettingsRequest]) (*connect.Response[v1.UpdateSidebarSettingsResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if req.Msg.Sidebar == nil || !slices.Contains([]string{"updated", "manual"}, req.Msg.Sidebar.Sort) ||
		!slices.Contains([]string{"", "all", "ordinary", "project"}, req.Msg.Sidebar.ChatType) {
		return nil, s.preferenceError(ctx, errPreferencesInvalid)
	}
	result, err := s.savePreference(ctx, account.ID, "sidebar", req.Msg.Version, req.Msg.Sidebar)
	return response(&v1.UpdateSidebarSettingsResponse{Preferences: result}, err)
}
