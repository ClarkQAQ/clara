package turn

import (
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/tool"
)

func (j Resources) AppendRecognitionTools(tools []tool.Tool, files agentfs.Files) []tool.Tool {
	if j.Documents != nil {
		tools = append(tools, j.Documents.Tool(files))
	}
	if j.ASR != nil {
		tools = append(tools, j.ASR.Tool(files))
	}
	return tools
}
