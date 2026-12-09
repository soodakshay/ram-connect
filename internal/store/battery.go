package store

import (
	"context"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// BatteryReading is the 12-volt battery as one of the truck's reports gave
// it. Either value can be missing: the truck doesn't always send both.
type BatteryReading struct {
	ReportedAt time.Time `json:"reportedAt"`
	Charge     *float64  `json:"charge,omitempty"`
	Volts      *float64  `json:"volts,omitempty"`
}

// Readings are kept this long before the newest one: enough to see a
// season's pattern without keeping them forever.
const batteryReadingsKept = 180 * 24 * time.Hour

// SaveBatteryReading keeps a reading once per report, and lets go of the
// readings more than 180 days older than it.
func (p *Postgres) SaveBatteryReading(ctx context.Context, vin string, reading BatteryReading) error {
	_, err := p.pool.Exec(ctx, `WITH added AS (
			INSERT INTO battery_readings (vin, reported_at, charge, volts) VALUES ($1, $2, $3, $4)
			ON CONFLICT (vin, reported_at) DO NOTHING
		)
		DELETE FROM battery_readings WHERE vin = $1 AND reported_at < $5`,
		vin, reading.ReportedAt, reading.Charge, reading.Volts, oldestKeptBeside(reading))
	if err != nil {
		return databaseTrouble("saving a battery reading", err)
	}
	return nil
}

// BatteryReadingsSince returns the readings reported at or after since,
// oldest first.
func (p *Postgres) BatteryReadingsSince(ctx context.Context, vin string, since time.Time) ([]BatteryReading, error) {
	readings, err := collectBatteryReadings(p.pool.Query(ctx, `SELECT reported_at, charge, volts
		FROM battery_readings WHERE vin = $1 AND reported_at >= $2 ORDER BY reported_at`, vin, since))
	if err != nil {
		return nil, databaseTrouble("reading the battery readings", err)
	}
	for index := range readings {
		readings[index].ReportedAt = readings[index].ReportedAt.UTC()
	}
	return readings, nil
}

// collectBatteryReadings reads the rows a query answered with, whether the
// query failed straight away or part way through.
func collectBatteryReadings(rows pgx.Rows, err error) ([]BatteryReading, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[BatteryReading])
}

func (m *Memory) SaveBatteryReading(_ context.Context, vin string, reading BatteryReading) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	if m.batteryReadings == nil {
		m.batteryReadings = map[string][]BatteryReading{}
	}
	readings := m.batteryReadings[vin]
	if !hasReadingFrom(readings, reading.ReportedAt) {
		readings = append(readings, reading)
	}
	m.batteryReadings[vin] = readingsFrom(readings, oldestKeptBeside(reading))
	return nil
}

func (m *Memory) BatteryReadingsSince(_ context.Context, vin string, since time.Time) ([]BatteryReading, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	return readingsFrom(m.batteryReadings[vin], since), nil
}

func oldestKeptBeside(reading BatteryReading) time.Time {
	return reading.ReportedAt.Add(-batteryReadingsKept)
}

func hasReadingFrom(readings []BatteryReading, reportedAt time.Time) bool {
	return slices.ContainsFunc(readings, func(reading BatteryReading) bool {
		return reading.ReportedAt.Equal(reportedAt)
	})
}

// readingsFrom returns the readings at or after since, oldest first, in a
// new slice.
func readingsFrom(readings []BatteryReading, since time.Time) []BatteryReading {
	kept := []BatteryReading{}
	for _, reading := range readings {
		if !reading.ReportedAt.Before(since) {
			kept = append(kept, reading)
		}
	}
	slices.SortFunc(kept, func(a, b BatteryReading) int { return a.ReportedAt.Compare(b.ReportedAt) })
	return kept
}
