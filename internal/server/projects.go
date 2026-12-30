package server

import (
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/internal/agent/preferences"
	"clara/internal/agent/projects"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
	"entgo.io/ent/dialect"
	"google.golang.org/protobuf/proto"
)

func (s *Server) lockOwnedConversation(ctx context.Context, tx *ent.Tx, account, id string) (*ent.Conversation, error) {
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

func (s *Server) PutSidebarGroup(ctx context.Context, req *connect.Request[v1.PutSidebarGroupRequest]) (*connect.Response[v1.PutSidebarGroupResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	group := req.Msg.Group
	if group == nil {
		return nil, s.preferenceError(ctx, preferences.ErrInvalid)
	}
	patch := projects.ProjectPatch{
		Title: &group.Title, Icon: group.Icon, Color: group.Color, Pinned: group.Pinned,
		Collapsed: &group.Collapsed, FolderEntryID: group.FolderEntryId,
	}
	state, _, err := s.Agents.Projects.Put(ctx, account.ID, group.Id, &req.Msg.Version, patch)
	return response(&v1.PutSidebarGroupResponse{Sidebar: asSidebar(state)}, s.preferenceError(ctx, err))
}

func (s *Server) DeleteSidebarGroup(ctx context.Context, req *connect.Request[v1.DeleteSidebarGroupRequest]) (*connect.Response[v1.DeleteSidebarGroupResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	state, err := s.Agents.Projects.Delete(ctx, account.ID, req.Msg.Id, &req.Msg.Version)
	return response(&v1.DeleteSidebarGroupResponse{Sidebar: asSidebar(state)}, s.preferenceError(ctx, err))
}

func (s *Server) MoveSidebarConversation(ctx context.Context, req *connect.Request[v1.MoveSidebarConversationRequest]) (*connect.Response[v1.MoveSidebarConversationResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	state, err := s.Agents.Projects.MoveConversation(ctx, account.ID, req.Msg.Id, req.Msg.GroupId, &req.Msg.Version, projects.SidebarOrder{
		ConversationIDs: req.Msg.ConversationIds,
	})
	return response(&v1.MoveSidebarConversationResponse{Sidebar: asSidebar(state)}, s.preferenceError(ctx, err))
}

func (s *Server) ReorderSidebar(ctx context.Context, req *connect.Request[v1.ReorderSidebarRequest]) (*connect.Response[v1.ReorderSidebarResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	state, err := s.Agents.Projects.ReorderSidebar(ctx, account.ID, &req.Msg.Version, projects.SidebarOrder{
		ProjectIDs: req.Msg.GroupIds, ConversationIDs: req.Msg.ConversationIds,
	})
	return response(&v1.ReorderSidebarResponse{Sidebar: asSidebar(state)}, s.preferenceError(ctx, err))
}
