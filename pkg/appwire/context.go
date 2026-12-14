package appwire

import "encoding/json"

type SearchQuery struct {
	Query  string        `json:"query" description:"Literal text to find in saved conversation messages."`
	Scope  string        `json:"scope,omitempty" description:"current or project. Defaults to the current session."`
	Cursor *SearchCursor `json:"cursor,omitempty" description:"Cursor returned by the previous page."`
}

type SearchCursor struct {
	SessionID string `json:"sessionId"`
	TurnID    string `json:"turnId"`
}

type SearchMatch struct {
	SessionID string `json:"sessionId"`
	TurnID    string `json:"turnId"`
	Role      string `json:"role"`
	Snippet   string `json:"snippet"`
}

type SearchPage struct {
	Matches []SearchMatch `json:"matches"`
	Next    *SearchCursor `json:"next,omitempty"`
}

type ContextMessage struct {
	Role string `json:"role"`
	Kind string `json:"kind,omitempty"`
	Text string `json:"text"`
}

type ContextTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

type ContextPrompt struct {
	Group     string `json:"group"`
	Kind      string `json:"kind"`
	Source    string `json:"source"`
	Scope     string `json:"scope,omitempty"`
	Role      string `json:"role"`
	Text      string `json:"text"`
	Operation string `json:"operation,omitempty"`
	Before    int64  `json:"before,omitempty"`
}

type ContextPrefix struct {
	Reason           string `json:"reason"`
	PreviousMessages int64  `json:"previousMessages"`
	MatchingMessages int64  `json:"matchingMessages"`
	MatchingTokens   int64  `json:"matchingTokens"`
	AdditionalTokens int64  `json:"additionalTokens"`
	ChangedFragments int64  `json:"changedFragments"`
	ChangedTokens    int64  `json:"changedTokens"`
}

type ContextSnapshot struct {
	RuntimeMode         string           `json:"runtimeMode,omitempty"`
	Model               string           `json:"model"`
	Mode                string           `json:"mode"`
	ContextWindow       int64            `json:"contextWindow"`
	CompactionThreshold int64            `json:"compactionThreshold"`
	Tokens              ContextTokens    `json:"tokens"`
	Prompt              []ContextMessage `json:"prompt"`
	PromptSections      []ContextPrompt  `json:"promptSections,omitempty"`
	Injections          []ContextPrompt  `json:"injections,omitempty"`
	LastPrefix          *ContextPrefix   `json:"lastPrefix,omitempty"`
	History             []ContextMessage `json:"history"`
	Tools               []ContextTool    `json:"tools"`
	HistoryTotal        int              `json:"historyTotal"`
}

type ContextTokens struct {
	InputTokens   int64 `json:"inputTokens"`
	PromptTokens  int64 `json:"promptTokens"`
	HistoryTokens int64 `json:"historyTokens"`
	ToolTokens    int64 `json:"toolTokens"`
}
