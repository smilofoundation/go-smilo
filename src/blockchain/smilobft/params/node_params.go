package params

import "time"

const (
	// BootingTime is the approximate time the node might need to start all its services after it was shut down
	// by a crash or a restart.
	BootingTime = time.Minute * 2
)
