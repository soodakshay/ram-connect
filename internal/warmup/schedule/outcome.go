package schedule

import "time"

// What a scheduled minute came to.
const (
	ResultSent = "sent"
	// ResultPractice means everything said go, but the server's switch
	// is off, so nothing was sent.
	ResultPractice = "practice"
	ResultSkipped  = "skipped"
	ResultFailed   = "failed"
)

// Why a warm-up was skipped, or why it failed.
const (
	ReasonNoOutsideTemperature = "no_outside_temperature"
	ReasonWarmEnough           = "warm_enough"
	ReasonBatteryUnknown       = "battery_unknown"
	ReasonBatteryLow           = "battery_low"
	ReasonEngineUnknown        = "engine_unknown"
	ReasonEngineRunning        = "engine_running"
	ReasonDoorsUnknown         = "doors_unknown"
	ReasonDoorsUnlocked        = "doors_unlocked"
	ReasonSignedOut            = "signed_out"
	ReasonNoStatus             = "no_status"
	ReasonPINRejected          = "pin_rejected"
	ReasonNotTaken             = "not_taken"
)

// Outcome is what happened at a scheduled minute, with the readings it
// went by.
type Outcome struct {
	At             time.Time `json:"at"`
	Result         string    `json:"result"`
	Reason         string    `json:"reason,omitempty"`
	OutsideCelsius *float64  `json:"outsideCelsius,omitempty"`
	BatteryCharge  *float64  `json:"batteryCharge,omitempty"`
}

// Saved is the plan as kept, with what the scheduler remembers about it.
type Saved struct {
	Plan Plan
	// LastRunDay is the local date ("2006-01-02") of the last scheduled
	// minute acted on. It's written before anything is sent, so a restart
	// can't act on the same day twice.
	LastRunDay  string
	LastOutcome *Outcome
}
