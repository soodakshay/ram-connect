package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"ram-connect/internal/uconnect"
)

// AddDevice remembers a signed-in device until expiresAt, and clears out
// devices that have expired.
func (p *Postgres) AddDevice(ctx context.Context, tokenHash []byte, expiresAt time.Time) error {
	_, err := p.pool.Exec(ctx, `WITH expired AS (DELETE FROM devices WHERE expires_at <= now())
		INSERT INTO devices (token_hash, expires_at) VALUES ($1, $2)
		ON CONFLICT (token_hash) DO UPDATE SET expires_at = EXCLUDED.expires_at`, tokenHash, expiresAt)
	if err != nil {
		return databaseTrouble("saving a device", err)
	}
	return nil
}

// HasDevice reports whether the device signed in and hasn't expired by now.
func (p *Postgres) HasDevice(ctx context.Context, tokenHash []byte, now time.Time) (bool, error) {
	var known bool
	err := p.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM devices WHERE token_hash = $1 AND expires_at > $2)`,
		tokenHash, now).Scan(&known)
	if err != nil {
		return false, databaseTrouble("looking up a device", err)
	}
	return known, nil
}

// ForgetDevices signs every device out.
func (p *Postgres) ForgetDevices(ctx context.Context) error {
	if _, err := p.pool.Exec(ctx, `DELETE FROM devices`); err != nil {
		return databaseTrouble("forgetting the devices", err)
	}
	return nil
}

// SaveSession seals the session and keeps it, replacing any saved before.
// The session is plain strings, which always marshal.
func (p *Postgres) SaveSession(ctx context.Context, saved uconnect.SavedSession) error {
	plain, _ := json.Marshal(saved)
	_, err := p.pool.Exec(ctx, `INSERT INTO ram_session (id, sealed) VALUES (true, $1)
		ON CONFLICT (id) DO UPDATE SET sealed = EXCLUDED.sealed, saved_at = now()`, p.sealer.seal(sessionPurpose, plain))
	if err != nil {
		return databaseTrouble("saving the session", err)
	}
	return nil
}

// LoadSession opens the saved session, or returns
// uconnect.ErrNoSavedSession if there isn't one.
func (p *Postgres) LoadSession(ctx context.Context) (uconnect.SavedSession, error) {
	var sealed []byte
	err := p.pool.QueryRow(ctx, `SELECT sealed FROM ram_session WHERE id`).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return uconnect.SavedSession{}, uconnect.ErrNoSavedSession
	}
	if err != nil {
		return uconnect.SavedSession{}, databaseTrouble("loading the session", err)
	}

	plain, err := p.sealer.open(sessionPurpose, sealed)
	if err != nil {
		return uconnect.SavedSession{}, fmt.Errorf("opening the saved session: %w", err)
	}
	var saved uconnect.SavedSession
	if err := json.Unmarshal(plain, &saved); err != nil {
		return uconnect.SavedSession{}, fmt.Errorf("reading the saved session: %w", err)
	}
	return saved, nil
}

// DeleteSession forgets the saved session.
func (p *Postgres) DeleteSession(ctx context.Context) error {
	if _, err := p.pool.Exec(ctx, `DELETE FROM ram_session`); err != nil {
		return databaseTrouble("deleting the session", err)
	}
	return nil
}

// SaveTrip seals a finished trip and keeps it. Trips hold where the truck
// went, so they never sit in the database readable. A trip is plain data,
// which always marshals.
func (p *Postgres) SaveTrip(ctx context.Context, vin string, number int, trip uconnect.Trip) error {
	plain, _ := json.Marshal(trip)
	_, err := p.pool.Exec(ctx, `INSERT INTO trips (vin, number, sealed) VALUES ($1, $2, $3)
		ON CONFLICT (vin, number) DO UPDATE SET sealed = EXCLUDED.sealed, saved_at = now()`,
		vin, number, p.sealer.seal(tripPurpose, plain))
	if err != nil {
		return databaseTrouble("saving a trip", err)
	}
	return nil
}

// SavedTrip returns the trip with that number, and whether it was saved. A
// trip that won't open (sealed with an older key, or changed) counts as not
// saved, so it's read from Ram again and saved over.
func (p *Postgres) SavedTrip(ctx context.Context, vin string, number int) (uconnect.Trip, bool, error) {
	var sealed []byte
	err := p.pool.QueryRow(ctx, `SELECT sealed FROM trips WHERE vin = $1 AND number = $2`, vin, number).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return uconnect.Trip{}, false, nil
	}
	if err != nil {
		return uconnect.Trip{}, false, databaseTrouble("reading a saved trip", err)
	}
	trip, opened := p.openTrip(sealed)
	return trip, opened, nil
}

// SavedTripsBelow returns up to count saved trips numbered below below (or
// the newest, when below is 0), newest first, leaving out any that won't
// open.
func (p *Postgres) SavedTripsBelow(ctx context.Context, vin string, below, count int) ([]uconnect.Trip, error) {
	rows, err := p.pool.Query(ctx, `SELECT sealed FROM trips WHERE vin = $1 AND ($2 = 0 OR number < $2)
		ORDER BY number DESC LIMIT $3`, vin, below, count)
	if err != nil {
		return nil, databaseTrouble("reading the saved trips", err)
	}
	sealedTrips, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		return nil, databaseTrouble("reading the saved trips", err)
	}
	trips := []uconnect.Trip{}
	for _, sealed := range sealedTrips {
		if trip, opened := p.openTrip(sealed); opened {
			trips = append(trips, trip)
		}
	}
	return trips, nil
}

// SavedTripNumbers returns the numbers of the saved trips, highest first,
// without opening them.
func (p *Postgres) SavedTripNumbers(ctx context.Context, vin string) ([]int, error) {
	// pgx hands a failed query's error to the rows as well, so it's checked
	// once, after collecting them.
	rows, _ := p.pool.Query(ctx, `SELECT number FROM trips WHERE vin = $1 ORDER BY number DESC`, vin)
	numbers, err := pgx.CollectRows(rows, pgx.RowTo[int])
	if err != nil {
		return nil, databaseTrouble("reading the saved trip numbers", err)
	}
	return numbers, nil
}

func (p *Postgres) openTrip(sealed []byte) (uconnect.Trip, bool) {
	plain, err := p.sealer.open(tripPurpose, sealed)
	if err != nil {
		return uconnect.Trip{}, false
	}
	var trip uconnect.Trip
	if err := json.Unmarshal(plain, &trip); err != nil {
		return uconnect.Trip{}, false
	}
	return trip, true
}
