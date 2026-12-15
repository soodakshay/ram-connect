package truck

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"time"

	"ram-connect/internal/uconnect"
)

// Ram's trip report turns reads away when they come quickly: ten at once
// failed whole pages (Dec 8), and two at a time with a quick retry still
// left 7 of 10 trips on a page with HTTP 502 (Dec 11). So trips are pulled
// by the server in the background, one call at a time with a pause
// between, slowing down when Ram refuses and stopping the round when it
// keeps refusing. Opening the trips screen never asks Ram.
//
// A round runs only when the app is opened, never on a timer: the parked
// truck's battery fell from 100% to 65% in five hours while rounds ran
// every 15 minutes (Dec 15), so nothing asks Ram while nobody looks.
const (
	tripNudgeAfter     = 2 * time.Minute
	tripCallPause      = 5 * time.Second
	tripCallPauseMost  = 2 * time.Minute
	tripCallsPerRound  = 60
	tripRefusalsInARow = 3
)

// A trip number Ram refuses in this many rounds is taken to have no trip,
// until the server restarts. Ram numbers some key cycles without giving
// them a trip, so a few numbers never come.
const tripGiveUpAfter = 4

// The walk back through older trips ends after this many numbers in a row
// with no trip: Ram has most likely cleared the ones before.
const tripEmptyStretch = 25

// The newest trip's number sometimes jumps far past the rest (4490001229
// after 234, Dec 10). A gap bigger than this isn't walked, since it would
// be numbers with no trip all the way down.
const tripNewGapMost = 200

// Waiter waits. RealWaiter is the real one; specs use one that doesn't.
type Waiter interface {
	After(wait time.Duration) <-chan time.Time
}

// RealWaiter waits with the real clock.
type RealWaiter struct{}

func (RealWaiter) After(wait time.Duration) <-chan time.Time {
	return time.After(wait)
}

// TripSyncProgress is how the trip sync is getting on, for the trips
// screen. Waiting counts trips Ram hasn't given yet that it'll be asked
// for again.
type TripSyncProgress struct {
	Running       bool      `json:"running"`
	LastRoundAt   time.Time `json:"lastRoundAt,omitzero"`
	ReachedOldest bool      `json:"reachedOldest"`
	Waiting       int       `json:"waiting"`
}

// tripSync is the background job's memory between rounds. It isn't saved:
// after a restart it starts again from the saved trips.
type tripSync struct {
	waiter Waiter
	clock  uconnect.Clock
	logger *slog.Logger
	nudges chan struct{}

	mutex         sync.Mutex
	olderFrom     int
	reachedOldest bool
	refusals      map[int]int
	running       bool
	lastRoundAt   time.Time
	toldAboutGap  int
}

// SyncTrips sets up the slow trip sync; RunTripSync runs it. Without it
// no trips are saved and the trips screen stays empty.
func (t *Truck) SyncTrips(waiter Waiter, clock uconnect.Clock, logger *slog.Logger) {
	t.tripSync = &tripSync{waiter: waiter, clock: clock, logger: logger,
		nudges: make(chan struct{}, 1), refusals: map[int]int{}}
}

// RunTripSync runs a round each time the app asks for one (home or the
// trips screen opened), until ctx is done.
func (t *Truck) RunTripSync(ctx context.Context) {
	if t.tripSync == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.tripSync.nudges:
		}
		t.syncTripsOnce(ctx)
	}
}

// nudge asks for a round soon, unless one is running or has just ended.
func (s *tripSync) nudge() {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.running || (!s.lastRoundAt.IsZero() && s.clock.Now().Sub(s.lastRoundAt) < tripNudgeAfter) {
		return
	}
	select {
	case s.nudges <- struct{}{}:
	default:
	}
}

func (s *tripSync) progress() TripSyncProgress {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return TripSyncProgress{Running: s.running, LastRoundAt: s.lastRoundAt,
		ReachedOldest: s.reachedOldest, Waiting: len(s.numbersToRetry())}
}

func (s *tripSync) setRunning(running bool) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.running = running
	if !running {
		s.lastRoundAt = s.clock.Now()
	}
}

// numbersToRetry are the trips Ram refused that haven't been given up on,
// highest first. The caller holds the lock.
func (s *tripSync) numbersToRetry() []int {
	numbers := []int{}
	for number, refusals := range s.refusals {
		if refusals < tripGiveUpAfter {
			numbers = append(numbers, number)
		}
	}
	slices.Sort(numbers)
	slices.Reverse(numbers)
	return numbers
}

func (s *tripSync) retryList() []int {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.numbersToRetry()
}

// refusedBefore says Ram refused the trip in an earlier round: it's either
// waiting to be asked again, or given up on.
func (s *tripSync) refusedBefore(number int) bool {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.refusals[number] > 0
}

