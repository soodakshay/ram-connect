package store

import (
	"context"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"ram-connect/internal/uconnect"
)

// SavedTripsSince returns the saved trips that started at or after since,
// newest first, for the driving stats. When a trip started is inside its
// sealed value, so every trip is opened and the rest dropped; there are
// only as many as one truck drives. A trip that won't open is left out.
func (p *Postgres) SavedTripsSince(ctx context.Context, vin string, since time.Time) ([]uconnect.Trip, error) {
	// pgx hands a failed query's error to the rows as well, so it's checked
	// once, after collecting them.
	rows, _ := p.pool.Query(ctx, `SELECT sealed FROM trips WHERE vin = $1`, vin)
	sealedTrips, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		return nil, databaseTrouble("reading the saved trips for stats", err)
	}

	trips := []uconnect.Trip{}
	for _, sealed := range sealedTrips {
		if trip, opened := p.openTrip(sealed); opened {
			trips = append(trips, trip)
		}
	}
	return newestSince(trips, since), nil
}

// SavedTripsSince returns the saved trips that started at or after since,
// newest first.
func (m *Memory) SavedTripsSince(_ context.Context, vin string, since time.Time) ([]uconnect.Trip, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	trips := []uconnect.Trip{}
	for _, trip := range m.trips[vin] {
		trips = append(trips, trip)
	}
	return newestSince(trips, since), nil
}

func newestSince(trips []uconnect.Trip, since time.Time) []uconnect.Trip {
	recent := slices.DeleteFunc(trips, func(trip uconnect.Trip) bool { return trip.StartedAt.Before(since) })
	slices.SortFunc(recent, func(a, b uconnect.Trip) int { return b.StartedAt.Compare(a.StartedAt) })
	return recent
}
