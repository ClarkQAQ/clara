package server

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"clara-cloud/ent"
	"clara-cloud/ent/accountpreference"
	"clara-cloud/ent/conversation"
	"clara-cloud/ent/sidebargroup"
	"clara-cloud/ent/sidebarversion"
	"clara-cloud/internal/agent"
	"clara-cloud/internal/blob"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-code/pkg/util/id"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

var errPreferencesConflict = errors.New("设置已在其他设备更新，请重新读取后重试")
var errPreferencesInvalid = errors.New("设置格式或取值无效")
var colorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func (s *Server) preferenceError(ctx context.Context, err error) error {
	if errors.Is(err, errPreferencesConflict) {
		return connect.NewError(connect.CodeAborted, err)
	}
	if errors.Is(err, errPreferencesInvalid) {
		return connect.NewError(connect.CodeInvalidArgument, err)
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
	result := &v1.Preferences{}
	row, err := client.AccountPreference.Query().Where(accountpreference.AccountIDEQ(account)).Only(ctx)
	if ent.IsNotFound(err) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	result.AppearanceVersion, result.SidebarVersion, result.ComposerVersion = row.AppearanceVersion, row.SidebarVersion, row.ComposerVersion
	result.DeleteConversationFiles = row.DeleteConversationFiles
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
		if err := protojson.Unmarshal(row.Composer, result.Composer); err != nil {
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

func (s *Server) savePreference(ctx context.Context, account, field string, version int64, value proto.Message) (*v1.Preferences, error) {
	raw, err := protojson.Marshal(value)
	if err != nil {
		return nil, err
	}
	var result *v1.Preferences
	err = s.Auth.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.Auth.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		if err := tx.AccountPreference.Create().SetAccountID(account).
			OnConflictColumns(accountpreference.FieldAccountID).Ignore().Exec(ctx); err != nil {
			return err
		}
		update := tx.AccountPreference.Update().Where(accountpreference.AccountIDEQ(account))
		switch field {
		case "appearance":
			update.Where(accountpreference.AppearanceVersionEQ(version)).SetAppearance(raw).AddAppearanceVersion(1)
		case "sidebar":
			update.Where(accountpreference.SidebarVersionEQ(version)).SetSidebar(raw).AddSidebarVersion(1)
			s.Auth.DB.NotifyAccountActivityAfterCommit(tx, account)
		case "composer":
			update.Where(accountpreference.ComposerVersionEQ(version)).SetComposer(raw).AddComposerVersion(1)
		default:
			return errPreferencesInvalid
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

func readSidebar(ctx context.Context, client *ent.Client, account string) (*v1.SidebarState, error) {
	version, err := client.SidebarVersion.Query().Where(sidebarversion.AccountIDEQ(account)).Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return nil, err
	}
	rows, err := client.SidebarGroup.Query().Where(sidebargroup.AccountIDEQ(account)).
		Order(ent.Asc(sidebargroup.FieldPosition, sidebargroup.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	result := &v1.SidebarState{}
	if version != nil {
		result.Version = version.Version
	}
	for _, row := range rows {
		group := &v1.SidebarGroup{
			Id: row.ID, Title: row.Title, Collapsed: row.Collapsed,
			Icon: proto.String(row.Icon), Color: proto.String(row.Color), Pinned: proto.Bool(row.Pinned),
		}
		if row.WorkspaceFolderID != 0 {
			folder, err := blob.ProjectFolder(ctx, client, account, row.WorkspaceFolderID)
			if err != nil && !errors.Is(err, blob.ErrProjectFolderRequired) {
				return nil, err
			}
			if folder != "" {
				group.FolderEntryId = proto.String(strconv.FormatInt(row.WorkspaceFolderID, 10))
				group.FolderPath = folder
			}
		}
		refs, err := agent.ProjectKnowledgeReferences(row)
		if err != nil {
			return nil, err
		}
		group.KnowledgeSources = &v1.ProjectKnowledgeSources{}
		for _, ref := range refs {
			group.KnowledgeSources.SpaceIds = append(group.KnowledgeSources.SpaceIds, ref.SpaceID)
		}
		result.Groups = append(result.Groups, group)
	}
	return result, nil
}
func (s *Server) GetSidebar(ctx context.Context, req *connect.Request[v1.GetSidebarRequest]) (*connect.Response[v1.GetSidebarResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	var result *v1.SidebarState
	err = s.Auth.DB.Read(ctx, func(tx *ent.Tx) error {
		var err error
		result, err = readSidebar(ctx, tx.Client(), account.ID)
		return err
	})
	return response(&v1.GetSidebarResponse{Sidebar: result}, s.preferenceError(ctx, err))
}
func (s *Server) changeSidebar(ctx context.Context, account string, version int64, change func(*ent.Tx) error) (*v1.SidebarState, error) {
	var result *v1.SidebarState
	err := s.Auth.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.Auth.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		if err := tx.SidebarVersion.Create().SetAccountID(account).
			OnConflictColumns(sidebarversion.FieldAccountID).Ignore().Exec(ctx); err != nil {
			return err
		}
		count, err := tx.SidebarVersion.Update().Where(sidebarversion.AccountIDEQ(account), sidebarversion.VersionEQ(version)).
			AddVersion(1).Save(ctx)
		if err != nil {
			return err
		}
		if count != 1 {
			return errPreferencesConflict
		}
		if err := change(tx); err != nil {
			return err
		}
		s.Auth.DB.NotifyAccountActivityAfterCommit(tx, account)
		result, err = readSidebar(ctx, tx.Client(), account)
		return err
	})
	return result, s.preferenceError(ctx, err)
}
func (s *Server) PutSidebarGroup(ctx context.Context, req *connect.Request[v1.PutSidebarGroupRequest]) (*connect.Response[v1.PutSidebarGroupResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	group := req.Msg.Group
	if group == nil || strings.TrimSpace(group.Title) == "" || utf8.RuneCountInString(group.Title) > 80 {
		return nil, s.preferenceError(ctx, errPreferencesInvalid)
	}
	result, err := s.changeSidebar(ctx, account.ID, req.Msg.Version, func(tx *ent.Tx) error {
		current := &ent.SidebarGroup{ID: id.New("group"), AccountID: account.ID, Icon: "folder"}
		if group.Id != "" {
			var err error
			current, err = ownedSidebarGroup(ctx, tx.Client(), account.ID, group.Id)
			if err != nil {
				return err
			}
		}
		project, err := applyProjectSettings(*current, group)
		if err != nil {
			return err
		}
		if group.Id == "" || group.FolderEntryId != nil {
			if _, err := blob.ProjectFolder(ctx, tx.Client(), account.ID, project.WorkspaceFolderID); err != nil {
				return err
			}
		}
		if group.KnowledgeSources != nil {
			ids := group.KnowledgeSources.SpaceIds
			if len(ids) > 10 {
				return errPreferencesInvalid
			}
			refs := make([]agent.KnowledgeReference, 0, len(ids))
			for _, id := range ids {
				refs = append(refs, agent.KnowledgeReference{SpaceID: id})
			}
			if err := s.Agents.ValidateKnowledgeReferences(ctx, tx.Client(), account.ID, refs); err != nil {
				return err
			}
			project.KnowledgeReferences, err = json.Marshal(refs)
			if err != nil {
				return err
			}
		}
		if group.Id == "" {
			last, err := tx.SidebarGroup.Query().Where(sidebargroup.AccountIDEQ(account.ID)).
				Order(ent.Desc(sidebargroup.FieldPosition)).Select(sidebargroup.FieldPosition).First(ctx)
			if err != nil && !ent.IsNotFound(err) {
				return err
			}
			position := int64(1)
			if last != nil {
				position = last.Position + 1
			}
			return tx.SidebarGroup.Create().SetID(project.ID).SetAccountID(account.ID).SetTitle(project.Title).
				SetCollapsed(project.Collapsed).SetIcon(project.Icon).SetColor(project.Color).SetPinned(project.Pinned).
				SetWorkspaceFolderID(project.WorkspaceFolderID).SetKnowledgeReferences(project.KnowledgeReferences).SetPosition(position).Exec(ctx)
		}
		if project.WorkspaceFolderID != current.WorkspaceFolderID {
			if err := s.rebaseGroupContexts(ctx, tx, account.ID, project.ID, &project); err != nil {
				return err
			}
		}
		return tx.SidebarGroup.UpdateOneID(project.ID).SetTitle(project.Title).SetCollapsed(project.Collapsed).
			SetIcon(project.Icon).SetColor(project.Color).SetPinned(project.Pinned).SetWorkspaceFolderID(project.WorkspaceFolderID).
			SetKnowledgeReferences(project.KnowledgeReferences).Exec(ctx)
	})
	return response(&v1.PutSidebarGroupResponse{Sidebar: result}, err)
}

func (s *Server) DeleteSidebarGroup(ctx context.Context, req *connect.Request[v1.DeleteSidebarGroupRequest]) (*connect.Response[v1.DeleteSidebarGroupResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if req.Msg.Id == "" {
		return nil, s.preferenceError(ctx, errPreferencesInvalid)
	}
	s.projectInstructions.Lock()
	defer s.projectInstructions.Unlock()
	result, err := s.changeSidebar(ctx, account.ID, req.Msg.Version, func(tx *ent.Tx) error {
		if _, err := ownedSidebarGroup(ctx, tx.Client(), account.ID, req.Msg.Id); err != nil {
			return err
		}
		if err := s.rebaseGroupContexts(ctx, tx, account.ID, req.Msg.Id, &ent.SidebarGroup{}); err != nil {
			return err
		}
		if err := blob.DeleteProjectInstructions(ctx, tx, account.ID, req.Msg.Id); err != nil {
			return err
		}
		return tx.SidebarGroup.DeleteOneID(req.Msg.Id).Exec(ctx)
	})
	return response(&v1.DeleteSidebarGroupResponse{Sidebar: result}, err)
}

func (s *Server) MoveSidebarConversation(ctx context.Context, req *connect.Request[v1.MoveSidebarConversationRequest]) (*connect.Response[v1.MoveSidebarConversationResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.changeSidebar(ctx, account.ID, req.Msg.Version, func(tx *ent.Tx) error {
		project := &ent.SidebarGroup{}
		if req.Msg.GroupId != "" {
			var err error
			project, err = ownedSidebarGroup(ctx, tx.Client(), account.ID, req.Msg.GroupId)
			if err != nil {
				return err
			}
		}
		item, err := s.lockOwnedConversation(ctx, tx, account.ID, req.Msg.Id)
		if err != nil {
			return err
		}
		if item.Kind != conversation.KindOrdinary || item.Archived || item.Temporary {
			return &ent.NotFoundError{}
		}
		if item.Locked && item.GroupID != req.Msg.GroupId {
			return agent.ErrLocked
		}
		if item.GroupID != req.Msg.GroupId {
			if err := conversationIdle(ctx, tx, item.ID); err != nil {
				return err
			}
			first, err := tx.Conversation.Query().Where(conversation.AccountIDEQ(account.ID)).
				Order(ent.Asc(conversation.FieldManualOrder)).Select(conversation.FieldManualOrder).First(ctx)
			if err != nil {
				return err
			}
			if err := tx.Conversation.UpdateOneID(item.ID).SetGroupID(project.ID).SetCwd("local:///mnt/space").
				SetManualOrder(first.ManualOrder - 1).Exec(ctx); err != nil {
				return err
			}
			if err := s.Agents.RebaseProjectContext(ctx, tx, item.ID, project); err != nil {
				return err
			}
		}
		if len(req.Msg.ConversationIds) != 0 && !slices.Contains(req.Msg.ConversationIds, item.ID) {
			return errPreferencesInvalid
		}
		return setSidebarConversationPositions(ctx, tx, account.ID, req.Msg.ConversationIds)
	})
	return response(&v1.MoveSidebarConversationResponse{Sidebar: result}, err)
}

func (s *Server) ReorderSidebar(ctx context.Context, req *connect.Request[v1.ReorderSidebarRequest]) (*connect.Response[v1.ReorderSidebarResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.changeSidebar(ctx, account.ID, req.Msg.Version, func(tx *ent.Tx) error {
		if err := setSidebarPositions(req.Msg.GroupIds, func(key string, position int64) error {
			return tx.SidebarGroup.UpdateOneID(key).Where(sidebargroup.AccountIDEQ(account.ID)).SetPosition(position).Exec(ctx)
		}); err != nil {
			return err
		}
		return setSidebarConversationPositions(ctx, tx, account.ID, req.Msg.ConversationIds)
	})
	return response(&v1.ReorderSidebarResponse{Sidebar: result}, err)
}

func setSidebarConversationPositions(ctx context.Context, tx *ent.Tx, account string, ids []string) error {
	return setSidebarPositions(ids, func(key string, position int64) error {
		return tx.Conversation.UpdateOneID(key).Where(conversation.AccountIDEQ(account), conversation.KindEQ(conversation.KindOrdinary),
			conversation.Archived(false), conversation.Temporary(false)).SetManualOrder(position).Exec(ctx)
	})
}

func setSidebarPositions(ids []string, set func(string, int64) error) error {
	seen := make(map[string]bool, len(ids))
	for i, key := range ids {
		if seen[key] {
			return errPreferencesInvalid
		}
		seen[key] = true
		if err := set(key, int64(i)); err != nil {
			return err
		}
	}
	return nil
}
