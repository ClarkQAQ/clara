package appwire

type SkillDraft struct {
	RequestID    string   `json:"requestId"`
	SessionID    string   `json:"sessionId"`
	TurnIDs      []string `json:"turnIds"`
	Scope        string   `json:"scope"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Instructions string   `json:"instructions"`
}

type SavedSkill struct {
	RequestID string `json:"requestId"`
	Source    string `json:"source"`
	Enabled   bool   `json:"enabled"`
}
