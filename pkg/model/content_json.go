package model

import (
	"encoding/json"
	"errors"
	"fmt"
)

// All model variants use the same envelope. Payloads keep the historical
// field names and omissions, including fields used only at runtime.
type contentJSON struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

func marshalContent(kind string, payload any) ([]byte, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return json.Marshal(contentJSON{Type: kind, Data: data})
}

func unmarshalData[T any](data []byte, dst *T) error {
	var envelope contentJSON
	if err := json.Unmarshal(data, &envelope); err != nil {
		return err
	}
	var value T
	if err := json.Unmarshal(envelope.Data, &value); err != nil {
		return err
	}
	*dst = value
	return nil
}

type textContentData struct {
	Text             string           `json:"text"`
	ProviderMetadata ProviderMetadata `json:"provider_metadata,omitempty"`
}

func (t TextContent) MarshalJSON() ([]byte, error) {
	return marshalContent(string(t.GetType()), textContentData(t))
}

func (t *TextContent) UnmarshalJSON(data []byte) error {
	return unmarshalData(data, (*textContentData)(t))
}

func (r ReasoningContent) MarshalJSON() ([]byte, error) {
	return marshalContent(string(r.GetType()), textContentData(r))
}

func (r *ReasoningContent) UnmarshalJSON(data []byte) error {
	return unmarshalData(data, (*textContentData)(r))
}

type fileContentData struct {
	MediaType        string           `json:"media_type"`
	Data             []byte           `json:"data"`
	ProviderMetadata ProviderMetadata `json:"provider_metadata,omitempty"`
}

func (f FileContent) MarshalJSON() ([]byte, error) {
	return marshalContent(string(f.GetType()), fileContentData(f))
}

func (f *FileContent) UnmarshalJSON(data []byte) error {
	return unmarshalData(data, (*fileContentData)(f))
}

type sourceContentData struct {
	SourceType       SourceType       `json:"source_type"`
	ID               string           `json:"id"`
	URL              string           `json:"url,omitempty"`
	Title            string           `json:"title,omitempty"`
	MediaType        string           `json:"media_type,omitempty"`
	Filename         string           `json:"filename,omitempty"`
	ProviderMetadata ProviderMetadata `json:"provider_metadata,omitempty"`
}

func (s SourceContent) MarshalJSON() ([]byte, error) {
	return marshalContent(string(s.GetType()), sourceContentData(s))
}

func (s *SourceContent) UnmarshalJSON(data []byte) error {
	return unmarshalData(data, (*sourceContentData)(s))
}

type toolCallContentData struct {
	ToolCallID       string           `json:"tool_call_id"`
	ToolName         string           `json:"tool_name"`
	Input            string           `json:"input"`
	ProviderExecuted bool             `json:"provider_executed"`
	ProviderMetadata ProviderMetadata `json:"provider_metadata,omitempty"`
	Invalid          bool             `json:"invalid,omitempty"`
	ValidationError  *string          `json:"validation_error,omitempty"`
}

func (t ToolCallContent) MarshalJSON() ([]byte, error) {
	var validationErrMsg *string
	if t.ValidationError != nil {
		msg := t.ValidationError.Error()
		validationErrMsg = &msg
	}
	return marshalContent(string(t.GetType()), toolCallContentData{
		ToolCallID:       t.ToolCallID,
		ToolName:         t.ToolName,
		Input:            t.Input,
		ProviderExecuted: t.ProviderExecuted,
		ProviderMetadata: t.ProviderMetadata,
		Invalid:          t.Invalid,
		ValidationError:  validationErrMsg,
	})
}

func (t *ToolCallContent) UnmarshalJSON(data []byte) error {
	var aux toolCallContentData
	if err := unmarshalData(data, &aux); err != nil {
		return err
	}

	t.ToolCallID = aux.ToolCallID
	t.ToolName = aux.ToolName
	t.Input = aux.Input
	t.ProviderExecuted = aux.ProviderExecuted
	t.Invalid = aux.Invalid
	if aux.ValidationError != nil {
		t.ValidationError = errors.New(*aux.ValidationError)
	}

	t.ProviderMetadata = aux.ProviderMetadata

	return nil
}

