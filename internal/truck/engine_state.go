package truck

import (
	"time"

	"ram-connect/internal/store"
	"ram-connect/internal/uconnect"
)

// Where the engine state shown came from. EngineTimedOut means the newest
// word was "running" from longer ago than a remote start lasts, so it's
// taken to have stopped.
const (
	EngineFromReport  = "report"
	EngineFromCommand = "command"
	EngineTimedOut    = "timed_out"
)

// A remote start runs this long and then stops on its own, and the truck
// sends no report when it does (Dec 10: the app still said running long
// after). The app counts down the same 15 minutes.
const remoteStartRunsFor = 15 * time.Minute

// EngineState is whether the engine is running, by the newest word on it:
// the truck's own report, or a start or stop Ram confirmed since. A
// "running" older than a remote start lasts is taken as stopped.
type EngineState struct {
	Running bool `json:"running"`
	// At is when the report was made, the command was done, or (timed out)
	// when the remote start would have stopped. A report without a time
	// leaves it out.
	At     time.Time `json:"at,omitzero"`
	Source string    `json:"source"`
}

// engineState is the newer of the truck's report and the last start or stop
// Ram confirmed among records, with a running engine timed out once a
// remote start would have stopped. It's nil when neither says anything.
func engineState(status uconnect.Status, records []store.CommandRecord, now time.Time) *EngineState {
	newest := reportedEngineState(status)
	if confirmed := confirmedEngineCommand(records); confirmed != nil && (newest == nil || confirmed.At.After(newest.At)) {
		newest = confirmed
	}
	return timedOut(newest, now)
}

func reportedEngineState(status uconnect.Status) *EngineState {
	if status.EngineOn == nil {
		return nil
	}
	state := &EngineState{Running: *status.EngineOn, Source: EngineFromReport}
	if status.EngineReportedAt != nil {
		state.At = *status.EngineReportedAt
	}
	return state
}

// timedOut turns a running engine into a stopped one once a remote start
// would have run out. Without a time it can't tell, so it's left alone.
func timedOut(state *EngineState, now time.Time) *EngineState {
	if state == nil || !state.Running || state.At.IsZero() {
		return state
	}
	stoppedBy := state.At.Add(remoteStartRunsFor)
	if now.Before(stoppedBy) {
		return state
	}
	return &EngineState{Running: false, At: stoppedBy, Source: EngineTimedOut}
}

// confirmedEngineCommand is the newest start or stop among records that Ram
// said worked.
func confirmedEngineCommand(records []store.CommandRecord) *EngineState {
	var newest *EngineState
	for _, record := range records {
		state, confirmed := engineStateAfter(record)
		if confirmed && (newest == nil || state.At.After(newest.At)) {
			newest = &state
		}
	}
	return newest
}

// engineStateAfter is how a start or stop left the engine, when Ram said it
// worked.
func engineStateAfter(record store.CommandRecord) (EngineState, bool) {
	if record.Outcome.State != uconnect.CommandSucceeded {
		return EngineState{}, false
	}
	switch Action(record.Action) {
	case Start:
		return EngineState{Running: true, At: doneAt(record), Source: EngineFromCommand}, true
	case Stop:
		return EngineState{Running: false, At: doneAt(record), Source: EngineFromCommand}, true
	default:
		return EngineState{}, false
	}
}

// now is the command log's clock when there is one, so specs can set it.
func (t *Truck) now() time.Time {
	if t.activity == nil {
		return time.Now()
	}
	return t.activity.clock.Now()
}
