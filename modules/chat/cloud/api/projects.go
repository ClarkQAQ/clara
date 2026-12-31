package chatapi

import (
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/chat/cloud/projects"
	"clara/internal/selected/cloud/cloud/endpoint"
	"clara/internal/selected/settings/cloud/api"
	"clara/internal/selected/settings/cloud/preferences"
	"connectrpc.com/connect"
	"entgo.io/ent/dialect"
	"google.golang.org/protobuf/proto"
)

func (s ChatAPI) lockOwnedConversation(ctx context.Context, tx *ent.Tx, account, id string) (*ent.Conversation, error) {
	owned := tx.Conversation.Query().Where(conversation.IDEQ(id), conversation.AccountIDEQ(account))
	if s.Auth.DB.Dialect() == dialect.Postgres {
		owned.ForUpdate()
	}
	return owned.Only(ctx)
}

func readSidebar(ctx context.Context, client *ent.Client, account string) (*v1.SidebarState, error) {
	state, err := projects.ReadSidebar(ctx, client, account)
	if err != nil {
		return nil, err
	}
	return asSidebar(state), nil
}

func asSidebar(state projects.ProjectSidebar) *v1.SidebarState {
	result := &v1.SidebarState{Version: state.Version}
	for _, project := range state.Projects {
		group := &v1.SidebarGroup{
			Id: project.ID, Title: project.Title, Collapsed: project.Collapsed,
			Icon: proto.String(project.Icon), Color: proto.String(project.Color), Pinned: proto.Bool(project.Pinned),
		}
		if project.FolderEntryID != "" {
			group.FolderEntryId = proto.String(project.FolderEntryID)
			group.FolderPath = project.FolderPath
		}
		result.Groups = append(result.Groups, group)
	}
	return result
}

func (s ChatAPI) GetSidebar(ctx context.Context, req *connect.Request[v1.GetSidebarRequest]) (*connect.Response[v1.GetSidebarResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	var result *v1.SidebarState
	err = s.Auth.DB.Read(ctx, func(tx *ent.Tx) error {
		var err error
		result, err = readSidebar(ctx, tx.Client(), account.ID)
		return err
	})
	return endpoint.Response(&v1.GetSidebarResponse{Sidebar: result}, settingsapi.SettingsAPI{Context: s.Context}.PreferenceError(ctx, err))
}

func (s ChatAPI) PutSidebarGroup(ctx context.Context, req *connect.Request[v1.PutSidebarGroupRequest]) (*connect.Response[v1.PutSidebarGroupResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	group := req.Msg.Group
	if group == nil {
		return nil, settingsapi.SettingsAPI{Context: s.Context}.PreferenceError(ctx, preferences.ErrInvalid)
	}
	patch := projects.ProjectPatch{
		Title: &group.Title, Icon: group.Icon, Color: group.Color, Pinned: group.Pinned,
		Collapsed: &group.Collapsed, FolderEntryID: group.FolderEntryId,
	}
	state, _, err := s.Agents.Projects.Put(ctx, account.ID, group.Id, &req.Msg.Version, patch)
	return endpoint.Response(&v1.PutSidebarGroupResponse{Sidebar: asSidebar(state)}, settingsapi.SettingsAPI{Context: s.Context}.PreferenceError(ctx, err))
}

func (s ChatAPI) DeleteSidebarGroup(ctx context.Context, req *connect.Request[v1.DeleteSidebarGroupRequest]) (*connect.Response[v1.DeleteSidebarGroupResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	state, err := s.Agents.Projects.Delete(ctx, account.ID, req.Msg.Id, &req.Msg.Version)
	return endpoint.Response(&v1.DeleteSidebarGroupResponse{Sidebar: asSidebar(state)}, settingsapi.SettingsAPI{Context: s.Context}.PreferenceError(ctx, err))
}

func (s ChatAPI) MoveSidebarConversation(ctx context.Context, req *connect.Request[v1.MoveSidebarConversationRequest]) (*connect.Response[v1.MoveSidebarConversationResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	state, err := s.Agents.Projects.MoveConversation(ctx, account.ID, req.Msg.Id, req.Msg.GroupId, &req.Msg.Version, projects.SidebarOrder{
		ConversationIDs: req.Msg.ConversationIds,
	})
	return endpoint.Response(&v1.MoveSidebarConversationResponse{Sidebar: asSidebar(state)}, settingsapi.SettingsAPI{Context: s.Context}.PreferenceError(ctx, err))
}

func (s ChatAPI) ReorderSidebar(ctx context.Context, req *connect.Request[v1.ReorderSidebarRequest]) (*connect.Response[v1.ReorderSidebarResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	state, err := s.Agents.Projects.ReorderSidebar(ctx, account.ID, &req.Msg.Version, projects.SidebarOrder{
		ProjectIDs: req.Msg.GroupIds, ConversationIDs: req.Msg.ConversationIds,
	})
	return endpoint.Response(&v1.ReorderSidebarResponse{Sidebar: asSidebar(state)}, settingsapi.SettingsAPI{Context: s.Context}.PreferenceError(ctx, err))
}
