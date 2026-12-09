package uconnect

import (
	"slices"
	"strings"
)

// Command is a remote command the truck accepts. Its fields are unexported
// so only the commands below can be sent. The ones that wipe personal data
// or stop the engine from cranking are deliberately missing.
type Command struct {
	name    string
	version string
	path    string
}

func (c Command) String() string {
	return c.name
}

var (
	LockDoors    = Command{name: "RDL", version: "v1", path: "remote/"}
	UnlockDoors  = Command{name: "RDU", version: "v1", path: "remote/"}
	StartEngine  = Command{name: "REON", version: "v1", path: "remote/"}
	StopEngine   = Command{name: "REOFF", version: "v1", path: "remote/"}
	HonkAndFlash = Command{name: "HBLF", version: "v1", path: "remote/"}
	Ventilate    = Command{name: "ACV", version: "v2", path: "remote/"}

	// Locate asks the truck to report where it is now. The answer shows up
	// in the last known location once the command is done.
	Locate = Command{name: "VF", version: "v1", path: "location/"}
)

// CommandState is how far a sent command has got.
type CommandState string

const (
	CommandPending   CommandState = "pending"
	CommandSucceeded CommandState = "succeeded"
	CommandFailed    CommandState = "failed"
)

// commandStateFrom reads the status word Ram reports for an operation. The
// words come from py-uconnect. A command the truck turned down can come
// back as just a reason code, like ERR_ACV_SOC (a vent refused, it seems
// over battery charge, Dec 8), so ERR_ anything is a failure too. Anything
// else means it's still going.
func commandStateFrom(status string) CommandState {
	word := strings.ToLower(status)
	switch {
	case slices.Contains(succeededWords, word):
		return CommandSucceeded
	case slices.Contains(failedWords, word), strings.HasPrefix(word, "err_"):
		return CommandFailed
	default:
		return CommandPending
	}
}

var (
	succeededWords = []string{"success", "succeeded", "completed", "complete"}
	failedWords    = []string{"failure", "failed", "error", "rejected", "timeout"}
)
