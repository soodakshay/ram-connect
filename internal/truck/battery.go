package truck

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"ram-connect/internal/store"
	"ram-connect/internal/uconnect"
)

// BatteryStore keeps the battery readings from the truck's reports.
// *store.Postgres and *store.Memory are the real ones.
type BatteryStore interface {
	SaveBatteryReading(ctx context.Context, vin string, reading store.BatteryReading) error
	BatteryReadingsSince(ctx context.Context, vin string, since time.Time) ([]store.BatteryReading, error)
}

// BatteryLevel sums up how the 12-volt battery is doing.
type BatteryLevel string

const (
	BatteryOK    BatteryLevel = "ok"
	BatteryWatch BatteryLevel = "watch"
	BatteryLow   BatteryLevel = "low"
)

// BatteryTrend is which way the charge has been going lately.
type BatteryTrend string

const (
	BatteryFalling BatteryTrend = "falling"
	BatterySteady  BatteryTrend = "steady"
	BatteryRising  BatteryTrend = "rising"
)

// The thresholds are guesses from the one time it mattered: a low battery
// charge while the engine was running, and a vent turned down with
// ERR_ACV_SOC. So below 65% it may already refuse things.
const lowChargeBelow = 65.0

// A battery losing this much a day while parked gets to the low level within
// days, which is worth knowing before it happens.
const fallingFastPerDay = 3.0

// A running engine's alternator holds the battery at 13.5–14.8 V, so a
// reading this low means it's resting and low, or not being charged, which
// is as bad. So it counts without knowing whether the engine was on.
const lowVoltsBelow = 12.2

// The sensor reads whole percents, so a change smaller than this a day is
// noise.
const steadyWithinPerDay = 1.0

// The trend looks at the last three days of readings, and only when there
// are enough of them spread far enough apart to mean something.
const (
	trendWindow      = 72 * time.Hour
	minTrendReadings = 3
	minTrendSpan     = 12 * time.Hour
)

// The trend, level and health always look at the last month, whatever
// stretch the app shows, so a week's view says the same as the home card.
const batteryHistoryAssessed = 30 * 24 * time.Hour

// The stretches the app can show, in days. The store keeps 180.
var batteryRanges = map[int]bool{7: true, 30: true, 90: true, 180: true}

const defaultBatteryDays = 30

// BatteryRangeOffered says whether the app may ask for this many days.
func BatteryRangeOffered(days int) bool {
	return batteryRanges[days]
}

// BatteryView is the stretch of readings the app wants, and the zone its
// days are cut in. The zero value is the last 30 days in UTC.
type BatteryView struct {
	Days int
	Zone *time.Location
}

func (v BatteryView) days() int {
	if v.Days == 0 {
		return defaultBatteryDays
	}
	return v.Days
}

func (v BatteryView) zone() *time.Location {
	if v.Zone == nil {
		return time.UTC
	}
	return v.Zone
}

// The health forecast looks at the last month of voltage readings, and
// only once there are enough of them spread far enough apart to mean
// something. A fall this steep is worth acting on before winter.
const (
	voltageHealthWindow = 30 * 24 * time.Hour
	minVoltageReadings  = 5
	minVoltageSpan      = 14 * 24 * time.Hour
	fallingVoltsPerDay  = -0.01
	voltageHealthDays   = 30
)

// BatteryWeakening is the one state a health warning has.
const BatteryWeakening = "weakening"

// BatteryHealth is the 12-volt battery's voltage forecast: the slope it's
// falling at and the drop that makes over the month.
type BatteryHealth struct {
	State       string  `json:"state"`
	VoltsPerDay float64 `json:"voltsPerDay"`
	Drop        float64 `json:"drop"`
	Note        string  `json:"note"`
}

// BatteryReport is the readings in the stretch the app asked for and what
// they add up to. Trend, ChargePerDay, Level and Health come from the last
// month and are left out when there's too little to go on; Insights cover
// the stretch shown. LowChargeBelow is the charge it calls low, for the app
// to draw.
type BatteryReport struct {
	Days           int                    `json:"days"`
	Readings       []store.BatteryReading `json:"readings"`
	Latest         *store.BatteryReading  `json:"latest,omitempty"`
	Trend          BatteryTrend           `json:"trend,omitempty"`
	ChargePerDay   *float64               `json:"chargePerDay,omitempty"`
	Level          BatteryLevel           `json:"level,omitempty"`
	Health         *BatteryHealth         `json:"health,omitempty"`
	Insights       *BatteryInsights       `json:"insights,omitempty"`
	LowChargeBelow float64                `json:"lowChargeBelow"`
}

