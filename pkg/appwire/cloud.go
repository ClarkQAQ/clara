package appwire

type CloudCatalog struct {
	DefaultAlias string       `json:"default_alias"`
	Models       []CloudModel `json:"models"`
}

type CloudModel struct {
	Alias           string           `json:"alias"`
	DisplayName     string           `json:"display_name"`
	ContextWindow   int64            `json:"context_window"`
	MaxOutputTokens int64            `json:"max_output_tokens"`
	Modalities      []string         `json:"modalities"`
	ReasoningLevels []ReasoningLevel `json:"reasoning_levels"`
	ReplayReasoning bool             `json:"replay_reasoning,omitempty"`
}

type ReasoningLevel struct {
	Level       string `json:"level"`
	DisplayName string `json:"display_name"`
}
