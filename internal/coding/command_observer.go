package coding

import (
	"clara/pkg/model"
	"clara/pkg/tool"
)

func (c *Conversation) shellTool(workspace Workspace) model.AgentTool {
	commands := tool.NewCommands(runner{workspace, tool.NewLocal()})
	commands.BufferBytes = c.Host.Config.Tools.Shell.BufferBytes
	return commands.Shell()
}
