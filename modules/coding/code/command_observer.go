package coding

import (
	"clara/pkg/model"
	"clara/pkg/tool/shell"
)

func (c *Conversation) shellTool(workspace Workspace) model.AgentTool {
	commands := shell.NewCommands(runner{workspace, shell.NewLocal()})
	commands.BufferBytes = c.Host.Config.Tools.Shell.BufferBytes
	return commands.Shell()
}
