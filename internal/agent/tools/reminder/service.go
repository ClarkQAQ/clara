package reminder

import "clara/internal/agent/host"

type Service struct {
	*host.Calendars `do:""`
}
