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

// CloudModelLimits carries effective byte and image budgets, including system defaults.
type CloudModelLimits struct {
	ModelRequestBytes int   `json:"model_request_bytes"`
	ImageBytes        int64 `json:"image_bytes"`
	ImagePixels       int64 `json:"image_pixels"`
	InputImages       int   `json:"input_images"`
	ImageOutputPixels int64 `json:"image_output_pixels"`
	ImageEdge         int   `json:"image_edge"`
}

type CloudModel struct {
	Limits            *CloudModelLimits `json:"limits,omitempty"`
	Alias             string            `json:"alias"`
	DisplayName       string            `json:"display_name"`
	AllRequestsPrompt string            `json:"all_requests_prompt,omitempty"`
	AgentPrompt       string            `json:"agent_prompt,omitempty"`
	ContextWindow     int64             `json:"context_window"`
	MaxOutputTokens   int64             `json:"max_output_tokens"`
	Compaction        *CloudCompaction  `json:"compaction,omitempty"`
	Modalities        []string          `json:"modalities"`
	ReasoningLevels   []ReasoningLevel  `json:"reasoning_levels"`
	ReplayReasoning   bool              `json:"replay_reasoning,omitempty"`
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
