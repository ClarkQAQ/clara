// Package preferences shares account preferences and version checks with the WebUI.
package preferences

import (
	"bytes"
	"context"
	"regexp"
	"slices"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/accountpreference"
	"clara/internal/apperror"
	"clara/internal/i18n"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/util/localtime"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

type Service struct {
	DB               *store.Store
	ClearSuggestions func(context.Context, *ent.Tx, string) error
}

var ErrConflict = apperror.New("preferences_conflict", "Settings were updated on another device. Reload them and try again")
var ErrInvalid = apperror.New("preferences_invalid", "The settings format or value is invalid")
var colorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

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

func (s *Service) Read(ctx context.Context, account string) (*v1.Preferences, error) {
	return read(ctx, s.DB.Client, account)
}

func read(ctx context.Context, client *ent.Client, account string) (*v1.Preferences, error) {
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
	result.Sidebar, err = DecodeSidebar(row.Sidebar)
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

func DecodeSidebar(raw []byte) (*v1.SidebarSettings, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	settings := &v1.SidebarSettings{}
	return settings, protojson.Unmarshal(raw, settings)
}

func (s *Service) update(ctx context.Context, account string, apply func(*ent.Tx, *ent.AccountPreferenceUpdate) error) (*v1.Preferences, error) {
	var result *v1.Preferences
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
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
			return ErrConflict
		}
		result, err = read(ctx, tx.Client(), account)
		return err
	})
	return result, err
}

func (s *Service) SetChatFolder(ctx context.Context, account string, version int64, id string) (*v1.Preferences, error) {
	return s.update(ctx, account, func(tx *ent.Tx, update *ent.AccountPreferenceUpdate) error {
		folder, err := blob.ChatFolder(ctx, tx.Client(), account, id)
		if err != nil {
			return err
		}
		if folder != nil {
			id = folder.PublicID
		} else if id != "" {
			return ErrInvalid
		}
		update.Where(accountpreference.ChatFolderVersionEQ(version)).SetChatFolderID(id).AddChatFolderVersion(1)
		return nil
	})
}

func (s *Service) SetLocale(ctx context.Context, account string, version int64, value string) (*v1.Preferences, error) {
	if value != "" && value != i18n.English && value != i18n.SimplifiedChinese {
		return nil, ErrInvalid
	}
	return s.update(ctx, account, func(_ *ent.Tx, update *ent.AccountPreferenceUpdate) error {
		update.Where(accountpreference.LocaleVersionEQ(version)).SetLocale(value).AddLocaleVersion(1)
		return nil
	})
}

func (s *Service) SetTimezone(ctx context.Context, account string, version int64, value string) (*v1.Preferences, error) {
	if _, err := localtime.Load(value); err != nil {
		return nil, ErrInvalid
	}
	return s.update(ctx, account, func(_ *ent.Tx, update *ent.AccountPreferenceUpdate) error {
		update.Where(accountpreference.CalendarVersionEQ(version)).SetCalendarTimezone(value).AddCalendarVersion(1)
		return nil
	})
}

func (s *Service) Save(ctx context.Context, account string, version int64, value proto.Message) (*v1.Preferences, error) {
	switch v := value.(type) {
	case *v1.AppearanceSettings:
		if !validAppearance(v) {
			return nil, ErrInvalid
		}
	case *v1.SidebarSettings:
		if v == nil || !slices.Contains([]string{"updated", "manual"}, v.Sort) || !slices.Contains([]string{"", "all", "ordinary", "project"}, v.ChatType) {
			return nil, ErrInvalid
		}
	case *v1.ComposerSettings:
		if v == nil || !slices.Contains([]string{"steer", "queue"}, v.FollowupMode) {
			return nil, ErrInvalid
		}
	default:
		return nil, ErrInvalid
	}
	return s.update(ctx, account, func(tx *ent.Tx, update *ent.AccountPreferenceUpdate) error {
		saved := value
		if composer, ok := value.(*v1.ComposerSettings); ok {
			current, err := read(ctx, tx.Client(), account)
			if err != nil {
				return err
			}
			if current.ComposerVersion != version {
				return ErrConflict
			}
			if composer.PromptSuggestions != nil && !composer.GetPromptSuggestions() &&
				(current.Composer == nil || current.Composer.PromptSuggestions == nil || current.Composer.GetPromptSuggestions()) {
				if err := s.ClearSuggestions(ctx, tx, account); err != nil {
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
		switch value.(type) {
		case *v1.AppearanceSettings:
			update.Where(accountpreference.AppearanceVersionEQ(version)).SetAppearance(raw).AddAppearanceVersion(1)
		case *v1.SidebarSettings:
			update.Where(accountpreference.SidebarVersionEQ(version)).SetSidebar(raw).AddSidebarVersion(1)
			s.DB.NotifyAccountActivityAfterCommit(tx, account)
		case *v1.ComposerSettings:
			update.Where(accountpreference.ComposerVersionEQ(version)).SetComposer(raw).AddComposerVersion(1)
			s.DB.NotifyAccountActivityAfterCommit(tx, account)
		}
		return nil
	})
}