// countRefusal notes another round in which Ram refused the trip, and
// returns how many there have been.
func (s *tripSync) countRefusal(number int) int {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.refusals[number]++
	return s.refusals[number]
}

func (s *tripSync) settled(number int) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	delete(s.refusals, number)
}

func (s *tripSync) olderStart() (int, bool) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.olderFrom, s.reachedOldest
}

func (s *tripSync) noteOlderWalk(next int, ended bool) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.olderFrom = next
	s.reachedOldest = ended
}

// tellAboutGap logs a jump in the newest trip's number once per number.
func (s *tripSync) tellAboutGap(newest, highestBefore int) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.toldAboutGap == newest {
		return
	}
	s.toldAboutGap = newest
	s.logger.Info("The newest trip's number is far past the saved ones, so the numbers between aren't asked for",
		"newest", newest, "highest_saved", highestBefore)
}

// tripAnswer is what one call to Ram for a trip came to.
type tripAnswer int

const (
	tripFound tripAnswer = iota
	tripAbsent
	tripRefused
	tripStopped
)

// tripRound is one pass of the sync: new trips first, then the trips Ram
// refused before, then on back through older ones.
type tripRound struct {
	truck  *Truck
	sync   *tripSync
	access uconnect.Access
	vin    string
	saved  map[int]bool
	// asked holds the numbers this round already asked Ram for, so a trip
	// refused on the way down isn't asked again a moment later.
	asked map[int]bool

	calls, found, absent, refused int
	refusalsInARow                int
	pause                         time.Duration
	stopped                       bool
}

func (t *Truck) syncTripsOnce(ctx context.Context) {
	t.tripSync.setRunning(true)
	defer t.tripSync.setRunning(false)
	round, err := t.startTripRound(ctx)
	if err != nil {
		t.tripSync.logger.Info("The trip sync didn't run this time; it tries again later", "error", err)
		return
	}
	round.newTrips(ctx)
	round.retryRefused(ctx)
	round.olderTrips(ctx)
	t.tripSync.logger.Info("Synced trips with Ram", "found", round.found, "no_trip", round.absent,
		"refused", round.refused, "calls", round.calls, "waiting", len(t.tripSync.retryList()))
}

func (t *Truck) startTripRound(ctx context.Context) (*tripRound, error) {
	access, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return nil, err
	}
	numbers, err := t.tripStore.SavedTripNumbers(ctx, vehicle.VIN)
	if err != nil {
		return nil, err
	}
	saved := map[int]bool{}
	for _, number := range numbers {
		saved[number] = true
	}
	return &tripRound{truck: t, sync: t.tripSync, access: access, vin: vehicle.VIN, saved: saved, asked: map[int]bool{}, pause: tripCallPause}, nil
}

// newTrips reads the newest trip and walks down to the saved ones, unless
// the newest number jumped too far to walk. With nothing saved below it,
// the walk through older trips starts there instead.
func (r *tripRound) newTrips(ctx context.Context) {
	newest, found := r.newestTrip(ctx)
	if !found {
		return
	}
	highestBefore := r.highestSavedBelow(newest)
	if highestBefore == 0 {
		return
	}
	if newest-highestBefore > tripNewGapMost {
		r.sync.tellAboutGap(newest, highestBefore)
		return
	}
	r.walk(ctx, newest-1, highestBefore+1)
}

// newestTrip reads Ram's last trip, saves it, and gives its number.
func (r *tripRound) newestTrip(ctx context.Context) (int, bool) {
	r.calls++
	last, err := r.truck.ramAPI.LastTrip(ctx, r.access, r.vin)
	if errors.Is(err, uconnect.ErrNoTrip) {
		return 0, false
	}
	if err != nil {
		r.noteRefusal(0, err)
		return 0, false
	}
	number, err := strconv.Atoi(last.ID)
	if err != nil || number < 1 {
		r.sync.logger.Warn("The last trip's ID isn't a trip number, so new trips aren't looked for")
		return 0, false
	}
	if !r.saved[number] && r.keep(ctx, number, last) != tripFound {
		return 0, false
	}
	return number, true
}

// retryRefused asks again for the trips Ram refused in earlier rounds.
func (r *tripRound) retryRefused(ctx context.Context) {
	for _, number := range r.sync.retryList() {
		if r.saved[number] {
			r.sync.settled(number)
			continue
		}
		if r.asked[number] {
			continue
		}
		if !r.canAsk() || r.ask(ctx, number) == tripStopped {
			return
		}
	}
}

// olderTrips carries on walking back from where the last round stopped,
// or from the top of the saved trips, until Ram's history runs out. Starting
// at the top fills the holes between saved trips on the way down.
func (r *tripRound) olderTrips(ctx context.Context) {
	from, reachedOldest := r.sync.olderStart()
	if reachedOldest {
		return
	}
	if from == 0 {
		from = r.topOfSavedRun() - 1
	}
	if from < 1 {
		r.sync.noteOlderWalk(0, len(r.saved) > 0)
		return
	}
	next, ended := r.walk(ctx, from, 1)
	r.sync.noteOlderWalk(next, ended)
}

