package truck

import (
	"context"
	"errors"
	"time"

	"ram-connect/internal/store"
	"ram-connect/internal/uconnect"
)

// Where the door state shown came from.
const (
	DoorsFromReport  = "report"
	DoorsFromCommand = "command"
)

// The newest commands looked through for a lock, unlock, start or stop Ram
// confirmed.
const commandsLooked = 20

// DoorState is whether the truck is locked, by the newest word on it: the
// truck's own report, or a lock or unlock Ram confirmed since. The truck
// sends no report after a command (Dec 8), so the report alone showed the
// doors as they were hours before a lock that worked.
type DoorState struct {
	Locked bool `json:"locked"`
	// At is when the report was made or the command was done. A report
	// without a time leaves it out.
	At     time.Time `json:"at,omitzero"`
	Source string    `json:"source"`
}

// doorState is the newer of the truck's report and the last lock or unlock
// Ram confirmed among records. It's nil when neither says anything.
func doorState(status uconnect.Status, records []store.CommandRecord) *DoorState {
	reported := reportedDoorState(status)
	confirmed := confirmedDoorCommand(records)
	if confirmed != nil && (reported == nil || confirmed.At.After(reported.At)) {
		return confirmed
	}
	return reported
}

func reportedDoorState(status uconnect.Status) *DoorState {
	if len(status.Doors) == 0 {
		return nil
	}
	state := &DoorState{Locked: allLocked(status.Doors), Source: DoorsFromReport}
	if status.DoorsReportedAt != nil {
		state.At = *status.DoorsReportedAt
	}
	return state
}

func allLocked(doors []uconnect.Door) bool {
	for _, door := range doors {
		if !door.Locked {
			return false
		}
	}
	return true
}

// recentCommands are the newest commands in the log, for the doors and the
// engine. Trouble reading the log only means the truck's report is used.
func (t *Truck) recentCommands(ctx context.Context, vin string) []store.CommandRecord {
	if t.activity == nil {
		return nil
	}
	records, err := t.activity.log.RecentCommands(ctx, vin, commandsLooked)
	if err != nil {
		t.activity.noteCommandLogTrouble(err)
		return nil
	}
	return records
}

// confirmedDoorCommand is the newest lock or unlock among records that Ram
// said worked.
func confirmedDoorCommand(records []store.CommandRecord) *DoorState {
	var newest *DoorState
	for _, record := range records {
		state, confirmed := doorStateAfter(record)
		if confirmed && (newest == nil || state.At.After(newest.At)) {
			newest = &state
		}
	}
	return newest
}

// doorStateAfter is how a lock or unlock left the doors, when Ram said it
// worked.
func doorStateAfter(record store.CommandRecord) (DoorState, bool) {
	if record.Outcome.State != uconnect.CommandSucceeded {
		return DoorState{}, false
	}
	var locked bool
	switch Action(record.Action) {
	case Lock:
		locked = true
	case Unlock:
		locked = false
	default:
		return DoorState{}, false
	}
	return DoorState{Locked: locked, At: doneAt(record), Source: DoorsFromCommand}, true
}

// doneAt is when Ram said the command was done, or when it was sent if
// that wasn't kept.
func doneAt(record store.CommandRecord) time.Time {
	if record.Outcome.At.IsZero() {
		return record.SentAt
	}
	return record.Outcome.At
}

// noteCommandLogTrouble logs a failed read of the command log, unless the
// browser gave up on the request.
func (a *activityKeeper) noteCommandLogTrouble(err error) {
	if errors.Is(err, context.Canceled) {
		a.logger.Debug("The app stopped waiting while the doors and engine were being worked out")
		return
	}
	a.logger.Warn("Couldn't read the command log, so the doors and engine are as the truck last reported", "error", err)
}
