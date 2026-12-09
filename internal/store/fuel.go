package store

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// FuelReading is the tank as one of the truck's reports gave it. Any value
// can be missing: the truck doesn't always send them all.
type FuelReading struct {
	ReportedAt time.Time `json:"reportedAt"`
	Percent    *float64  `json:"percent,omitempty"`
	Litres     *float64  `json:"litres,omitempty"`
	Odometer   *float64  `json:"odometer,omitempty"`
}

// FillUp is a fill-up the owner priced, hid or added himself. At is when the
// tank showed fuller (for one spotted in the readings) or when he says he
// filled up (Manual). Litres is kept only for manual ones; a spotted one's
// litres come from its readings.
type FillUp struct {
	At            time.Time `json:"at"`
	Manual        bool      `json:"manual"`
	Litres        *float64  `json:"litres,omitempty"`
	Odometer      *float64  `json:"odometer,omitempty"`
	PricePerLitre *float64  `json:"pricePerLitre,omitempty"`
	TotalPaid     *float64  `json:"totalPaid,omitempty"`
	Dismissed     bool      `json:"dismissed"`
}

// FuelSettings is the tank's size, when the owner has said it, and the money
// prices are in.
type FuelSettings struct {
	TankLitres *float64 `json:"tankLitres"`
	Currency   string   `json:"currency"`
}

// DefaultCurrency is what prices are in until the owner picks another.
const DefaultCurrency = "CAD"

// A year of readings covers every fill-up the app shows.
const fuelReadingsKept = 365 * 24 * time.Hour

// SaveFuelReading keeps a reading once per report, and lets go of the
// readings more than 365 days older than it.
func (p *Postgres) SaveFuelReading(ctx context.Context, vin string, reading FuelReading) error {
	_, err := p.pool.Exec(ctx, `WITH added AS (
			INSERT INTO fuel_readings (vin, reported_at, percent, litres, odometer) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (vin, reported_at) DO NOTHING
		)
		DELETE FROM fuel_readings WHERE vin = $1 AND reported_at < $6`,
		vin, reading.ReportedAt, reading.Percent, reading.Litres, reading.Odometer, oldestFuelKeptBeside(reading))
	if err != nil {
		return databaseTrouble("saving a fuel reading", err)
	}
	return nil
}

// FuelReadingsSince returns the readings reported at or after since,
// oldest first.
func (p *Postgres) FuelReadingsSince(ctx context.Context, vin string, since time.Time) ([]FuelReading, error) {
	readings, err := collectFuelReadings(p.pool.Query(ctx, `SELECT reported_at, percent, litres, odometer
		FROM fuel_readings WHERE vin = $1 AND reported_at >= $2 ORDER BY reported_at`, vin, since))
	if err != nil {
		return nil, databaseTrouble("reading the fuel readings", err)
	}
	for index := range readings {
		readings[index].ReportedAt = readings[index].ReportedAt.UTC()
	}
	return readings, nil
}

func collectFuelReadings(rows pgx.Rows, err error) ([]FuelReading, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[FuelReading])
}