type toolResultContentData[T any] struct {
	ToolCallID       string           `json:"tool_call_id"`
	ToolName         string           `json:"tool_name"`
	Result           T                `json:"result"`
	ClientMetadata   string           `json:"client_metadata,omitempty"`
	ProviderExecuted bool             `json:"provider_executed"`
	ProviderMetadata ProviderMetadata `json:"provider_metadata,omitempty"`
}

func (t ToolResultContent) MarshalJSON() ([]byte, error) {
	return marshalContent(string(t.GetType()), toolResultContentData[ToolResultOutputContent]{
		ToolCallID:       t.ToolCallID,
		ToolName:         t.ToolName,
		Result:           t.Result,
		ClientMetadata:   t.ClientMetadata,
		ProviderExecuted: t.ProviderExecuted,
		ProviderMetadata: t.ProviderMetadata,
	})
}

func (t *ToolResultContent) UnmarshalJSON(data []byte) error {
	var aux toolResultContentData[json.RawMessage]
	if err := unmarshalData(data, &aux); err != nil {
		return err
	}

	t.ToolCallID = aux.ToolCallID
	t.ToolName = aux.ToolName
	t.ClientMetadata = aux.ClientMetadata
	t.ProviderExecuted = aux.ProviderExecuted

	// Unmarshal the Result field
	result, err := UnmarshalToolResultOutputContent(aux.Result)
	if err != nil {
		return fmt.Errorf("failed to unmarshal tool result output: %w", err)
	}
	t.Result = result

	t.ProviderMetadata = aux.ProviderMetadata

	return nil
}

type toolResultOutputContentTextData ToolResultOutputContentText

func (t ToolResultOutputContentText) MarshalJSON() ([]byte, error) {
	return marshalContent(string(t.GetType()), toolResultOutputContentTextData(t))
}

func (t *ToolResultOutputContentText) UnmarshalJSON(data []byte) error {
	return unmarshalData(data, (*toolResultOutputContentTextData)(t))
}

type toolResultOutputContentErrorData struct {
	Error string `json:"error"`
}

func (t ToolResultOutputContentError) MarshalJSON() ([]byte, error) {
	errMsg := ""
	if t.Error != nil {
		errMsg = t.Error.Error()
	}
	return marshalContent(string(t.GetType()), toolResultOutputContentErrorData{
		Error: errMsg})
}

func (t *ToolResultOutputContentError) UnmarshalJSON(data []byte) error {
	var temp toolResultOutputContentErrorData
	if err := unmarshalData(data, &temp); err != nil {
		return err
	}
	if temp.Error != "" {
		t.Error = errors.New(temp.Error)
	}
	return nil
}

type toolResultOutputContentMediaData ToolResultOutputContentMedia

func (t ToolResultOutputContentMedia) MarshalJSON() ([]byte, error) {
	return marshalContent(string(t.GetType()), toolResultOutputContentMediaData(t))
}

func (t *ToolResultOutputContentMedia) UnmarshalJSON(data []byte) error {
	return unmarshalData(data, (*toolResultOutputContentMediaData)(t))
}

type textPartData struct {
	Text            string          `json:"text"`
	ProviderOptions ProviderOptions `json:"provider_options,omitempty"`
}

func (t TextPart) MarshalJSON() ([]byte, error) {
	return marshalContent(string(t.GetType()), textPartData{
		Text:            t.Text,
		ProviderOptions: t.ProviderOptions,
	})
}

func (t *TextPart) UnmarshalJSON(data []byte) error {
	var aux textPartData
	if err := unmarshalData(data, &aux); err != nil {
		return err
	}

	t.Text = aux.Text
	t.ProviderOptions = aux.ProviderOptions

	return nil
}

type reasoningPartData struct {
	Text            string          `json:"text"`
	ItemID          string          `json:"item_id,omitempty"`
	Encrypted       *string         `json:"encrypted,omitempty"`
	ProviderOptions ProviderOptions `json:"provider_options,omitempty"`
}

func (r ReasoningPart) MarshalJSON() ([]byte, error) {
	return marshalContent(string(r.GetType()), reasoningPartData(r))
}

func (r *ReasoningPart) UnmarshalJSON(data []byte) error {
	return unmarshalData(data, (*reasoningPartData)(r))
}

type filePartData struct {
	Filename        string          `json:"filename"`
	Data            []byte          `json:"data"`
	MediaType       string          `json:"media_type"`
	ProviderOptions ProviderOptions `json:"provider_options,omitempty"`
}

