package workspace

import (
	"clara/internal/selected/chat/agent/shell"
	"clara/internal/selected/chat/agent/source"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/tool"
)

func (s *Service) RunWorkspaceFiles(j turnstate.Job, cwd func() string) agentfs.Files {
	return agentfs.Files{
		Store: s.Blobs, Devices: s.Devices, Account: j.Account, LocalRoot: turnstate.WorkspaceRoot(j.Project), CwdSource: cwd,
		RemoteAllowed: j.RemoteWorkspaceAllowed(), PlainMountPaths: j.Kind == "ordinary",
		WorkspaceOptions: s.WorkspaceOptions(j),
	}
}

func (s *Service) WorkspaceTools(j turnstate.Job, initial string) (agentfs.Files, []tool.Tool) {
	cwd := agentfs.WorkspaceCwd(initial, turnstate.WorkspaceRoot(j.Project))
	files := s.RunWorkspaceFiles(j, func() string { return cwd })
	items := []tool.Tool{source.List(s.Devices, j.Account, files.RemoteAllowed)}
	if files.RemoteAllowed {
		items = append(items, shell.New(files))
	}
	return files, items
}
