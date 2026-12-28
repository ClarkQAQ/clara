package agent

import (
	"context"
	"encoding/json"

	"clara/ent/cloud/accountpreference"
	"clara/ent/cloud/conversation"
	"clara/pkg/core"
	"clara/pkg/tool"
)

type groupPreferences struct {
	ToolGroups core.ToolGroups `json:"toolGroups"`
}

// Resolve both scopes for each model request, including a restored task. No
// account defaults are copied into a conversation or its checkpoints.
func (s *Service) effectiveToolGroups(ctx context.Context, j job, role agentRole) (core.ToolGroups, error) {
	var global, session groupPreferences
	if j.conversation == "" || j.account == "" {
		return nil, nil
	}
	prefs, err := s.DB.AccountPreference.Query().Where(accountpreference.AccountIDEQ(j.account)).Select(accountpreference.FieldComposer).All(ctx)
	if err != nil {
		return nil, err
	}
	if len(prefs) != 0 && len(prefs[0].Composer) != 0 {
		if err := json.Unmarshal(prefs[0].Composer, &global); err != nil {
			return nil, err
		}
	}
	row, err := s.DB.Conversation.Query().Where(conversation.IDEQ(j.conversation), conversation.AccountIDEQ(j.account)).Select(conversation.FieldMeta).Only(ctx)
	if err != nil {
		return nil, err
	}
	if len(row.Meta) != 0 {
		if err := json.Unmarshal(row.Meta, &session); err != nil {
			return nil, err
		}
	}
	groups := global.ToolGroups.With(session.ToolGroups)
	if role == verifierRole {
		groups["codemode"] = true
	}
	return groups, nil
}

func groupedTools(items []tool.Tool, groups core.ToolGroups) []tool.Tool {
	var catalog []tool.Tool
	for _, item := range items {
		if item.Info().Name == "manage_conversations" {
			catalog = append(catalog, managementCatalog(item, groups)...)
		} else {
			catalog = append(catalog, item)
		}
	}
	return groups.Filter(catalog)
}
