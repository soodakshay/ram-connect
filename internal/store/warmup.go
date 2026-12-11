package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"ram-connect/internal/warmup/schedule"
)

// WarmupSchedule reads the warm-up plan and what the scheduler remembers
// about it. found is false until a plan is saved.
func (p *Postgres) WarmupSchedule(ctx context.Context) (schedule.Saved, bool, error) {
	var saved schedule.Saved
	err := p.pool.QueryRow(ctx, `SELECT enabled, start_time, days, time_zone, below_celsius,
		coalesce(last_run_day, ''), last_outcome FROM warmup_schedule`).Scan(
		&saved.Plan.Enabled, &saved.Plan.Time, &saved.Plan.Days, &saved.Plan.Zone, &saved.Plan.BelowCelsius,
		&saved.LastRunDay, &saved.LastOutcome)
	if errors.Is(err, pgx.ErrNoRows) {
		return schedule.Saved{}, false, nil
	}
	if err != nil {
		return schedule.Saved{}, false, databaseTrouble("reading the warm-up plan", err)
	}
	return saved, true, nil
}

// SaveWarmupPlan keeps the plan in place of the one before, and keeps
// which day was last acted on, so a new time can't add a second start the
// same day.
func (p *Postgres) SaveWarmupPlan(ctx context.Context, plan schedule.Plan) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO warmup_schedule (id, enabled, start_time, days, time_zone, below_celsius)
		VALUES (true, $1, $2, $3, $4, $5)
		ON CONFLICT (id) DO UPDATE SET enabled = EXCLUDED.enabled, start_time = EXCLUDED.start_time,
			days = EXCLUDED.days, time_zone = EXCLUDED.time_zone, below_celsius = EXCLUDED.below_celsius,
			saved_at = now()`,
		plan.Enabled, plan.Time, plan.Days, plan.Zone, plan.BelowCelsius)
	if err != nil {
		return databaseTrouble("saving the warm-up plan", err)
	}
	return nil
}

// ClaimWarmupDay notes day as acted on, and reports false if it already
// was. Two servers claiming the same day at once take turns on the row,
// and only one sees it change.
func (p *Postgres) ClaimWarmupDay(ctx context.Context, day string) (bool, error) {
	result, err := p.pool.Exec(ctx, `UPDATE warmup_schedule SET last_run_day = $1
		WHERE last_run_day IS DISTINCT FROM $1`, day)
	if err != nil {
		return false, databaseTrouble("noting the warm-up day", err)
	}
	return result.RowsAffected() == 1, nil
}

// SaveWarmupOutcome keeps how the last warm-up went.
func (p *Postgres) SaveWarmupOutcome(ctx context.Context, outcome schedule.Outcome) error {
	if _, err := p.pool.Exec(ctx, `UPDATE warmup_schedule SET last_outcome = $1`, outcome); err != nil {
		return databaseTrouble("saving how the warm-up went", err)
	}
	return nil
}

// warmupMemory is Memory's warm-up plan, guarded by Memory's mutex.
type warmupMemory struct {
	saved schedule.Saved
	found bool
}

func (m *Memory) WarmupSchedule(context.Context) (schedule.Saved, bool, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	return m.warmup.saved, m.warmup.found, nil
}

func (m *Memory) SaveWarmupPlan(_ context.Context, plan schedule.Plan) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	m.warmup.saved.Plan = plan
	m.warmup.found = true
	return nil
}

// ClaimWarmupDay reports false without a plan, as Postgres does: there's
// no row to note the day on.
func (m *Memory) ClaimWarmupDay(_ context.Context, day string) (bool, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	if !m.warmup.found || m.warmup.saved.LastRunDay == day {
		return false, nil
	}
	m.warmup.saved.LastRunDay = day
	return true, nil
}

func (m *Memory) SaveWarmupOutcome(_ context.Context, outcome schedule.Outcome) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	m.warmup.saved.LastOutcome = &outcome
	return nil
}
