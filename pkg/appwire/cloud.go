package appwire

// Desktop-only headers associate a prediction with the model route that
// produced its source. They are consumed before forwarding upstream.
const (
	PromptSuggestionHeader = "Clara-Prompt-Suggestion"
	SuggestionRouteHeader  = "Clara-Suggestion-Route"
)

type CloudCatalog struct {
	DefaultAlias string       `json:"default_alias"`
	Models       []CloudModel `json:"models"`
}

type CloudModel struct {
	Alias           string           `json:"alias"`
	DisplayName     string           `json:"display_name"`
	ContextWindow   int64            `json:"context_window"`
	MaxOutputTokens int64            `json:"max_output_tokens"`
	Compaction      *CloudCompaction `json:"compaction,omitempty"`
	Modalities      []string         `json:"modalities"`
	ReasoningLevels []ReasoningLevel `json:"reasoning_levels"`
	ReplayReasoning bool             `json:"replay_reasoning,omitempty"`
}

type ReasoningLevel struct {
	Level       string `json:"level"`
	DisplayName string `json:"display_name"`
}

type CloudCompaction struct {
	ReserveTokens    int64 `json:"reserve_tokens"`
	BackgroundTokens int64 `json:"background_tokens"`
	KeepRecentTokens int64 `json:"keep_recent_tokens"`
}