// SaveFillUp keeps a fill-up, replacing the one at the same time.
func (p *Postgres) SaveFillUp(ctx context.Context, vin string, fillUp FillUp) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO fill_ups
			(vin, at, manual, litres, odometer, price_per_litre, total_paid, dismissed)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (vin, at) DO UPDATE SET manual = EXCLUDED.manual, litres = EXCLUDED.litres,
			odometer = EXCLUDED.odometer, price_per_litre = EXCLUDED.price_per_litre,
			total_paid = EXCLUDED.total_paid, dismissed = EXCLUDED.dismissed`,
		vin, fillUp.At, fillUp.Manual, fillUp.Litres, fillUp.Odometer, fillUp.PricePerLitre,
		fillUp.TotalPaid, fillUp.Dismissed)
	if err != nil {
		return databaseTrouble("saving a fill-up", err)
	}
	return nil
}

// FillUpsSince returns the fill-ups at or after since, oldest first.
func (p *Postgres) FillUpsSince(ctx context.Context, vin string, since time.Time) ([]FillUp, error) {
	fillUps, err := collectFillUps(p.pool.Query(ctx, `SELECT at, manual, litres, odometer, price_per_litre,
			total_paid, dismissed
		FROM fill_ups WHERE vin = $1 AND at >= $2 ORDER BY at`, vin, since))
	if err != nil {
		return nil, databaseTrouble("reading the fill-ups", err)
	}
	for index := range fillUps {
		fillUps[index].At = fillUps[index].At.UTC()
	}
	return fillUps, nil
}

func collectFillUps(rows pgx.Rows, err error) ([]FillUp, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[FillUp])
}

// FuelSettings is the truck's fuel settings, in Canadian dollars with no
// tank size until the owner says otherwise.
func (p *Postgres) FuelSettings(ctx context.Context, vin string) (FuelSettings, error) {
	var settings FuelSettings
	err := p.pool.QueryRow(ctx, `SELECT tank_litres, currency FROM fuel_settings WHERE vin = $1`, vin).
		Scan(&settings.TankLitres, &settings.Currency)
	if errors.Is(err, pgx.ErrNoRows) {
		return FuelSettings{Currency: DefaultCurrency}, nil
	}
	if err != nil {
		return FuelSettings{}, databaseTrouble("reading the fuel settings", err)
	}
	return settings, nil
}

func (p *Postgres) SaveFuelSettings(ctx context.Context, vin string, settings FuelSettings) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO fuel_settings (vin, tank_litres, currency) VALUES ($1, $2, $3)
		ON CONFLICT (vin) DO UPDATE SET tank_litres = EXCLUDED.tank_litres, currency = EXCLUDED.currency`,
		vin, settings.TankLitres, settings.Currency)
	if err != nil {
		return databaseTrouble("saving the fuel settings", err)
	}
	return nil
}

func (m *Memory) SaveFuelReading(_ context.Context, vin string, reading FuelReading) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	kept := m.fuelFor(vin)
	if !slices.ContainsFunc(kept.readings, func(saved FuelReading) bool { return saved.ReportedAt.Equal(reading.ReportedAt) }) {
		kept.readings = append(kept.readings, reading)
	}
	kept.readings = fuelReadingsFrom(kept.readings, oldestFuelKeptBeside(reading))
	return nil
}

func (m *Memory) FuelReadingsSince(_ context.Context, vin string, since time.Time) ([]FuelReading, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	return fuelReadingsFrom(m.fuelFor(vin).readings, since), nil
}

func (m *Memory) SaveFillUp(_ context.Context, vin string, fillUp FillUp) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	kept := m.fuelFor(vin)
	kept.fillUps = slices.DeleteFunc(kept.fillUps, func(saved FillUp) bool { return saved.At.Equal(fillUp.At) })
	kept.fillUps = append(kept.fillUps, fillUp)
	return nil
}

func (m *Memory) FillUpsSince(_ context.Context, vin string, since time.Time) ([]FillUp, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	found := []FillUp{}
	for _, fillUp := range m.fuelFor(vin).fillUps {
		if !fillUp.At.Before(since) {
			found = append(found, fillUp)
		}
	}
	slices.SortFunc(found, func(a, b FillUp) int { return a.At.Compare(b.At) })
	return found, nil
}

func (m *Memory) FuelSettings(_ context.Context, vin string) (FuelSettings, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	if settings := m.fuelFor(vin).settings; settings != nil {
		return *settings, nil
	}
	return FuelSettings{Currency: DefaultCurrency}, nil
}

func (m *Memory) SaveFuelSettings(_ context.Context, vin string, settings FuelSettings) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	m.fuelFor(vin).settings = &settings
	return nil
}

// fuelMemory is one truck's fuel in the memory store.
type fuelMemory struct {
	readings []FuelReading
	fillUps  []FillUp
	settings *FuelSettings
}

// fuelFor is the truck's fuel, made on first use. The caller holds the
// mutex.
func (m *Memory) fuelFor(vin string) *fuelMemory {
	if m.fuel == nil {
		m.fuel = map[string]*fuelMemory{}
	}
	if m.fuel[vin] == nil {
		m.fuel[vin] = &fuelMemory{}
	}
	return m.fuel[vin]
}

func oldestFuelKeptBeside(reading FuelReading) time.Time {
	return reading.ReportedAt.Add(-fuelReadingsKept)
}

// fuelReadingsFrom returns the readings at or after since, oldest first, in
// a new slice.
func fuelReadingsFrom(readings []FuelReading, since time.Time) []FuelReading {
	kept := []FuelReading{}
	for _, reading := range readings {
		if !reading.ReportedAt.Before(since) {
			kept = append(kept, reading)
		}
	}
	slices.SortFunc(kept, func(a, b FuelReading) int { return a.ReportedAt.Compare(b.ReportedAt) })
	return kept
}
