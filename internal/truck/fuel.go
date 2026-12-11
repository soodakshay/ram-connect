package truck

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"ram-connect/internal/store"
	"ram-connect/internal/uconnect"
)

// FuelStore keeps the fuel readings from the truck's reports, the fill-ups
// the owner priced, hid or added, and his fuel settings. *store.Postgres and
// *store.Memory are the real ones.
type FuelStore interface {
	SaveFuelReading(ctx context.Context, vin string, reading store.FuelReading) error
	FuelReadingsSince(ctx context.Context, vin string, since time.Time) ([]store.FuelReading, error)
	SaveFillUp(ctx context.Context, vin string, fillUp store.FillUp) error
	FillUpsSince(ctx context.Context, vin string, since time.Time) ([]store.FillUp, error)
	FuelSettings(ctx context.Context, vin string) (store.FuelSettings, error)
	SaveFuelSettings(ctx context.Context, vin string, settings store.FuelSettings) error
}

var (
	// ErrBadFillUp means a fill-up's price, litres or time isn't one the
	// app can use.
	ErrBadFillUp = errors.New("that isn't a fill-up the app can use")
	// ErrNoFillUp means there's no fill-up with that ID.
	ErrNoFillUp = errors.New("there's no such fill-up")
	// ErrBadFuelSettings means a tank size or currency the app can't use.
	ErrBadFuelSettings = errors.New("those aren't fuel settings the app can use")
	// ErrFuelNotKept means nothing was set up to keep fuel.
	ErrFuelNotKept = errors.New("fuel isn't kept")
)

// Currencies are the ones prices can be in.
var Currencies = []string{"CAD", "USD", "EUR", "GBP", "AUD", "INR"}

// The limits keep typing slips out: a price per litre over 1,000 or a fill
// over 100,000 is a missed decimal point in any of the currencies above.
const (
	highestPricePerLitre = 1000.0
	highestTotalPaid     = 100000.0
	smallestTank         = 20.0
	largestTank          = 200.0
	smallestFill         = 1.0
	largestFill          = 300.0
	highestOdometer      = 2000000.0
)

// fillUpsShown is how far back the app lists fill-ups: the readings are
// kept a year.
const fillUpsShown = 365 * 24 * time.Hour

// A manual fill-up can be dated a little ahead, for a phone clock that's
// slightly off, but not into the future.
const fillUpClockSlack = 10 * time.Minute

// FillUpChange is what the owner can change on a fill-up: what he paid, and
// whether it's hidden because it wasn't one.
type FillUpChange struct {
	PricePerLitre *float64 `json:"pricePerLitre"`
	TotalPaid     *float64 `json:"totalPaid"`
	Dismissed     bool     `json:"dismissed"`
}

// NewFillUp is a fill-up the owner adds himself, for one the readings missed.
type NewFillUp struct {
	At            time.Time `json:"at"`
	Litres        *float64  `json:"litres"`
	Odometer      *float64  `json:"odometer"`
	PricePerLitre *float64  `json:"pricePerLitre"`
	TotalPaid     *float64  `json:"totalPaid"`
}

// fuelWatch saves a reading from each new report the server reads, and
// keeps the fill-ups.
type fuelWatch struct {
	fuel   FuelStore
	clock  uconnect.Clock
	logger *slog.Logger

	mutex     sync.Mutex
	lastSaved map[string]time.Time
}

// WatchFuel saves the fuel from every new report Overview reads, for Fuel
// to spot fill-ups in. Without it there are no readings or fill-ups.
func (t *Truck) WatchFuel(fuel FuelStore, clock uconnect.Clock, logger *slog.Logger) {
	t.fuel = &fuelWatch{fuel: fuel, clock: clock, logger: logger, lastSaved: map[string]time.Time{}}
}

// recordFuel saves the fuel reading from a status, once per report. It's a
// side job of reading the status, so trouble is logged, not passed on.
func (t *Truck) recordFuel(ctx context.Context, vin string, status uconnect.Status) {
	reading, found := fuelReadingIn(status)
	if t.fuel == nil || !found {
		return
	}
	t.fuel.save(ctx, vin, reading)
}

func fuelReadingIn(status uconnect.Status) (store.FuelReading, bool) {
	fuel := status.Fuel
	litres := litresIn(fuel.Amount)
	if fuel.ReportedAt == nil || (fuel.Percent == nil && litres == nil) {
		return store.FuelReading{}, false
	}
	reading := store.FuelReading{ReportedAt: *fuel.ReportedAt, Percent: fuel.Percent, Litres: litres}
	if status.Odometer != nil {
		odometer := status.Odometer.Value
		reading.Odometer = &odometer
	}
	return reading, true
}

// litresIn is the amount when it's in litres, the only unit the fill-up
// sums can use.
func litresIn(amount *uconnect.Measurement) *float64 {
	if amount == nil || !slices.Contains([]string{"l", "litres", "liters"}, strings.ToLower(amount.Unit)) {
		return nil
	}
	litres := amount.Value
	return &litres
}