// walk asks for trips from from down to to, skipping saved ones and ones
// Ram refused before, which retryRefused asks for. It gives
// where to carry on, and whether it got to the end: to, or a long stretch
// of numbers with no trip.
func (r *tripRound) walk(ctx context.Context, from, to int) (int, bool) {
	misses := 0
	for number := from; number >= to; number-- {
		switch {
		case r.saved[number]:
			misses = 0
			continue
		case r.sync.refusedBefore(number), r.asked[number]:
			misses++
		case !r.canAsk():
			return number, false
		default:
			misses = r.countMiss(r.ask(ctx, number), misses)
		}
		if r.stopped {
			return number - 1, false
		}
		if misses >= tripEmptyStretch {
			return 0, true
		}
	}
	return 0, true
}

func (r *tripRound) countMiss(answer tripAnswer, misses int) int {
	switch answer {
	case tripFound:
		return 0
	case tripAbsent:
		return misses + 1
	default:
		return misses
	}
}

func (r *tripRound) canAsk() bool {
	return !r.stopped && r.calls < tripCallsPerRound
}

// ask reads one trip from Ram after the pause, and saves it.
func (r *tripRound) ask(ctx context.Context, number int) tripAnswer {
	select {
	case <-ctx.Done():
	case <-r.sync.waiter.After(r.pause):
	}
	// Checked after the pause either way: a pause can end just as the
	// sync is told to stop, and then Ram isn't asked.
	if ctx.Err() != nil {
		r.stopped = true
		return tripStopped
	}
	r.calls++
	r.asked[number] = true
	trip, err := r.truck.ramAPI.Trip(ctx, r.access, r.vin, number)
	if errors.Is(err, uconnect.ErrNoTrip) {
		r.sync.settled(number)
		r.absent++
		r.calmDown()
		return tripAbsent
	}
	if err != nil {
		return r.noteRefusal(number, err)
	}
	return r.keep(ctx, number, trip)
}

// keep saves a trip Ram gave. A store that won't save ends the round.
func (r *tripRound) keep(ctx context.Context, number int, trip uconnect.Trip) tripAnswer {
	if err := r.truck.tripStore.SaveTrip(ctx, r.vin, number, trip); err != nil {
		r.sync.logger.Warn("Couldn't save a trip, so the trip sync waits for its next round", "error", err)
		r.stopped = true
		return tripStopped
	}
	r.saved[number] = true
	r.sync.settled(number)
	r.found++
	r.calmDown()
	return tripFound
}

func (r *tripRound) calmDown() {
	r.refusalsInARow = 0
	r.pause = tripCallPause
}

// noteRefusal slows the round down after Ram refuses, and ends it when
// Ram keeps refusing or the session has gone. Number 0 is the last trip.
func (r *tripRound) noteRefusal(number int, err error) tripAnswer {
	if errors.Is(err, uconnect.ErrSessionExpired) || errors.Is(err, context.Canceled) {
		r.stopped = true
		return tripStopped
	}
	r.refused++
	r.refusalsInARow++
	r.pause = min(r.pause*2, tripCallPauseMost)
	if number > 0 {
		tries := r.sync.countRefusal(number)
		r.sync.logger.Info("Ram didn't give a trip; it's asked again later", "trip", number, "rounds", tries, "error", err)
	} else {
		r.sync.logger.Info("Ram didn't give the last trip; it's asked again later", "error", err)
	}
	if r.refusalsInARow >= tripRefusalsInARow {
		r.sync.logger.Info("Ram refused trips three times in a row, so the trip sync waits for its next round")
		r.stopped = true
		return tripStopped
	}
	return tripRefused
}

// highestSavedBelow is the highest saved number under number, or 0. An
// odd high number saved before doesn't hide the trips below it.
func (r *tripRound) highestSavedBelow(number int) int {
	highest := 0
	for saved := range r.saved {
		if saved < number {
			highest = max(highest, saved)
		}
	}
	return highest
}

// topOfSavedRun is the highest saved number that isn't an odd jump: one
// more than tripNewGapMost above the next saved number down, like
// 4490001229 above 234.
func (r *tripRound) topOfSavedRun() int {
	numbers := make([]int, 0, len(r.saved))
	for number := range r.saved {
		numbers = append(numbers, number)
	}
	slices.Sort(numbers)
	slices.Reverse(numbers)
	for index, number := range numbers {
		if index == len(numbers)-1 || number-numbers[index+1] <= tripNewGapMost {
			return number
		}
	}
	return 0
}