func (f FilePart) MarshalJSON() ([]byte, error) {
	return marshalContent(string(f.GetType()), filePartData(f))
}

func (f *FilePart) UnmarshalJSON(data []byte) error {
	return unmarshalData(data, (*filePartData)(f))
}

type toolCallPartData struct {
	ToolCallID       string          `json:"tool_call_id"`
	ToolName         string          `json:"tool_name"`
	Input            string          `json:"input"`
	ProviderExecuted bool            `json:"provider_executed"`
	ProviderOptions  ProviderOptions `json:"provider_options,omitempty"`
}

func (t ToolCallPart) MarshalJSON() ([]byte, error) {
	return marshalContent(string(t.GetType()), toolCallPartData(t))
}

func (t *ToolCallPart) UnmarshalJSON(data []byte) error {
	return unmarshalData(data, (*toolCallPartData)(t))
}

type toolResultPartData[T any] struct {
	ToolCallID       string          `json:"tool_call_id"`
	Output           T               `json:"output"`
	ProviderExecuted bool            `json:"provider_executed"`
	ProviderOptions  ProviderOptions `json:"provider_options,omitempty"`
	ClientMetadata   string          `json:"client_metadata,omitempty"`
}

func (t ToolResultPart) MarshalJSON() ([]byte, error) {
	return marshalContent(string(t.GetType()), toolResultPartData[ToolResultOutputContent](t))
}

func (t *ToolResultPart) UnmarshalJSON(data []byte) error {
	var aux toolResultPartData[json.RawMessage]
	if err := unmarshalData(data, &aux); err != nil {
		return err
	}

	t.ToolCallID = aux.ToolCallID
	t.ProviderExecuted = aux.ProviderExecuted
	t.ClientMetadata = aux.ClientMetadata

	// Unmarshal the Output field
	output, err := UnmarshalToolResultOutputContent(aux.Output)
	if err != nil {
		return fmt.Errorf("failed to unmarshal tool result output: %w", err)
	}
	t.Output = output

	t.ProviderOptions = aux.ProviderOptions

	return nil
}

type functionToolData struct {
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	InputSchema     map[string]any  `json:"input_schema"`
	ProviderOptions ProviderOptions `json:"provider_options,omitempty"`
}

func (f FunctionTool) MarshalJSON() ([]byte, error) {
	return marshalContent(string(f.GetType()), functionToolData{
		Name:            f.Name,
		Description:     f.Description,
		InputSchema:     f.InputSchema,
		ProviderOptions: f.ProviderOptions,
	})
}

func (f *FunctionTool) UnmarshalJSON(data []byte) error {
	var aux functionToolData
	if err := unmarshalData(data, &aux); err != nil {
		return err
	}

	f.Name = aux.Name
	f.Description = aux.Description
	f.InputSchema = aux.InputSchema
	f.ProviderOptions = aux.ProviderOptions

	return nil
}

type providerDefinedToolData ProviderDefinedTool

func (p ProviderDefinedTool) MarshalJSON() ([]byte, error) {
	return marshalContent(string(p.GetType()), providerDefinedToolData(p))
}

func (p *ProviderDefinedTool) UnmarshalJSON(data []byte) error {
	return unmarshalData(data, (*providerDefinedToolData)(p))
}

// UnmarshalJSON implements json.Unmarshaler for Message.
func (m *Message) UnmarshalJSON(data []byte) error {
	var aux struct {
		Role            MessageRole       `json:"role"`
		Content         []json.RawMessage `json:"content"`
		ProviderOptions ProviderOptions   `json:"provider_options"`
		Metadata        *MessageMetadata  `json:"metadata,omitempty"`
	}

	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}

	m.Role = aux.Role
	m.Content = make([]MessagePart, len(aux.Content))
	for i, rawPart := range aux.Content {
		part, err := UnmarshalMessagePart(rawPart)
		if err != nil {
			return fmt.Errorf("failed to unmarshal message part at index %d: %w", i, err)
		}
		m.Content[i] = part
	}

	m.ProviderOptions = aux.ProviderOptions
	m.Metadata = aux.Metadata

	return nil
}

