package coding

import (
	"context"
	"encoding/json"

	session "clara/internal/selected/coding/code/store"
)

func (c *Conversation) publishActivity(activity session.ToolActivity) error {
	c.sessionMu.RLock()
	defer c.sessionMu.RUnlock()
	return c.Session.Emit(context.Background(), "tool.activity", activity)
}

func (c *Conversation) terminalSummaries(ctx context.Context) []json.RawMessage {
	if c.TerminalManager == nil {
		return nil
	}
	body, err := c.TerminalManager.Action(ctx, "view/context", true, []byte(`{"op":"list"}`))
	var state struct{ Windows []json.RawMessage }
	if err != nil || json.Unmarshal(body, &state) != nil {
		return nil
	}
	return state.Windows
}
