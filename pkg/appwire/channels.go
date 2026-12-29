package appwire

import (
	"encoding/json"
	"time"

	"clara/pkg/model"
	"clara/pkg/tool/media"
	"clara/pkg/tool/ocr"
)

const ToolNameHeader = "Clara-Tool-Name"
const ToolBindingHeader = "Clara-Tool-Binding"

// Timeout returns the deadline for the selected channel in this catalog snapshot.
func (c CloudTools) Timeout(name, binding string) time.Duration {
	switch name {
	case media.ASRName:
		return c.ASRTimeout
	case media.SpeechName:
		return c.SpeechTimeout
	case media.ImageName:
		return c.ImageTimeout
	case ocr.ToolName:
		return c.OCRTimeout
	}
	for _, item := range c.Tools {
		if item.Info.Name == name && item.Binding == binding {
			return item.Info.Timeout
		}
	}
	return 0
}

// CloudTools is an account-scoped projection. It never includes upstream URLs or credentials.
type CloudTools struct {
	Tools         []CloudTool   `json:"tools,omitempty"`
	Image         bool          `json:"image,omitempty"`
	ASR           bool          `json:"asr,omitempty"`
	Voices        []string      `json:"voices,omitempty"`
	ASRTimeout    time.Duration `json:"asr_timeout_ns,omitempty"`
	SpeechTimeout time.Duration `json:"speech_timeout_ns,omitempty"`
	ImageTimeout  time.Duration `json:"image_timeout_ns,omitempty"`
	OCRPages      int           `json:"ocr_pages,omitempty"`
	OCRTimeout    time.Duration `json:"ocr_timeout_ns,omitempty"`
}

type CloudTool struct {
	Info         model.ToolInfo  `json:"info"`
	OutputSchema json.RawMessage `json:"output_schema,omitempty"`
	Server       string          `json:"server,omitempty"`
	Binding      string          `json:"binding,omitempty"`
}

// The desktop resolves the path and supplies the selected file's contents.
// A media operation never needs access to a desktop session or workspace.
type ChannelCall struct {
	Name    string          `json:"name"`
	Input   json.RawMessage `json:"input"`
	Binding string          `json:"binding,omitempty"`
	File    []byte          `json:"file,omitempty"`
}

type ChannelResult struct {
	Output      model.ToolResponse `json:"output"`
	ScriptValue json.RawMessage    `json:"script_value,omitempty"`
	File        []byte             `json:"file,omitempty"`
}
