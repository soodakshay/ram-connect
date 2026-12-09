package truck

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"

	"ram-remote/internal/uconnect"
)

// tripsPerPage is how many trip numbers one page of the trips screen
// covers.
const tripsPerPage = 10

// tripReaders is how many trips are asked of Ram at once. A whole page at
// once got pages turned away (Dec 8), so they go a couple at a time.
const tripReaders = 2

// TripPage is a page of finished trips, newest first. From is the trip
// number it starts at, and Next the one the following page starts at, or 0
// when there's nothing older. Missing counts trips Ram wouldn't give this
// time; reading the page again asks for them again. AskedRam says whether
// any trip came from Ram rather than the store, so the app knows to give
// Ram a breather before the next page. MissingBecause is why trips are
// missing, for the server's log.
type TripPage struct {
	Trips          []uconnect.Trip `json:"trips"`
	From           int             `json:"from,omitempty"`
	Next           int             `json:"next,omitempty"`
	Missing        int             `json:"missing,omitempty"`
	AskedRam       bool            `json:"askedRam,omitempty"`
	MissingBecause error           `json:"-"`
}

// tripOutcome is what asking about one trip gave. A store error is kept
// apart from Ram's, because only Ram's are worth asking again.
type tripOutcome struct {
	trip     uconnect.Trip
	askedRam bool
	ramErr   error
	storeErr error
}

// Trips returns a page of trips, newest first, starting at trip number
// from, or at the last trip when from is 0. Ram's list call wants
// parameters nobody has worked out (docs/uconnect-api.md), but it numbers
// trips one after another, so each is read by number. A finished trip never
// changes, so each is read from Ram once and saved. A page shows whatever
// trips came back, even if Ram held some back.
func (t *Truck) Trips(ctx context.Context, from int) (TripPage, error) {
	access, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return TripPage{}, err
	}
	if from == 0 {
		from, err = t.lastTripNumber(ctx, access, vehicle.VIN)
		if errors.Is(err, uconnect.ErrNoTrip) {
			return TripPage{Trips: []uconnect.Trip{}}, nil
		}
		if err != nil {
			return TripPage{}, err
		}
	}

	numbers := pageOfTripNumbers(from)
	outcomes := t.readTrips(ctx, access, vehicle.VIN, numbers)
	t.retryTripsRamTurnedDown(ctx, access, vehicle.VIN, numbers, outcomes)
	return pageFrom(numbers, outcomes)
}

// SavedTrips is the newest page of trips already saved, without asking
// Ram about trips, so the trips screen can show them straight away.
func (t *Truck) SavedTrips(ctx context.Context) (TripPage, error) {
	_, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return TripPage{}, err
	}
	trips, err := t.tripStore.NewestSavedTrips(ctx, vehicle.VIN, tripsPerPage)
	if err != nil {
		return TripPage{}, err
	}
	return TripPage{Trips: trips, Next: belowSavedTrips(trips)}, nil
}

// belowSavedTrips is where the page after the saved trips starts. Saved
// trips came from Ram, so their IDs are trip numbers.
func belowSavedTrips(trips []uconnect.Trip) int {
	if len(trips) == 0 {
		return 0
	}
	lowest, _ := strconv.Atoi(trips[len(trips)-1].ID)
	return max(lowest-1, 0)
}

// lastTripNumber reads the last trip, saves it, and returns its number.
func (t *Truck) lastTripNumber(ctx context.Context, access uconnect.Access, vin string) (int, error) {
	last, err := t.ramAPI.LastTrip(ctx, access, vin)
	if err != nil {
		return 0, err
	}
	number, err := strconv.Atoi(last.ID)
	if err != nil || number < 1 {
		return 0, fmt.Errorf("listing trips: the last trip's ID %q isn't a trip number", last.ID)
	}
	if err := t.tripStore.SaveTrip(ctx, vin, number, last); err != nil {
		return 0, err
	}
	return number, nil
}

// pageOfTripNumbers counts down from from, stopping at trip 1.
func pageOfTripNumbers(from int) []int {
	numbers := []int{}
	for number := from; number >= 1 && len(numbers) < tripsPerPage; number-- {
		numbers = append(numbers, number)
	}
	return numbers
}

// nextPageStart is the number below the page. A page without a single trip
// ends the list too: Ram has most likely cleared the older ones.
func nextPageStart(numbers []int, trips []uconnect.Trip) int {
	lowest := numbers[len(numbers)-1]
	if len(trips) == 0 || lowest <= 1 {
		return 0
	}
	return lowest - 1
}

// readTrips reads the trips, a few at a time, in the numbers' order.
func (t *Truck) readTrips(ctx context.Context, access uconnect.Access, vin string, numbers []int) []tripOutcome {
	outcomes := make([]tripOutcome, len(numbers))
	readers := make(chan struct{}, tripReaders)
	var waitGroup sync.WaitGroup
	for index, number := range numbers {
		waitGroup.Go(func() {
			readers <- struct{}{}
			defer func() { <-readers }()
			outcomes[index] = t.tripNumbered(ctx, access, vin, number)
		})
	}
	waitGroup.Wait()
	return outcomes
}

// retryTripsRamTurnedDown asks Ram once more, one at a time, for trips it
// failed to give. By then whatever upset it has usually passed.
func (t *Truck) retryTripsRamTurnedDown(ctx context.Context, access uconnect.Access, vin string, numbers []int, outcomes []tripOutcome) {
	for index, outcome := range outcomes {
		if outcome.ramErr != nil && !errors.Is(outcome.ramErr, uconnect.ErrNoTrip) {
			outcomes[index] = t.tripNumbered(ctx, access, vin, numbers[index])
		}
	}
}

// pageFrom keeps the trips that came back and counts the ones Ram still
// wouldn't give. Numbers Ram has no trip for are skipped. If not one trip
// came back, Ram is down and the page fails; so does a store failure.
func pageFrom(numbers []int, outcomes []tripOutcome) (TripPage, error) {
	page := TripPage{Trips: []uconnect.Trip{}, From: numbers[0]}
	for _, outcome := range outcomes {
		page.AskedRam = page.AskedRam || outcome.askedRam
		switch {
		case outcome.storeErr != nil:
			return TripPage{}, outcome.storeErr
		case errors.Is(outcome.ramErr, uconnect.ErrNoTrip):
		case outcome.ramErr != nil:
			page.Missing++
			page.MissingBecause = cmp.Or(page.MissingBecause, outcome.ramErr)
		default:
			page.Trips = append(page.Trips, outcome.trip)
		}
	}
	if len(page.Trips) == 0 && page.Missing > 0 {
		return TripPage{}, page.MissingBecause
	}
	page.Next = nextPageStart(numbers, page.Trips)
	return page, nil
}

// tripNumbered gives the saved trip, or reads it from Ram and saves it.
func (t *Truck) tripNumbered(ctx context.Context, access uconnect.Access, vin string, number int) tripOutcome {
	trip, saved, err := t.tripStore.SavedTrip(ctx, vin, number)
	if err != nil || saved {
		return tripOutcome{trip: trip, storeErr: err}
	}
	trip, err = t.ramAPI.Trip(ctx, access, vin, number)
	if err != nil {
		return tripOutcome{askedRam: true, ramErr: err}
	}
	return tripOutcome{trip: trip, askedRam: true, storeErr: t.tripStore.SaveTrip(ctx, vin, number, trip)}
}
