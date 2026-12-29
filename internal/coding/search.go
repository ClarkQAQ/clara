package coding

import "clara/pkg/tool/files"

func (w Workspace) files() *files.Files {
	return files.New(w.toolFS())
}
