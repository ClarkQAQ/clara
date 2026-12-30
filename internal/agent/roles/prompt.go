package roles

type Role string

const (
	CodingRole     Role = "coding"
	ResidentRole   Role = "resident"
	ResearcherRole Role = "researcher"
	GeneralRole    Role = "general"
	VerifierRole   Role = "verifier"
)

func (r Role) Subagent() bool {
	return r == ResearcherRole || r == GeneralRole || r == VerifierRole || r == "explorer" || r == "reviewer"
}

func (r Role) CanSelectWorkspace(plan bool) bool {
	return !r.Subagent() || r == GeneralRole || r == VerifierRole || r == "explorer" || r == "reviewer" || plan
}
