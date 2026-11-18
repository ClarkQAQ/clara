package server

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/db"
	"clara-cloud/internal/db/query"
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

type preferenceReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readPreferences(ctx context.Context, q preferenceReader, account string) (*v1.Preferences, error) {
	result := &v1.Preferences{}
	var appearance, sidebar, composer sql.NullString
	err := q.QueryRowContext(ctx, "SELECT appearance,sidebar,appearance_version,sidebar_version,composer,composer_version FROM account_preferences WHERE account_id=?", account).Scan(&appearance, &sidebar, &result.AppearanceVersion, &result.SidebarVersion, &composer, &result.ComposerVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	if appearance.Valid {
		result.Appearance = &v1.AppearanceSettings{}
		if err = protojson.Unmarshal([]byte(appearance.String), result.Appearance); err != nil {
			return nil, err
		}
	}
	if sidebar.Valid {
		result.Sidebar = &v1.SidebarSettings{}
		if err = protojson.Unmarshal([]byte(sidebar.String), result.Sidebar); err != nil {
			return nil, err
		}
	}
	if composer.Valid {
		result.Composer = &v1.ComposerSettings{}
		if err := protojson.Unmarshal([]byte(composer.String), result.Composer); err != nil {
			return nil, err
		}
	}
	return result, nil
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
	result, err := readPreferences(ctx, s.Auth.DB, account.ID)
	return response(&v1.GetPreferencesResponse{Preferences: result}, s.preferenceError(ctx, err))
}

func (s *Server) savePreference(ctx context.Context, account, field string, version int64, value proto.Message) (*v1.Preferences, error) {
	raw, err := protojson.Marshal(value)
	if err != nil {
		return nil, err
	}
	var result *v1.Preferences
	err = s.Auth.DB.Transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO account_preferences(account_id) VALUES(?) ON CONFLICT DO NOTHING", account); err != nil {
			return err
		}
		updated, err := tx.ExecContext(ctx, "UPDATE account_preferences SET "+field+"=?,"+field+"_version="+field+"_version+1 WHERE account_id=? AND "+field+"_version=?", string(raw), account, version)
		if err != nil {
			return err
		}
		count, err := updated.RowsAffected()
		if err != nil {
			return err
		}
		if count != 1 {
			return errPreferencesConflict
		}
		result, err = readPreferences(ctx, tx, account)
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
	if err == nil {
		s.Auth.DB.NotifyConversationActivity(account.ID)
	}
	return response(&v1.UpdateSidebarSettingsResponse{Preferences: result}, err)
}

