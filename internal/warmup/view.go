package warmup

import (
	"context"
	"fmt"
	"time"

	"ram-connect/internal/warmup/schedule"
)

// View is what the app shows about the warm-up.
type View struct {
	Plan schedule.Plan `json:"plan"`
	// Sends is the server's switch: false means practice mode.
	Sends bool `json:"sends"`
	// KnowsOutsideTemperature is false while every warm-up is skipped for
	// want of one.
	KnowsOutsideTemperature bool              `json:"knowsOutsideTemperature"`
	NextRun                 *time.Time        `json:"nextRun,omitempty"`
	LastOutcome             *schedule.Outcome `json:"lastOutcome,omitempty"`
}

// Warmup is the plan, or the default one if none was saved, with when it
// next runs and how it last went.
func (s *Scheduler) Warmup(ctx context.Context) (View, error) {
	saved, found, err := s.store.WarmupSchedule(ctx)
	if err != nil {
		return View{}, fmt.Errorf("reading the warm-up plan: %w", err)
	}
	if !found {
		saved = schedule.Saved{Plan: schedule.DefaultPlan()}
	}
	return s.viewOf(saved), nil
}

// SaveWarmup checks and keeps the plan. Saving doesn't forget that today
// was already acted on, so a new time can't add a second start today.
func (s *Scheduler) SaveWarmup(ctx context.Context, plan schedule.Plan) (View, error) {
	if err := plan.Check(); err != nil {
		return View{}, err
	}
	plan = plan.InWeekOrder()
	if err := s.store.SaveWarmupPlan(ctx, plan); err != nil {
		return View{}, fmt.Errorf("saving the warm-up plan: %w", err)
	}
	s.logger.Info("Saved the warm-up plan", "enabled", plan.Enabled)
	return s.Warmup(ctx)
}

func (s *Scheduler) viewOf(saved schedule.Saved) View {
	view := View{
		Plan:                    saved.Plan,
		Sends:                   s.sends,
		KnowsOutsideTemperature: s.thermometer != nil,
		LastOutcome:             saved.LastOutcome,
	}
	if next, ok := saved.Plan.NextRun(s.clock.Now(), saved.LastRunDay); ok {
		view.NextRun = &next
	}
	return view
}
