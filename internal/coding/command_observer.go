package coding

import (
	"clara/pkg/model"
	"clara/pkg/tool"
)

func (c *Conversation) bashTool(workspace Workspace) model.AgentTool {
	commands := tool.NewCommands(runner{workspace, tool.NewLocal()})
	commands.BufferBytes = c.Host.Config.Tools.Bash.BufferBytes
	return commands.Bash()
}
