package warmup

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
	"ram-connect/internal/warmup/schedule"
)

// The truck once turned Vent down over its battery charge (ERR_ACV_SOC)
// when its last reading was low, and a start draws more than a vent. Below
// this the truck is left alone.
const minimumBatteryCharge = 60

// Reading the status and sending the start each take a few seconds; this
// stops a hung call from holding the next minute's check.
const attemptTimeout = 2 * time.Minute

// Truck is what a warm-up needs from the truck. *truck.Truck is the real
// one.
type Truck interface {
	Overview(ctx context.Context) (truck.Overview, error)
	Send(ctx context.Context, action truck.Action) (string, error)
}

// Store keeps the plan and what came of it. *store.Postgres and
// *store.Memory are the real ones.
type Store interface {
	WarmupSchedule(ctx context.Context) (schedule.Saved, bool, error)
	SaveWarmupPlan(ctx context.Context, plan schedule.Plan) error
	// ClaimWarmupDay notes day as acted on, and reports false if it
	// already was.
	ClaimWarmupDay(ctx context.Context, day string) (bool, error)
	SaveWarmupOutcome(ctx context.Context, outcome schedule.Outcome) error
}

// Thermometer tells how cold it is outside the truck. Ram's status has no
// outside temperature for this truck (Dec 8), so there's no real one yet,
// and with none every warm-up is skipped: it's only for cold mornings, and
// cold is never assumed.
type Thermometer interface {
	OutsideCelsius(ctx context.Context, status uconnect.Status) (float64, bool)
}

// Parts are what a Scheduler is built from.
type Parts struct {
	Truck Truck
	Store Store
	Clock Clock
	// Thermometer is nil while nothing can tell the outside temperature.
	Thermometer Thermometer
	// Sends is the server's own switch. While it's off, warm-ups are
	// decided and logged but never sent.
	Sends  bool
	Logger *slog.Logger
}

// Scheduler acts on the plan at its minute, at most once a day.
type Scheduler struct {
	truck       Truck
	store       Store
	clock       Clock
	thermometer Thermometer
	sends       bool
	logger      *slog.Logger
}

func New(parts Parts) *Scheduler {
	return &Scheduler{
		truck:       parts.Truck,
		store:       parts.Store,
		clock:       parts.Clock,
		thermometer: parts.Thermometer,
		sends:       parts.Sends,
		logger:      parts.Logger,
	}
}

// Run checks the plan once a minute until ctx ends.
func (s *Scheduler) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.clock.After(untilNextMinute(s.clock.Now())):
			s.checkMinute(ctx, s.clock.Now())
		}
	}
}

// untilNextMinute waits to a second past the next minute, so each minute
// is checked once, inside it.
func untilNextMinute(now time.Time) time.Duration {
	return now.Truncate(time.Minute).Add(time.Minute + time.Second).Sub(now)
}

// checkMinute acts on the plan if now is its minute and today hasn't been
// acted on yet. The day is claimed before anything else, so a restart in
// the middle can't start the truck twice.
func (s *Scheduler) checkMinute(ctx context.Context, now time.Time) {
	saved, found, err := s.store.WarmupSchedule(ctx)
	if err != nil {
		s.logger.Warn("Couldn't read the warm-up plan", "error", err)
		return
	}
	day, due := saved.Plan.DueDay(now)
	if !found || !due {
		return
	}
	claimed, err := s.store.ClaimWarmupDay(ctx, day)
	if err != nil {
		s.logger.Warn("Couldn't note today's warm-up, so it's skipped", "error", err)
		return
	}
	if !claimed {
		return
	}
	outcome := s.warmUp(ctx, saved.Plan, now)
	if err := s.store.SaveWarmupOutcome(ctx, outcome); err != nil {
		s.logger.Warn("Couldn't save how the warm-up went", "result", outcome.Result, "error", err)
	}
}