func readSidebar(ctx context.Context, q *query.Queries, account string) (*v1.SidebarState, error) {
	version, err := q.ReadSidebarVersion(ctx, account)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	rows, err := q.ListSidebarGroups(ctx, account)
	if err != nil {
		return nil, err
	}
	result := &v1.SidebarState{Version: version}
	for _, row := range rows {
		result.Groups = append(result.Groups, &v1.SidebarGroup{
			Id: row.ID, Title: row.Title, Collapsed: row.Collapsed != 0,
			Icon: proto.String(row.Icon), Color: proto.String(row.Color), Pinned: proto.Bool(row.Pinned != 0),
			WorkspaceAccess: proto.Bool(row.WorkspaceAccess != 0),
		})
	}
	return result, nil
}
func (s *Server) GetSidebar(ctx context.Context, req *connect.Request[v1.GetSidebarRequest]) (*connect.Response[v1.GetSidebarResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	var result *v1.SidebarState
	err = s.Auth.DB.For(db.Conversations).Transaction(ctx, func(tx *sql.Tx) error {
		var err error
		result, err = readSidebar(ctx, query.New(tx), account.ID)
		return err
	})
	return response(&v1.GetSidebarResponse{Sidebar: result}, s.preferenceError(ctx, err))
}
func (s *Server) changeSidebar(ctx context.Context, account string, version int64, change func(*sql.Tx, *query.Queries) error) (*v1.SidebarState, error) {
	return s.changeSidebarIn(ctx, account, version, s.Auth.DB.For(db.Conversations).Transaction, change)
}

func (s *Server) changeSidebarIn(ctx context.Context, account string, version int64, transact func(context.Context, func(*sql.Tx) error) error, change func(*sql.Tx, *query.Queries) error) (*v1.SidebarState, error) {
	var result *v1.SidebarState
	err := transact(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		if err := q.EnsureSidebarVersion(ctx, account); err != nil {
			return err
		}
		count, err := q.AdvanceSidebarVersion(ctx, query.AdvanceSidebarVersionParams{AccountID: account, Version: version})
		if err != nil {
			return err
		}
		if count != 1 {
			return errPreferencesConflict
		}
		if err := change(tx, q); err != nil {
			return err
		}
		result, err = readSidebar(ctx, q, account)
		return err
	})
	return result, s.preferenceError(ctx, err)
}
func projectIdle(ctx context.Context, q *query.Queries, account, project string) error {
	active, err := q.SidebarGroupHasActiveWork(ctx, query.SidebarGroupHasActiveWorkParams{AccountID: account, GroupID: project})
	if err == nil && active != 0 {
		return agent.ErrBusy
	}
	return err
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
	result, err := s.changeSidebar(ctx, account.ID, req.Msg.Version, func(tx *sql.Tx, q *query.Queries) error {
		current := query.SidebarGroup{ID: id.New("group"), AccountID: account.ID, Icon: "folder", WorkspaceAccess: 1}
		if group.Id != "" {
			var err error
			current, err = q.OwnedSidebarGroup(ctx, query.OwnedSidebarGroupParams{ID: group.Id, AccountID: account.ID})
			if err != nil {
				return err
			}
		}
		project, err := applyProjectSettings(current, group)
		if err != nil {
			return err
		}
		if group.Id == "" {
			return q.InsertSidebarGroup(ctx, query.InsertSidebarGroupParams{
				ID: project.ID, AccountID: project.AccountID, Title: project.Title, Collapsed: project.Collapsed,
				Icon: project.Icon, Color: project.Color,
				Pinned: project.Pinned, WorkspaceAccess: project.WorkspaceAccess,
			})
		}
		if project.WorkspaceAccess != current.WorkspaceAccess {
			if err := projectIdle(ctx, q, account.ID, project.ID); err != nil {
				return err
			}
			if err := q.ResetSidebarGroupWorkingDirectory(ctx, query.ResetSidebarGroupWorkingDirectoryParams{AccountID: account.ID, GroupID: project.ID}); err != nil {
				return err
			}
			if err := rebaseGroupContexts(ctx, tx, q, account.ID, project.ID, project); err != nil {
				return err
			}
		}
		return q.UpdateSidebarGroup(ctx, query.UpdateSidebarGroupParams{
			ID: project.ID, AccountID: project.AccountID, Title: project.Title, Collapsed: project.Collapsed,
			Icon: project.Icon, Color: project.Color, Pinned: project.Pinned,
			WorkspaceAccess: project.WorkspaceAccess,
		})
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
	transact := func(ctx context.Context, run func(*sql.Tx) error) error {
		return s.Auth.DB.For(db.Conversations).Atomic(ctx, []db.Module{db.Files}, run)
	}
	result, err := s.changeSidebarIn(ctx, account.ID, req.Msg.Version, transact, func(tx *sql.Tx, q *query.Queries) error {
		if _, err := q.OwnedSidebarGroup(ctx, query.OwnedSidebarGroupParams{ID: req.Msg.Id, AccountID: account.ID}); err != nil {
			return err
		}
		if err := projectIdle(ctx, q, account.ID, req.Msg.Id); err != nil {
			return err
		}
		if err := rebaseGroupContexts(ctx, tx, q, account.ID, req.Msg.Id, query.SidebarGroup{}); err != nil {
			return err
		}
		if err := q.ClearSidebarGroupConversations(ctx, query.ClearSidebarGroupConversationsParams{AccountID: account.ID, GroupID: req.Msg.Id}); err != nil {
			return err
		}
		if err := blob.DeleteProjectInstructions(ctx, tx, account.ID, req.Msg.Id); err != nil {
			return err
		}
		return q.DeleteSidebarGroup(ctx, query.DeleteSidebarGroupParams{AccountID: account.ID, ID: req.Msg.Id})
	})
	return response(&v1.DeleteSidebarGroupResponse{Sidebar: result}, err)
}

func (s *Server) MoveSidebarConversation(ctx context.Context, req *connect.Request[v1.MoveSidebarConversationRequest]) (*connect.Response[v1.MoveSidebarConversationResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.changeSidebar(ctx, account.ID, req.Msg.Version, func(tx *sql.Tx, q *query.Queries) error {
		var project query.SidebarGroup
		if req.Msg.GroupId != "" {
			var err error
			project, err = q.OwnedSidebarGroup(ctx, query.OwnedSidebarGroupParams{ID: req.Msg.GroupId, AccountID: account.ID})
			if err != nil {
				return err
			}
		}
		item, err := q.Conversation(ctx, query.ConversationParams{ID: req.Msg.Id, AccountID: account.ID})
		if err != nil {
			return err
		}
		if item.Kind != "ordinary" || item.Archived != 0 || item.Temporary != 0 {
			return sql.ErrNoRows
		}
		if item.Locked != 0 && item.GroupID != req.Msg.GroupId {
			return agent.ErrLocked
		}
		if item.GroupID != req.Msg.GroupId {
			active, err := q.AgentHasActiveWork(ctx, item.ID)
			if err != nil {
				return err
			}
			if active != 0 {
				return agent.ErrBusy
			}
			count, err := q.MoveSidebarConversation(ctx, query.MoveSidebarConversationParams{GroupID: req.Msg.GroupId, AccountID: account.ID, ID: item.ID})
			if err != nil {
				return err
			}
			if count != 1 {
				return sql.ErrNoRows
			}
			if err := agent.RebaseProjectContext(ctx, tx, item.ID, project); err != nil {
				return err
			}
		}
		if len(req.Msg.ConversationIds) != 0 && !slices.Contains(req.Msg.ConversationIds, item.ID) {
			return errPreferencesInvalid
		}
		return setSidebarPositions(req.Msg.ConversationIds, func(key string, position int64) (int64, error) {
			return q.SetSidebarConversationPosition(ctx, query.SetSidebarConversationPositionParams{ManualOrder: position, ID: key, AccountID: account.ID})
		})
	})
	return response(&v1.MoveSidebarConversationResponse{Sidebar: result}, err)
}

func (s *Server) ReorderSidebar(ctx context.Context, req *connect.Request[v1.ReorderSidebarRequest]) (*connect.Response[v1.ReorderSidebarResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	result, err := s.changeSidebar(ctx, account.ID, req.Msg.Version, func(_ *sql.Tx, q *query.Queries) error {
		if err := setSidebarPositions(req.Msg.GroupIds, func(key string, position int64) (int64, error) {
			return q.SetSidebarGroupPosition(ctx, query.SetSidebarGroupPositionParams{Position: position, ID: key, AccountID: account.ID})
		}); err != nil {
			return err
		}
		return setSidebarPositions(req.Msg.ConversationIds, func(key string, position int64) (int64, error) {
			return q.SetSidebarConversationPosition(ctx, query.SetSidebarConversationPositionParams{ManualOrder: position, ID: key, AccountID: account.ID})
		})
	})
	return response(&v1.ReorderSidebarResponse{Sidebar: result}, err)
}

func setSidebarPositions(ids []string, set func(string, int64) (int64, error)) error {
	seen := make(map[string]bool, len(ids))
	for i, key := range ids {
		if seen[key] {
			return errPreferencesInvalid
		}
		seen[key] = true
		count, err := set(key, int64(i))
		if err != nil {
			return err
		}
		if count != 1 {
			return sql.ErrNoRows
		}
	}
	return nil
}