// UnmarshalTool unmarshals JSON into the appropriate Tool type.
func UnmarshalTool(data []byte) (Tool, error) {
	var tj contentJSON
	if err := json.Unmarshal(data, &tj); err != nil {
		return nil, err
	}

	switch ToolType(tj.Type) {
	case ToolTypeFunction:
		var tool FunctionTool
		if err := tool.UnmarshalJSON(data); err != nil {
			return nil, err
		}
		return tool, nil
	case ToolTypeProviderDefined:
		var tool ProviderDefinedTool
		if err := tool.UnmarshalJSON(data); err != nil {
			return nil, err
		}
		return tool, nil
	default:
		return nil, fmt.Errorf("unknown tool type: %s", tj.Type)
	}
}

// UnmarshalContent unmarshals JSON into the appropriate Content type.
func UnmarshalContent(data []byte) (Content, error) {
	var cj contentJSON
	if err := json.Unmarshal(data, &cj); err != nil {
		return nil, err
	}

	switch ContentType(cj.Type) {
	case ContentTypeText:
		var content TextContent
		if err := content.UnmarshalJSON(data); err != nil {
			return nil, err
		}
		return content, nil
	case ContentTypeReasoning:
		var content ReasoningContent
		if err := content.UnmarshalJSON(data); err != nil {
			return nil, err
		}
		return content, nil
	case ContentTypeFile:
		var content FileContent
		if err := content.UnmarshalJSON(data); err != nil {
			return nil, err
		}
		return content, nil
	case ContentTypeSource:
		var content SourceContent
		if err := content.UnmarshalJSON(data); err != nil {
			return nil, err
		}
		return content, nil
	case ContentTypeToolCall:
		var content ToolCallContent
		if err := content.UnmarshalJSON(data); err != nil {
			return nil, err
		}
		return content, nil
	case ContentTypeToolResult:
		var content ToolResultContent
		if err := content.UnmarshalJSON(data); err != nil {
			return nil, err
		}
		return content, nil
	default:
		return nil, fmt.Errorf("unknown content type: %s", cj.Type)
	}
}

// UnmarshalMessagePart unmarshals JSON into the appropriate MessagePart type.
func UnmarshalMessagePart(data []byte) (MessagePart, error) {
	var mpj contentJSON
	if err := json.Unmarshal(data, &mpj); err != nil {
		return nil, err
	}

	switch ContentType(mpj.Type) {
	case ContentTypeText:
		var part TextPart
		if err := part.UnmarshalJSON(data); err != nil {
			return nil, err
		}
		return part, nil
	case ContentTypeReasoning:
		var part ReasoningPart
		if err := part.UnmarshalJSON(data); err != nil {
			return nil, err
		}
		return part, nil
	case ContentTypeFile:
		var part FilePart
		if err := part.UnmarshalJSON(data); err != nil {
			return nil, err
		}
		return part, nil
	case ContentTypeToolCall:
		var part ToolCallPart
		if err := part.UnmarshalJSON(data); err != nil {
			return nil, err
		}
		return part, nil
	case ContentTypeToolResult:
		var part ToolResultPart
		if err := part.UnmarshalJSON(data); err != nil {
			return nil, err
		}
		return part, nil
	default:
		return nil, fmt.Errorf("unknown message part type: %s", mpj.Type)
	}
}

// UnmarshalToolResultOutputContent unmarshals JSON into the appropriate ToolResultOutputContent type.
func UnmarshalToolResultOutputContent(data []byte) (ToolResultOutputContent, error) {
	if len(data) == 0 || string(data) == "null" {
		return nil, nil
	}

	var troj contentJSON
	if err := json.Unmarshal(data, &troj); err != nil {
		return nil, err
	}

	switch ToolResultContentType(troj.Type) {
	case ToolResultContentTypeText:
		var content ToolResultOutputContentText
		if err := content.UnmarshalJSON(data); err != nil {
			return nil, err
		}
		return content, nil
	case ToolResultContentTypeError:
		var content ToolResultOutputContentError
		if err := content.UnmarshalJSON(data); err != nil {
			return nil, err
		}
		return content, nil
	case ToolResultContentTypeMedia:
		var content ToolResultOutputContentMedia
		if err := content.UnmarshalJSON(data); err != nil {
			return nil, err
		}
		return content, nil
	default:
		return nil, fmt.Errorf("unknown tool result output content type: %s", troj.Type)
	}
}
