package truck

import "context"

// SyncTripsOnce runs one round of the trip sync, for specs.
func (t *Truck) SyncTripsOnce(ctx context.Context) {
	t.syncTripsOnce(ctx)
}

// TripSyncNudged says whether a round has been asked for and not yet run.
func (t *Truck) TripSyncNudged() bool {
	return len(t.tripSync.nudges) == 1
}
