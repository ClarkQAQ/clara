package appwire

import "encoding/json"

type SearchQuery struct {
	Query       string           `json:"query,omitempty" description:"Optional case-sensitive literal text, up to 1024 Unicode characters after trimming."`
	Scope       string           `json:"scope,omitempty" enum:"current,project," description:"Omit for the current session."`
	Cursor      *SearchCursor    `json:"cursor,omitempty" description:"Pass next here to page by turn. Omit with after or occurrences=true."`
	Occurrences bool             `json:"occurrences,omitempty" description:"Return every matching occurrence instead of one match per turn."`
	After       *MessagePosition `json:"after,omitempty" description:"Pass nextOccurrence unchanged, including sessionId. Implies occurrences=true. Omit cursor."`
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
	Sequence  int64  `json:"sequence"`
	Offset    int    `json:"offset"`
	Coverage  string `json:"coverage"`
}

type SearchPage struct {
	Matches           []SearchMatch    `json:"matches"`
	Next              *SearchCursor    `json:"next,omitempty"`
	NextOccurrence    *MessagePosition `json:"nextOccurrence,omitempty"`
	IncompleteHistory bool             `json:"incompleteHistory,omitempty"`
}

type MessagePosition struct {
	SessionID string `json:"sessionId,omitempty" description:"Session returned by clara__context__list. Defaults to this session."`
	TurnID    string `json:"turnId" description:"Turn ID from the match."`
	Sequence  int64  `json:"sequence" minimum:"1" description:"Stable message sequence from the match."`
	Offset    int    `json:"offset" minimum:"0" description:"Zero-based Unicode character offset within this message."`
}

func (m SearchMatch) Position() MessagePosition {
	return MessagePosition{SessionID: m.SessionID, TurnID: m.TurnID, Sequence: m.Sequence, Offset: m.Offset}
}

type MessageQuery struct {
	Anchor MessagePosition `json:"anchor" description:"Use a search result position or a previous, next, earlier or continue position."`
}

type VisibleMessage struct {
	Position        MessagePosition `json:"position"`
	Role            string          `json:"role"`
	Kind            string          `json:"kind"`
	Text            string          `json:"text"`
	Coverage        string          `json:"coverage"`
	TotalChars      int             `json:"totalChars"`
	QuestionItemIDs []string        `json:"questionItemIds,omitempty"`
	Attachments     []Attachment    `json:"attachments,omitempty"`
}

type MessagePage struct {
	Message  VisibleMessage   `json:"message"`
	Previous *MessagePosition `json:"previous,omitempty"`
	Next     *MessagePosition `json:"next,omitempty"`
	Earlier  *MessagePosition `json:"earlier,omitempty"`
	Continue *MessagePosition `json:"continue,omitempty"`
}

type PendingSummary struct {
	Plan      bool            `json:"plan"`
	Questions *QuestionCounts `json:"questions"`
}

type QuestionCounts struct {
	Blocking int `json:"blocking"`
	Async    int `json:"async"`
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
	RuntimeMode                   string           `json:"runtimeMode,omitempty"`
	Model                         string           `json:"model"`
	Mode                          string           `json:"mode"`
	ContextWindow                 int64            `json:"contextWindow"`
	CompactionThreshold           int64            `json:"compactionThreshold"`
	BackgroundCompactionThreshold *int64           `json:"backgroundCompactionThreshold,omitempty"`
	Tokens                        ContextTokens    `json:"tokens"`
	Prompt                        []ContextMessage `json:"prompt"`
	PromptSections                []ContextPrompt  `json:"promptSections,omitempty"`
	Injections                    []ContextPrompt  `json:"injections,omitempty"`
	LastPrefix                    *ContextPrefix   `json:"lastPrefix,omitempty"`
	History                       []ContextMessage `json:"history"`
	Tools                         []ContextTool    `json:"tools"`
	HistoryTotal                  int              `json:"historyTotal"`
}

type ContextTokens struct {
	InputTokens   int64 `json:"inputTokens"`
	PromptTokens  int64 `json:"promptTokens"`
	HistoryTokens int64 `json:"historyTokens"`
	ToolTokens    int64 `json:"toolTokens"`
}
