package dashboard

import "time"

const (
	endedByItself    = "itself"
	endedByTerm      = "SIGTERM"
	endedByKill      = "SIGKILL after SIGTERM"
	endedByGroupKill = "the group's kill"
)

var browserTermBudget = 10 * time.Second