// batteryWatch saves a reading from each new report the server reads.
type batteryWatch struct {
	readings BatteryStore
	clock    uconnect.Clock
	logger   *slog.Logger

	mutex     sync.Mutex
	lastSaved map[string]time.Time
}

// WatchBattery saves the battery reading from every new report Overview
// reads, for Battery to show. Without it there are no readings.
func (t *Truck) WatchBattery(readings BatteryStore, clock uconnect.Clock, logger *slog.Logger) {
	t.battery = &batteryWatch{readings: readings, clock: clock, logger: logger, lastSaved: map[string]time.Time{}}
}

// Battery reports the battery's readings over the stretch the app asked
// for and how it's doing.
func (t *Truck) Battery(ctx context.Context, view BatteryView) (BatteryReport, error) {
	if t.battery == nil {
		return assessBattery(nil, time.Time{}, view), nil
	}
	_, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return BatteryReport{}, err
	}
	now := t.battery.clock.Now()
	readings, err := t.battery.readings.BatteryReadingsSince(ctx, vehicle.VIN, earlier(shownFrom(now, view), now.Add(-batteryHistoryAssessed)))
	if err != nil {
		return BatteryReport{}, err
	}
	return assessBattery(readings, now, view), nil
}

func shownFrom(now time.Time, view BatteryView) time.Time {
	return now.Add(-time.Duration(view.days()) * 24 * time.Hour)
}

func earlier(first, second time.Time) time.Time {
	if first.Before(second) {
		return first
	}
	return second
}

// recordBattery saves the battery reading from a status, once per report.
// It's a side job of reading the status, so trouble is logged, not passed
// on.
func (t *Truck) recordBattery(ctx context.Context, vin string, status uconnect.Status) {
	reading, found := batteryReadingIn(status)
	if t.battery == nil || !found {
		return
	}
	t.battery.save(ctx, vin, reading)
}

func batteryReadingIn(status uconnect.Status) (store.BatteryReading, bool) {
	health := status.Health
	if health == nil || health.ReportedAt == nil || (health.BatteryCharge == nil && health.BatteryVolts == nil) {
		return store.BatteryReading{}, false
	}
	return store.BatteryReading{ReportedAt: *health.ReportedAt, Charge: health.BatteryCharge, Volts: health.BatteryVolts}, true
}

func (w *batteryWatch) save(ctx context.Context, vin string, reading store.BatteryReading) {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	if lastSaved, seen := w.lastSaved[vin]; seen && !reading.ReportedAt.After(lastSaved) {
		return
	}
	err := w.readings.SaveBatteryReading(ctx, vin, reading)
	switch {
	case errors.Is(err, context.Canceled):
		w.logger.Debug("The app stopped waiting before a battery reading was saved; the next status read saves it")
	case err != nil:
		w.logger.Warn("Couldn't save a battery reading; the next status read tries again", "error", err)
	default:
		w.lastSaved[vin] = reading.ReportedAt
	}
}

// assessBattery sums up readings, oldest first: the last month for the
// trend, level and health, and the stretch the app asked for for the
// insights.
func assessBattery(readings []store.BatteryReading, now time.Time, view BatteryView) BatteryReport {
	report := BatteryReport{Days: view.days(), Readings: readingsFrom(readings, shownFrom(now, view)), LowChargeBelow: lowChargeBelow}
	assessed := readingsFrom(readings, now.Add(-batteryHistoryAssessed))
	if len(assessed) == 0 {
		report.Insights = batteryInsights(report.Readings, nil, view.zone())
		return report
	}
	latest := assessed[len(assessed)-1]
	report.Latest = &latest
	if chargePerDay, known := chargeChangePerDay(assessed); known {
		report.ChargePerDay = &chargePerDay
		report.Trend = trendOf(chargePerDay)
	}
	report.Level = levelOf(latest, report.ChargePerDay)
	report.Health = voltageHealth(assessed)
	report.Insights = batteryInsights(report.Readings, report.ChargePerDay, view.zone())
	return report
}

// readingsFrom are the readings at or after from, never nil, so the app
// gets a list.
func readingsFrom(readings []store.BatteryReading, from time.Time) []store.BatteryReading {
	kept := []store.BatteryReading{}
	for _, reading := range readings {
		if !reading.ReportedAt.Before(from) {
			kept = append(kept, reading)
		}
	}
	return kept
}