// warmUp reads the truck once and starts it if every limit allows.
func (s *Scheduler) warmUp(ctx context.Context, plan schedule.Plan, now time.Time) schedule.Outcome {
	ctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()

	overview, err := s.truck.Overview(ctx)
	if err != nil {
		s.logger.Warn("Warm-up skipped: couldn't read the truck", "error", err)
		return schedule.Outcome{At: now, Result: schedule.ResultSkipped, Reason: statusTrouble(err)}
	}
	outcome := s.judge(ctx, plan, overview.Status, now)
	switch {
	case outcome.Reason != "":
		outcome.Result = schedule.ResultSkipped
		s.logger.Info("Warm-up skipped", "reason", outcome.Reason)
	case !s.sends:
		outcome.Result = schedule.ResultPractice
		s.logger.Info("Warm-up would start the truck now, but RAM_CONNECT_WARMUP_SENDS is off")
	default:
		s.start(ctx, &outcome)
	}
	return outcome
}

// judge gathers the readings the limits go by, and the first limit that
// says no.
func (s *Scheduler) judge(ctx context.Context, plan schedule.Plan, status uconnect.Status, now time.Time) schedule.Outcome {
	outcome := schedule.Outcome{At: now}
	if outside, known := s.outsideCelsius(ctx, status); known {
		outcome.OutsideCelsius = &outside
	}
	if status.Health != nil {
		outcome.BatteryCharge = status.Health.BatteryCharge
	}
	outcome.Reason = reasonToSkip(plan, status, outcome)
	return outcome
}

func (s *Scheduler) outsideCelsius(ctx context.Context, status uconnect.Status) (float64, bool) {
	if s.thermometer == nil {
		return 0, false
	}
	return s.thermometer.OutsideCelsius(ctx, status)
}

// reasonToSkip is the first limit that rules the warm-up out. Anything the
// truck didn't report counts against it: nothing is assumed.
func reasonToSkip(plan schedule.Plan, status uconnect.Status, readings schedule.Outcome) string {
	switch {
	case readings.OutsideCelsius == nil:
		return schedule.ReasonNoOutsideTemperature
	case *readings.OutsideCelsius >= plan.BelowCelsius:
		return schedule.ReasonWarmEnough
	case readings.BatteryCharge == nil:
		return schedule.ReasonBatteryUnknown
	case *readings.BatteryCharge < minimumBatteryCharge:
		return schedule.ReasonBatteryLow
	case status.EngineOn == nil:
		return schedule.ReasonEngineUnknown
	case *status.EngineOn:
		return schedule.ReasonEngineRunning
	case len(status.Doors) == 0:
		return schedule.ReasonDoorsUnknown
	case !allLocked(status.Doors):
		return schedule.ReasonDoorsUnlocked
	}
	return ""
}

func allLocked(doors []uconnect.Door) bool {
	for _, door := range doors {
		if !door.Locked {
			return false
		}
	}
	return true
}

// start sends Start, marked as the schedule's, so the activity list shows
// who sent it.
func (s *Scheduler) start(ctx context.Context, outcome *schedule.Outcome) {
	commandID, err := s.truck.Send(truck.WithSender(ctx, truck.SenderSchedule), truck.Start)
	if err != nil {
		outcome.Result = schedule.ResultFailed
		outcome.Reason = sendTrouble(err)
		s.logger.Warn("Warm-up couldn't start the truck", "reason", outcome.Reason, "error", err)
		return
	}
	outcome.Result = schedule.ResultSent
	s.logger.Info("Warm-up started the truck", "command", commandID)
}

func statusTrouble(err error) string {
	if signedOut(err) {
		return schedule.ReasonSignedOut
	}
	return schedule.ReasonNoStatus
}

func sendTrouble(err error) string {
	if errors.Is(err, uconnect.ErrPINRejected) {
		return schedule.ReasonPINRejected
	}
	return schedule.ReasonNotTaken
}

func signedOut(err error) bool {
	return errors.Is(err, uconnect.ErrSignedOut) || errors.Is(err, uconnect.ErrSessionExpired) ||
		errors.Is(err, uconnect.ErrPINRejected) || errors.Is(err, uconnect.ErrSignInRejected)
}