func (w *fuelWatch) save(ctx context.Context, vin string, reading store.FuelReading) {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	if lastSaved, seen := w.lastSaved[vin]; seen && !reading.ReportedAt.After(lastSaved) {
		return
	}
	err := w.fuel.SaveFuelReading(ctx, vin, reading)
	switch {
	case errors.Is(err, context.Canceled):
		w.logger.Debug("The app stopped waiting before a fuel reading was saved; the next status read saves it")
	case err != nil:
		w.logger.Warn("Couldn't save a fuel reading; the next status read tries again", "error", err)
	default:
		w.lastSaved[vin] = reading.ReportedAt
	}
}

// SetFillUp changes what the owner paid for a fill-up, or hides it. The ID is
// the fill-up's time in Unix seconds, as Fuel gives it.
func (t *Truck) SetFillUp(ctx context.Context, id int64, change FillUpChange) error {
	if !isPrice(change.PricePerLitre, highestPricePerLitre) || !isPrice(change.TotalPaid, highestTotalPaid) {
		return ErrBadFillUp
	}
	if t.fuel == nil {
		return ErrFuelNotKept
	}
	_, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return err
	}
	fillUp, err := t.fillUpByID(ctx, vehicle.VIN, id)
	if err != nil {
		return err
	}
	fillUp.PricePerLitre, fillUp.TotalPaid, fillUp.Dismissed = change.PricePerLitre, change.TotalPaid, change.Dismissed
	return t.fuel.fuel.SaveFillUp(ctx, vehicle.VIN, fillUp)
}

// fillUpByID finds the fill-up as kept, or, for one only spotted in the
// readings, as it would be kept.
func (t *Truck) fillUpByID(ctx context.Context, vin string, id int64) (store.FillUp, error) {
	fuel, err := t.fuel.load(ctx, vin, t.fuel.clock.Now().Add(-fillUpsShown))
	if err != nil {
		return store.FillUp{}, err
	}
	for _, kept := range fuel.saved {
		if kept.At.Unix() == id {
			return kept, nil
		}
	}
	for _, spotted := range detectFillUps(fuel.readings, nil) {
		if spotted.at.Unix() == id {
			return store.FillUp{At: spotted.at, Odometer: spotted.odometer}, nil
		}
	}
	return store.FillUp{}, ErrNoFillUp
}

// AddFillUp keeps a fill-up the owner adds himself, for one the readings
// missed.
func (t *Truck) AddFillUp(ctx context.Context, added NewFillUp) error {
	if t.fuel == nil {
		return ErrFuelNotKept
	}
	if !t.fuel.isNewFillUp(added) {
		return ErrBadFillUp
	}
	_, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return err
	}
	// One fill-up per second of time, since that's its ID.
	_, err = t.fillUpByID(ctx, vehicle.VIN, added.At.Unix())
	switch {
	case err == nil:
		return ErrBadFillUp
	case !errors.Is(err, ErrNoFillUp):
		return err
	}
	return t.fuel.fuel.SaveFillUp(ctx, vehicle.VIN, store.FillUp{
		At: added.At.UTC().Truncate(time.Second), Manual: true, Litres: added.Litres, Odometer: added.Odometer,
		PricePerLitre: added.PricePerLitre, TotalPaid: added.TotalPaid,
	})
}

func (w *fuelWatch) isNewFillUp(added NewFillUp) bool {
	now := w.clock.Now()
	inRange := !added.At.IsZero() && !added.At.After(now.Add(fillUpClockSlack)) && !added.At.Before(now.Add(-fillUpsShown))
	return inRange && isWithin(added.Litres, smallestFill, largestFill) && isWithin(added.Odometer, 0, highestOdometer) &&
		isPrice(added.PricePerLitre, highestPricePerLitre) && isPrice(added.TotalPaid, highestTotalPaid)
}

// SetFuelSettings checks and keeps the tank size and currency.
func (t *Truck) SetFuelSettings(ctx context.Context, settings store.FuelSettings) (store.FuelSettings, error) {
	if !isWithin(settings.TankLitres, smallestTank, largestTank) || !slices.Contains(Currencies, settings.Currency) {
		return store.FuelSettings{}, ErrBadFuelSettings
	}
	if t.fuel == nil {
		return store.FuelSettings{}, ErrFuelNotKept
	}
	_, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return store.FuelSettings{}, err
	}
	if err := t.fuel.fuel.SaveFuelSettings(ctx, vehicle.VIN, settings); err != nil {
		return store.FuelSettings{}, err
	}
	return settings, nil
}

// isPrice is whether a price is missing or more than nothing and at most
// highest. NaN fails both comparisons, so it's turned down too.
func isPrice(price *float64, highest float64) bool {
	return price == nil || (*price > 0 && *price <= highest)
}

// isWithin is whether a value is missing or between lowest and highest.
func isWithin(value *float64, lowest, highest float64) bool {
	return value == nil || (*value >= lowest && *value <= highest)
}
