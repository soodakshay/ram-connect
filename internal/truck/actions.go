package truck

import "ram-connect/internal/uconnect"

// Action is something the app can ask the truck to do.
type Action string

const (
	Lock   Action = "lock"
	Unlock Action = "unlock"
	Start  Action = "start"
	Stop   Action = "stop"
	Honk   Action = "honk"
	Vent   Action = "vent"
	Locate Action = "locate"
)

// commandsByAction is the whole list of what the app can send. Wiping
// personal data and the crank inhibitor are left out on purpose.
var commandsByAction = map[Action]uconnect.Command{
	Lock:   uconnect.LockDoors,
	Unlock: uconnect.UnlockDoors,
	Start:  uconnect.StartEngine,
	Stop:   uconnect.StopEngine,
	Honk:   uconnect.HonkAndFlash,
	Vent:   uconnect.Ventilate,
	Locate: uconnect.Locate,
}

// ParseAction reads an action name from the app.
func ParseAction(name string) (Action, bool) {
	action := Action(name)
	_, known := commandsByAction[action]
	return action, known
}