// voltageHealth fits a line through the last month of voltage readings and
// warns when it's clearly falling or the latest reading is already low.
func voltageHealth(readings []store.BatteryReading) *BatteryHealth {
	recent := recentVolts(readings)
	if len(recent) < minVoltageReadings {
		return nil
	}
	if recent[len(recent)-1].ReportedAt.Sub(recent[0].ReportedAt) < minVoltageSpan {
		return nil
	}
	slope := slopePerDay(recent, func(reading store.BatteryReading) float64 { return *reading.Volts })
	latestVolts := *recent[len(recent)-1].Volts
	falling := slope < fallingVoltsPerDay
	if !falling && latestVolts >= lowVoltsBelow {
		return nil
	}
	drop := math.Abs(slope) * float64(voltageHealthDays)
	health := &BatteryHealth{
		State:       BatteryWeakening,
		VoltsPerDay: math.Round(slope*1000) / 1000,
		Drop:        math.Round(drop*100) / 100,
	}
	if falling {
		health.Note = fmt.Sprintf("Voltage has fallen %.1f V over 30 days; have it checked before winter.", drop)
	} else {
		health.Note = fmt.Sprintf("The battery is reading %.1f V; have it checked before winter.", latestVolts)
	}
	return health
}

// recentVolts are the readings with volts in the health window before the
// newest one.
func recentVolts(readings []store.BatteryReading) []store.BatteryReading {
	windowStart := readings[len(readings)-1].ReportedAt.Add(-voltageHealthWindow)
	var recent []store.BatteryReading
	for _, reading := range readings {
		if reading.Volts != nil && !reading.ReportedAt.Before(windowStart) {
			recent = append(recent, reading)
		}
	}
	return recent
}

// chargeChangePerDay fits a straight line through the last few days of
// charge readings and gives its slope in percent a day, to one decimal.
func chargeChangePerDay(readings []store.BatteryReading) (float64, bool) {
	recent := recentCharges(readings)
	if len(recent) < minTrendReadings || recent[len(recent)-1].ReportedAt.Sub(recent[0].ReportedAt) < minTrendSpan {
		return 0, false
	}
	return math.Round(slopePerDay(recent, func(reading store.BatteryReading) float64 { return *reading.Charge })*10) / 10, true
}

// recentCharges are the readings with a charge in the trend window before
// the newest one.
func recentCharges(readings []store.BatteryReading) []store.BatteryReading {
	windowStart := readings[len(readings)-1].ReportedAt.Add(-trendWindow)
	var recent []store.BatteryReading
	for _, reading := range readings {
		if reading.Charge != nil && !reading.ReportedAt.Before(windowStart) {
			recent = append(recent, reading)
		}
	}
	return recent
}

// slopePerDay is the least-squares slope of a value over time, in days.
func slopePerDay(readings []store.BatteryReading, value func(store.BatteryReading) float64) float64 {
	first := readings[0].ReportedAt
	var sumDays, sumValue float64
	for _, reading := range readings {
		sumDays += daysBetween(first, reading.ReportedAt)
		sumValue += value(reading)
	}
	meanDays := sumDays / float64(len(readings))
	meanValue := sumValue / float64(len(readings))

	var covariance, variance float64
	for _, reading := range readings {
		dayOffset := daysBetween(first, reading.ReportedAt) - meanDays
		covariance += dayOffset * (value(reading) - meanValue)
		variance += dayOffset * dayOffset
	}
	return covariance / variance
}

func daysBetween(from, to time.Time) float64 {
	return to.Sub(from).Hours() / 24
}

func trendOf(chargePerDay float64) BatteryTrend {
	switch {
	case chargePerDay <= -steadyWithinPerDay:
		return BatteryFalling
	case chargePerDay >= steadyWithinPerDay:
		return BatteryRising
	default:
		return BatterySteady
	}
}

func levelOf(latest store.BatteryReading, chargePerDay *float64) BatteryLevel {
	switch {
	case latest.Charge != nil && *latest.Charge < lowChargeBelow:
		return BatteryLow
	case latest.Volts != nil && *latest.Volts < lowVoltsBelow:
		return BatteryLow
	case chargePerDay != nil && *chargePerDay <= -fallingFastPerDay:
		return BatteryWatch
	default:
		return BatteryOK
	}
}
