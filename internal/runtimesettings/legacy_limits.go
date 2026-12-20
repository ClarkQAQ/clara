package runtimesettings

// LegacyLimits were once stored on the runtime settings singleton.
type LegacyLimits struct {
	ToolLimits
	ModelLimits
	WikiBytes           int64 `json:"wiki_bytes,omitzero"`
	QuestionCount       int64 `json:"question_count,omitzero"`
	QuestionOptions     int64 `json:"question_options,omitzero"`
	OfficeExpandedBytes int64 `json:"office_expanded_bytes,omitzero"`
}
