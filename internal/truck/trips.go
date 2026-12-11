package truck

import (
	"context"
	"strconv"

	"ram-connect/internal/uconnect"
)

// tripsPerPage is how many saved trips one page of the trips screen shows.
const tripsPerPage = 20

// TripPage is a page of saved trips, newest first. Next is the number to
// ask below for the following page, or 0 when there's nothing older. Sync
// says how the slow trip sync is getting on, when it runs.
type TripPage struct {
	Trips []uconnect.Trip   `json:"trips"`
	Next  int               `json:"next,omitempty"`
	Sync  *TripSyncProgress `json:"sync,omitempty"`
}

// SavedTrips is a page of the trips already saved, numbered below below
// (the newest when below is 0). It never asks Ram about trips: the trip
// sync (trip_sync.go) fills the store slowly in the background. Opening
// the newest page asks the sync to look for new trips soon.
func (t *Truck) SavedTrips(ctx context.Context, below int) (TripPage, error) {
	_, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return TripPage{}, err
	}
	trips, err := t.tripStore.SavedTripsBelow(ctx, vehicle.VIN, below, tripsPerPage)
	if err != nil {
		return TripPage{}, err
	}
	page := TripPage{Trips: trips, Next: nextPageBelow(trips)}
	if t.tripSync != nil {
		if below == 0 {
			t.tripSync.nudge()
		}
		progress := t.tripSync.progress()
		page.Sync = &progress
	}
	return page, nil
}

// nextPageBelow is the lowest trip number on a full page, for the next
// page to start under. A page that isn't full is the last. Saved trips
// came from Ram, so their IDs are trip numbers.
func nextPageBelow(trips []uconnect.Trip) int {
	if len(trips) < tripsPerPage {
		return 0
	}
	lowest, _ := strconv.Atoi(trips[len(trips)-1].ID)
	return lowest
}
