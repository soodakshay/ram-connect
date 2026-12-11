package warmup_test

import (
	"context"
	"sync"
	"time"

	. "github.com/onsi/gomega"

	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
	"ram-connect/internal/warmup/schedule"
)

// fakeTruck is a truck that's cold, locked, off and charged unless a spec
// says otherwise.
type fakeTruck struct {
	mutex       sync.Mutex
	overview    truck.Overview
	overviewErr error
	sendErr     error
	sent        []truck.Action
	senders     []string
	// asked counts status reads; onOverview runs at each one.
	asked      int
	onOverview func()
}

func readyTruck() *fakeTruck {
	return &fakeTruck{overview: truck.Overview{Name: "Fake Truck", VIN: "FAKEVIN0000000001", Status: readyStatus()}}
}

func readyStatus() uconnect.Status {
	return uconnect.Status{
		Doors:    []uconnect.Door{{Name: "driver", Locked: true}, {Name: "passenger", Locked: true}},
		EngineOn: pointer(false),
		Health:   &uconnect.Health{BatteryCharge: pointer(80.0)},
	}
}

func (t *fakeTruck) Overview(context.Context) (truck.Overview, error) {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	t.asked++
	if t.onOverview != nil {
		t.onOverview()
	}
	return t.overview, t.overviewErr
}

func (t *fakeTruck) Send(ctx context.Context, action truck.Action) (string, error) {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	t.sent = append(t.sent, action)
	t.senders = append(t.senders, truck.SenderOf(ctx))
	return "fake-command-1", t.sendErr
}

func (t *fakeTruck) timesAsked() int {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	return t.asked
}

func (t *fakeTruck) actionsSent() []truck.Action {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	return t.sent
}

// fakeStore keeps one plan, like the real stores.
type fakeStore struct {
	mutex      sync.Mutex
	saved      schedule.Saved
	found      bool
	readErr    error
	saveErr    error
	claimErr   error
	outcomeErr error
}

func storeWith(plan schedule.Plan) *fakeStore {
	return &fakeStore{saved: schedule.Saved{Plan: plan}, found: true}
}

func (s *fakeStore) WarmupSchedule(context.Context) (schedule.Saved, bool, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.saved, s.found, s.readErr
}

func (s *fakeStore) SaveWarmupPlan(_ context.Context, plan schedule.Plan) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.saveErr != nil {
		return s.saveErr
	}
	s.saved.Plan = plan
	s.found = true
	return nil
}

func (s *fakeStore) ClaimWarmupDay(_ context.Context, day string) (bool, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.claimErr != nil || s.saved.LastRunDay == day {
		return false, s.claimErr
	}
	s.saved.LastRunDay = day
	return true, nil
}

func (s *fakeStore) SaveWarmupOutcome(_ context.Context, outcome schedule.Outcome) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.outcomeErr != nil {
		return s.outcomeErr
	}
	s.saved.LastOutcome = &outcome
	return nil
}

func (s *fakeStore) current() schedule.Saved {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.saved
}

// fakeClock lets a spec say when the scheduler wakes. Each time the
// scheduler asks to wait, the wait shows up on waits.
type fakeClock struct {
	mutex sync.Mutex
	now   time.Time
	timer chan time.Time
	waits chan time.Duration
}

func newFakeClock(now time.Time) *fakeClock {
	return &fakeClock{now: now, waits: make(chan time.Duration, 10)}
}

func (c *fakeClock) Now() time.Time {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return c.now
}

func (c *fakeClock) After(wait time.Duration) <-chan time.Time {
	c.mutex.Lock()
	c.timer = make(chan time.Time, 1)
	timer := c.timer
	c.mutex.Unlock()
	c.waits <- wait
	return timer
}

// wakeAt wakes the scheduler at that time and waits until it has checked
// the minute and gone back to waiting.
func (c *fakeClock) wakeAt(at time.Time) {
	c.mutex.Lock()
	c.now = at
	timer := c.timer
	c.mutex.Unlock()
	timer <- at
	Eventually(c.waits).Should(Receive())
}

type fakeThermometer struct {
	celsius float64
	known   bool
}

func (t fakeThermometer) OutsideCelsius(context.Context, uconnect.Status) (float64, bool) {
	return t.celsius, t.known
}

// weekdayMornings is a plan for 7:30 on weekdays in the app's zone, below −5 °C.
func weekdayMornings() schedule.Plan {
	return schedule.Plan{
		Enabled:      true,
		Time:         "07:30",
		Days:         []string{"mon", "tue", "wed", "thu", "fri"},
		Zone:         "America/New_York",
		BelowCelsius: -5,
	}
}

func pointer[T any](value T) *T {
	return &value
}
