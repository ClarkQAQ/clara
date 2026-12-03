package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"

	"clara/internal/db/ent"
	"clara/internal/db/ent/accountpreference"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/sidebargroup"
	"clara/internal/db/entstore"
)

type SidebarOrder struct {
	ProjectIDs, ConversationIDs []string
	Sort                        string
	FromAgent                   bool
}

func (s *Service) ReorderProjectSidebar(ctx context.Context, account string, version *int64, order SidebarOrder) (ProjectSidebar, error) {
	if order.FromAgent {
		if version == nil || (order.ProjectIDs == nil && order.ConversationIDs == nil && order.Sort == "") {
			return ProjectSidebar{}, ErrProjectSettingsInvalid
		}
		if order.Sort != "" && order.Sort != "manual" && order.Sort != "updated" {
			return ProjectSidebar{}, ErrProjectSettingsInvalid
		}
		if order.ConversationIDs != nil {
			if order.Sort == "updated" {
				return ProjectSidebar{}, ErrProjectSettingsInvalid
			}
			order.Sort = "manual"
		}
	}
	return s.changeProjectSidebar(ctx, account, version, nil, func(tx *ent.Tx) error {
		if order.FromAgent {
			if err := validateProjectSidebarOrder(ctx, tx, account, order); err != nil {
				return err
			}
		}
		if len(order.ProjectIDs) > 0 && entstore.TrackingCommittedChanges(ctx) {
			before, err := tx.SidebarGroup.Query().Where(sidebargroup.AccountIDEQ(account)).
				Order(ent.Asc(sidebargroup.FieldPosition, sidebargroup.FieldID)).IDs(ctx)
			if err != nil {
				return err
			}
			if !slices.Equal(before, order.ProjectIDs) {
				entstore.MarkChangeAfterCommit(ctx, tx)
			}
		}
		if err := setProjectSidebarPositions(order.ProjectIDs, func(id string, position int64) error {
			return tx.SidebarGroup.UpdateOneID(id).Where(sidebargroup.AccountIDEQ(account)).SetPosition(position).Exec(ctx)
		}); err != nil {
			return err
		}
		if err := setProjectSidebarConversationPositions(ctx, tx, account, order.ConversationIDs); err != nil {
			return err
		}
		if order.FromAgent && order.Sort != "" {
			return setProjectSidebarSort(ctx, tx, account, order.Sort, order.ConversationIDs != nil)
		}
		return nil
	})
}

func validateProjectSidebarOrder(ctx context.Context, tx *ent.Tx, account string, order SidebarOrder) error {
	if order.ProjectIDs != nil {
		ids, err := tx.SidebarGroup.Query().Where(sidebargroup.AccountIDEQ(account)).IDs(ctx)
		if err != nil {
			return err
		}
		if !completeSidebarOrder(order.ProjectIDs, ids) {
			return ErrProjectSettingsInvalid
		}
	}
	if order.ConversationIDs != nil {
		ids, err := sidebarConversations(tx, account).IDs(ctx)
		if err != nil {
			return err
		}
		if !completeSidebarOrder(order.ConversationIDs, ids) {
			return ErrProjectSettingsInvalid
		}
	}
	return nil
}

func completeSidebarOrder(order, current []string) bool {
	if len(order) != len(current) {
		return false
	}
	remaining := make(map[string]bool, len(current))
	for _, id := range current {
		remaining[id] = true
	}
	for _, id := range order {
		if !remaining[id] {
			return false
		}
		delete(remaining, id)
	}
	return true
}

func sidebarConversations(tx *ent.Tx, account string) *ent.ConversationQuery {
	return tx.Conversation.Query().Where(conversation.AccountIDEQ(account), conversation.KindEQ(conversation.KindOrdinary),
		conversation.ArchivedEQ(false), conversation.TemporaryEQ(false))
}

func setProjectSidebarConversationPositions(ctx context.Context, tx *ent.Tx, account string, ids []string) error {
	if len(ids) > 0 && entstore.TrackingCommittedChanges(ctx) {
		before, err := sidebarConversations(tx, account).Order(ent.Asc(conversation.FieldManualOrder, conversation.FieldID)).IDs(ctx)
		if err != nil {
			return err
		}
		if !slices.Equal(before, ids) {
			entstore.MarkChangeAfterCommit(ctx, tx)
		}
	}
	return setProjectSidebarPositions(ids, func(id string, position int64) error {
		return tx.Conversation.UpdateOneID(id).Where(conversation.AccountIDEQ(account), conversation.KindEQ(conversation.KindOrdinary),
			conversation.ArchivedEQ(false), conversation.TemporaryEQ(false)).SetManualOrder(position).Exec(ctx)
	})
}

func setProjectSidebarPositions(ids []string, set func(string, int64) error) error {
	seen := make(map[string]bool, len(ids))
	for i, id := range ids {
		if seen[id] {
			return ErrProjectSettingsInvalid
		}
		seen[id] = true
		if err := set(id, int64(i)); err != nil {
			return err
		}
	}
	return nil
}

func setProjectSidebarSort(ctx context.Context, tx *ent.Tx, account, sort string, orderedConversations bool) error {
	row, err := tx.AccountPreference.Query().Where(accountpreference.AccountIDEQ(account)).Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	var settings map[string]json.RawMessage
	if row != nil && len(row.Sidebar) > 0 {
		if err := json.Unmarshal(row.Sidebar, &settings); err != nil {
			return err
		}
	}
	if settings == nil {
		settings = map[string]json.RawMessage{
			"showPinned": json.RawMessage("true"), "showGroups": json.RawMessage("true"), "showEmptyGroups": json.RawMessage("true"),
		}
	}
	var previousSort string
	_ = json.Unmarshal(settings["sort"], &previousSort)
	if (previousSort == "manual") != (sort == "manual") {
		entstore.MarkChangeAfterCommit(ctx, tx)
	}
	settings["sort"] = json.RawMessage(strconv.Quote(sort))
	if sort == "manual" {
		if !orderedConversations && string(settings["manualInitialized"]) != "true" && string(settings["manual_initialized"]) != "true" {
			ids, err := sidebarConversations(tx, account).
				Order(ent.Desc(conversation.FieldUpdatedAt), ent.Asc(conversation.FieldID)).IDs(ctx)
			if err != nil {
				return err
			}
			if err := setProjectSidebarConversationPositions(ctx, tx, account, ids); err != nil {
				return err
			}
		}
		delete(settings, "manual_initialized")
		settings["manualInitialized"] = json.RawMessage("true")
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	if row == nil {
		return tx.AccountPreference.Create().SetAccountID(account).SetSidebar(raw).SetSidebarVersion(1).Exec(ctx)
	}
	return tx.AccountPreference.UpdateOneID(row.ID).SetSidebar(raw).AddSidebarVersion(1).Exec(ctx)
}
