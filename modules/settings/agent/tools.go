package settings

import (
	"context"
	"encoding/json"
	"errors"

	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/settings/cloud/preferences"
	"clara/pkg/tool"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

type group struct {
	Group string `json:"group,omitempty" enum:"appearance,sidebar,composer,locale,timezone,chat_folder"`
}

type change struct {
	Group   string         `json:"group" enum:"appearance,sidebar,composer,locale,timezone,chat_folder"`
	Version int64          `json:"version" minimum:"0"`
	Values  map[string]any `json:"values" description:"Only fields to change, using snake_case as in config. Nested appearance profiles merge by field."`
}

func defaults(p *v1.Preferences) {
	if p.Appearance == nil {
		profile := func() *v1.AppearanceProfile {
			return &v1.AppearanceProfile{Preset: "clara", Accent: "pink", InterfaceSize: 14, ContentSize: 15, CodeSize: 12, Contrast: 60}
		}
		p.Appearance = &v1.AppearanceSettings{Mode: "dark", Shared: profile(), Light: profile(), Dark: profile(), ReducedMotion: "system", DiffStyle: "color"}
	}
	if p.Sidebar == nil {
		p.Sidebar = &v1.SidebarSettings{Sort: "updated", ShowPinned: true, ShowGroups: true, ShowEmptyGroups: true}
	}
	if p.Composer == nil {
		p.Composer = &v1.ComposerSettings{}
	}
	if p.Composer.FollowupMode == "" {
		p.Composer.FollowupMode = "steer"
	}
}

type entry struct {
	Version int64 `json:"version"`
	Values  any   `json:"values"`
}

func result(p *v1.Preferences, key string, err error) (tool.Result, error) {
	if errors.Is(err, preferences.ErrConflict) || errors.Is(err, preferences.ErrInvalid) {
		return tool.ErrorResult(err.Error()), nil
	}
	if err != nil {
		return tool.Result{}, err
	}
	defaults(p)
	encode := func(value proto.Message) json.RawMessage {
		b, _ := protojson.MarshalOptions{UseProtoNames: true, EmitDefaultValues: true}.Marshal(value)
		return b
	}
	all := map[string]entry{
		"appearance":  {p.AppearanceVersion, encode(p.Appearance)},
		"sidebar":     {p.SidebarVersion, encode(p.Sidebar)},
		"composer":    {p.ComposerVersion, encode(p.Composer)},
		"locale":      {p.LocaleVersion, map[string]string{"locale": p.Locale}},
		"timezone":    {p.TimezoneVersion, map[string]string{"timezone": p.Timezone}},
		"chat_folder": {p.ChatFolderVersion, map[string]string{"folder_id": p.ChatFolderId, "path": p.ChatFolderPath}},
	}
	if key != "" {
		all = map[string]entry{key: all[key]}
	}
	return tool.JSONResult(all)
}

func Tools(account string, service *preferences.Service) []tool.Tool {
	schema := tool.ResultSchema[map[string]entry]()
	return []tool.Tool{
		tool.Func(tool.Definition{Name: "clara__settings__config", Description: "Read current account preferences and group versions. Omit group for all.", Effects: []tool.Effect{tool.EffectRead}, OutputSchema: schema}, func(ctx context.Context, in group) (tool.Result, error) {
			p, err := service.Read(ctx, account)
			return result(p, in.Group, err)
		}),
		tool.Func(tool.Definition{Name: "clara__settings__configure", Description: "Patch one preference group using the version from config. Appearance mode is dark, light or system. Change shared, light or dark profile fields such as accent, preset or contrast. Use folder_id for chat_folder.", Effects: []tool.Effect{tool.EffectWrite}, OutputSchema: schema}, func(ctx context.Context, in change) (tool.Result, error) {
			p, err := configure(ctx, service, account, in)
			return result(p, in.Group, err)
		}),
	}
}

func configure(ctx context.Context, service *preferences.Service, account string, in change) (*v1.Preferences, error) {
	if len(in.Values) == 0 {
		return nil, preferences.ErrInvalid
	}
	p, err := service.Read(ctx, account)
	if err != nil {
		return nil, err
	}
	defaults(p)
	var message proto.Message
	switch in.Group {
	case "appearance":
		message = p.Appearance
	case "sidebar":
		message = p.Sidebar
	case "composer":
		message = p.Composer
	default:
		key := in.Group
		if key == "chat_folder" {
			key = "folder_id"
		}
		value, ok := in.Values[key].(string)
		if !ok || len(in.Values) != 1 {
			return nil, preferences.ErrInvalid
		}
		switch in.Group {
		case "locale":
			return service.SetLocale(ctx, account, in.Version, value)
		case "timezone":
			return service.SetTimezone(ctx, account, in.Version, value)
		case "chat_folder":
			return service.SetChatFolder(ctx, account, in.Version, value)
		default:
			return nil, preferences.ErrInvalid
		}
	}
	base, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(message)
	if err != nil {
		return nil, err
	}
	values := map[string]any{}
	if err = json.Unmarshal(base, &values); err != nil {
		return nil, err
	}
	merge(values, in.Values)
	raw, err := json.Marshal(values)
	if err != nil {
		return nil, err
	}
	if err := protojson.Unmarshal(raw, message); err != nil {
		return nil, preferences.ErrInvalid
	}
	return service.Save(ctx, account, in.Version, message)
}

func merge(dst, changes map[string]any) {
	for k, v := range changes {
		if nested, ok := v.(map[string]any); ok {
			if current, ok := dst[k].(map[string]any); ok {
				merge(current, nested)
				continue
			}
		}
		dst[k] = v
	}
}
