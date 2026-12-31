package turn

import "time"

type TickOrganizationReport struct {
	Summary           string
	NextAfter         time.Duration
	OnlyIfNewMessages bool
	CheckedFollowIDs  []string
}

type TickResidentResult struct {
	TickOrganizationReport
	Acted         bool
	EffectStarted bool
}
