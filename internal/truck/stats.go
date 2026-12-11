package truck

import (
	"cmp"
	"context"
	"math"
	"slices"
	"time"

	"ram-connect/internal/store"
	"ram-connect/internal/uconnect"
)

// statsPeriods is how many weeks, and how many months, the charts show.
const statsPeriods = 12

// newestDrives is how many recent drives are listed with their economy.
const newestDrives = 12

// economyShortestDrive is the shortest drive whose own L/100 km counts.
// Below it the number says more about rounding and a cold start than about
// the truck: 0.1 L over 0.3 km reads as 33 L/100 km. Period totals still
// count short drives, since they divide all the fuel by all the distance.
const economyShortestDrive = 2.0

// Stats sums up the trips the app has saved. Only trips the app has read
// from Ram are saved, so Trips and OldestTrip say what it's based on.
// Distances and fuel are in the trips' own units (km and L for this truck).
type Stats struct {
	Trips        int            `json:"trips"`
	OldestTrip   *time.Time     `json:"oldestTrip,omitempty"`
	DistanceUnit string         `json:"distanceUnit"`
	FuelUnit     string         `json:"fuelUnit"`
	Week         Totals         `json:"week"`
	Month        Totals         `json:"month"`
	Year         Totals         `json:"year"`
	Weeks        []PeriodTotals `json:"weeks"`
	Months       []PeriodTotals `json:"months"`
	Drives       []DriveEconomy `json:"drives"`
	Best         *DriveEconomy  `json:"best,omitempty"`
	Worst        *DriveEconomy  `json:"worst,omitempty"`
	Recap        *Recap         `json:"recap,omitempty"`
}

// Recap compares this calendar month with the three before it. Now is the
// current, partial month; Before is the average of the earlier months that
// had trips. Work distance follows the mileage log's rule: the owner's own tag
// wins over Ram's work flag, and Ram's "not work" never makes a trip
// personal. Fuel cost is what the priced fill-ups in a month cost.
type Recap struct {
	Month              string   `json:"month"`
	Now                Totals   `json:"now"`
	FuelCost           *float64 `json:"fuelCost,omitempty"`
	Currency           string   `json:"currency,omitempty"`
	WorkDistance       float64  `json:"workDistance"`
	WorkShare          float64  `json:"workShare"`
	Before             Totals   `json:"before"`
	BeforeFuelCost     *float64 `json:"beforeFuelCost,omitempty"`
	BeforeWorkDistance float64  `json:"beforeWorkDistance"`
	BeforeWorkShare    float64  `json:"beforeWorkShare"`
	Months             int      `json:"months"`
}

// Totals adds up the drives in a stretch of time. Economy is fuel per 100
// distance units, left out when no drive had both.
type Totals struct {
	Trips    int      `json:"trips"`
	Distance float64  `json:"distance"`
	Seconds  int64    `json:"seconds"`
	Fuel     float64  `json:"fuel"`
	Economy  *float64 `json:"economy,omitempty"`
}

// PeriodTotals is one week or month of a chart, from Start.
type PeriodTotals struct {
	Start time.Time `json:"start"`
	Totals
}

// DriveEconomy is one drive's fuel per 100 distance units.
type DriveEconomy struct {
	ID        string    `json:"id"`
	StartedAt time.Time `json:"startedAt"`
	Distance  float64   `json:"distance"`
	Fuel      float64   `json:"fuel"`
	Economy   float64   `json:"economy"`
}

// Stats sums up the saved trips as of now. Weeks start on Monday and
// periods are cut in now's time zone, which the app sends as its own, so
// they match the days it shows trips under. It asks Ram nothing.
func (t *Truck) Stats(ctx context.Context, now time.Time) (Stats, error) {
	_, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return Stats{}, err
	}
	calendar := calendarAt(now)
	trips, err := t.tripStore.SavedTripsSince(ctx, vehicle.VIN, calendar.earliest())
	if err != nil {
		return Stats{}, err
	}
	tags, err := t.tagsFor(ctx, vehicle.VIN)
	if err != nil {
		return Stats{}, err
	}
	fillUps, currency, err := t.recapFillUps(ctx, vehicle.VIN, now.Add(-fillUpsShown))
	if err != nil {
		return Stats{}, err
	}
	stats := statsFrom(trips, calendar)
	stats.Recap = recapFrom(trips, tags, fillUps, currency, calendar)
	return stats, nil
}

// recapFillUps is the fill-ups the recap prices, as the fuel screen shows
// them, so a fill-up spotted in the readings has its litres too. The currency
// is the one the fuel screen uses. Without fuel kept there are none.
func (t *Truck) recapFillUps(ctx context.Context, vin string, since time.Time) ([]FillUpView, string, error) {
	if t.fuel == nil {
		return nil, "", nil
	}
	fuel, err := t.fuel.load(ctx, vin, since)
	if err != nil {
		return nil, "", err
	}
	return fillUpViews(detectFillUps(fuel.readings, fuel.settings.TankLitres), fuel.saved), fuel.settings.Currency, nil
}

// calendar holds where each period starts, as of one moment.
type calendar struct {
	weekStart  time.Time
	monthStart time.Time
	yearStart  time.Time
	weeks      []time.Time
	months     []time.Time
}

func calendarAt(now time.Time) calendar {
	thisWeek := startOfWeek(now)
	thisMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	periods := calendar{
		weekStart:  thisWeek,
		monthStart: thisMonth,
		yearStart:  time.Date(now.Year(), time.January, 1, 0, 0, 0, 0, now.Location()),
	}
	for back := statsPeriods - 1; back >= 0; back-- {
		periods.weeks = append(periods.weeks, thisWeek.AddDate(0, 0, -7*back))
		periods.months = append(periods.months, thisMonth.AddDate(0, -back, 0))
	}
	return periods
}

// startOfWeek is midnight on the Monday of moment's week.
func startOfWeek(moment time.Time) time.Time {
	daysSinceMonday := (int(moment.Weekday()) + 6) % 7
	return time.Date(moment.Year(), moment.Month(), moment.Day()-daysSinceMonday, 0, 0, 0, 0, moment.Location())
}

// earliest is the start of the oldest period anything is counted in.
func (c calendar) earliest() time.Time {
	return slices.MinFunc([]time.Time{c.weeks[0], c.months[0], c.yearStart}, time.Time.Compare)
}

func statsFrom(trips []uconnect.Trip, periods calendar) Stats {
	stats := Stats{
		Trips:        len(trips),
		OldestTrip:   oldestStart(trips),
		DistanceUnit: unitOf(trips, distanceOf, "km"),
		FuelUnit:     unitOf(trips, fuelOf, "L"),
		Week:         totalsSince(trips, periods.weekStart),
		Month:        totalsSince(trips, periods.monthStart),
		Year:         totalsSince(trips, periods.yearStart),
		Weeks:        totalsPer(trips, periods.weeks, periods.weekStart.AddDate(0, 0, 7)),
		Months:       totalsPer(trips, periods.months, periods.monthStart.AddDate(0, 1, 0)),
	}
	drives := drivesWithEconomy(trips)
	stats.Drives = drives[:min(newestDrives, len(drives))]
	stats.Best, stats.Worst = bestAndWorst(drives)
	return stats
}

func oldestStart(trips []uconnect.Trip) *time.Time {
	if len(trips) == 0 {
		return nil
	}
	oldest := slices.MinFunc(trips, func(a, b uconnect.Trip) int { return a.StartedAt.Compare(b.StartedAt) })
	return &oldest.StartedAt
}

func distanceOf(trip uconnect.Trip) *uconnect.Measurement { return trip.Distance }
func fuelOf(trip uconnect.Trip) *uconnect.Measurement     { return trip.FuelUsed }

// unitOf is the unit the trips give a measurement in, or fallback when
// none has it. Ram's trip report gives every trip the same units.
func unitOf(trips []uconnect.Trip, measurement func(uconnect.Trip) *uconnect.Measurement, fallback string) string {
	for _, trip := range trips {
		if measured := measurement(trip); measured != nil {
			return measured.Unit
		}
	}
	return fallback
}

func totalsSince(trips []uconnect.Trip, start time.Time) Totals {
	return totalsBetween(trips, start, time.Time{})
}

// totalsPer adds up each period, the last one ending at end.
func totalsPer(trips []uconnect.Trip, starts []time.Time, end time.Time) []PeriodTotals {
	periods := make([]PeriodTotals, len(starts))
	for index, start := range starts {
		periodEnd := end
		if index+1 < len(starts) {
			periodEnd = starts[index+1]
		}
		periods[index] = PeriodTotals{Start: start, Totals: totalsBetween(trips, start, periodEnd)}
	}
	return periods
}

// totalsBetween adds up the trips that started from start until end, or
// with no end when end is zero.
func totalsBetween(trips []uconnect.Trip, start, end time.Time) Totals {
	var sum tally
	for _, trip := range trips {
		startedInside := !trip.StartedAt.Before(start) && (end.IsZero() || trip.StartedAt.Before(end))
		if startedInside {
			sum.add(trip)
		}
	}
	return sum.totals()
}

// tally keeps running sums, with the fuel and distance of drives that gave
// both kept apart for the economy.
type tally struct {
	trips           int
	distance        float64
	seconds         int64
	fuel            float64
	economyDistance float64
	economyFuel     float64
}

func (t *tally) add(trip uconnect.Trip) {
	distance, fuel := valueOf(trip.Distance), valueOf(trip.FuelUsed)
	t.trips++
	t.distance += distance
	t.fuel += fuel
	t.seconds += int64(max(trip.EndedAt.Sub(trip.StartedAt), 0) / time.Second)
	if trip.Distance != nil && trip.FuelUsed != nil {
		t.economyDistance += distance
		t.economyFuel += fuel
	}
}

func (t tally) totals() Totals {
	totals := Totals{Trips: t.trips, Distance: t.distance, Seconds: t.seconds, Fuel: t.fuel}
	if t.economyDistance > 0 {
		economy := fuelPer100(t.economyFuel, t.economyDistance)
		totals.Economy = &economy
	}
	return totals
}

func valueOf(measured *uconnect.Measurement) float64 {
	if measured == nil {
		return 0
	}
	return measured.Value
}

func fuelPer100(fuel, distance float64) float64 {
	return fuel / distance * 100
}

// drivesWithEconomy lists, newest first, the drives long enough for their
// own economy to mean something and that say how much fuel they used.
func drivesWithEconomy(trips []uconnect.Trip) []DriveEconomy {
	drives := []DriveEconomy{}
	for _, trip := range trips {
		distance, fuel := valueOf(trip.Distance), valueOf(trip.FuelUsed)
		if distance < economyShortestDrive || fuel <= 0 {
			continue
		}
		drives = append(drives, DriveEconomy{
			ID: trip.ID, StartedAt: trip.StartedAt, Distance: distance, Fuel: fuel,
			Economy: fuelPer100(fuel, distance),
		})
	}
	slices.SortStableFunc(drives, func(a, b DriveEconomy) int { return b.StartedAt.Compare(a.StartedAt) })
	return drives
}

// bestAndWorst are the drives that used the least and the most fuel per
// distance.
func bestAndWorst(drives []DriveEconomy) (*DriveEconomy, *DriveEconomy) {
	if len(drives) == 0 {
		return nil, nil
	}
	byEconomy := func(a, b DriveEconomy) int { return cmp.Compare(a.Economy, b.Economy) }
	best, worst := slices.MinFunc(drives, byEconomy), slices.MaxFunc(drives, byEconomy)
	return &best, &worst
}

// recapMonth is one calendar month's figures for the recap.
type recapMonth struct {
	totals          Totals
	economyDistance float64
	economyFuel     float64
	fuelCost        *float64
	workDistance    float64
	workShare       float64
}

// recapFrom compares this month with the three before it, or nil when this
// month has no trips. The earlier months are averaged over the ones that had
// trips, so a quiet month doesn't drag the average to nothing.
func recapFrom(trips []uconnect.Trip, tags map[int]store.TripTag, fillUps []FillUpView, currency string, periods calendar) *Recap {
	current := recapMonthFigures(trips, tags, fillUps, periods.monthStart, periods.monthStart.AddDate(0, 1, 0))
	if current.totals.Trips == 0 {
		return nil
	}
	recap := &Recap{
		Month:        periods.monthStart.Format("2006-01"),
		Now:          current.totals,
		FuelCost:     current.fuelCost,
		Currency:     currency,
		WorkDistance: current.workDistance,
		WorkShare:    current.workShare,
	}
	earlier := make([]recapMonth, 0, 3)
	for back := 1; back <= 3; back++ {
		start := periods.monthStart.AddDate(0, -back, 0)
		earlier = append(earlier, recapMonthFigures(trips, tags, fillUps, start, start.AddDate(0, 1, 0)))
	}
	recap.averageEarlier(earlier)
	return recap
}

// recapMonthFigures adds up the trips and priced fill-ups that started in a
// month. Work distance uses the mileage log's purpose, so a tag wins over
// Ram's flag.
func recapMonthFigures(trips []uconnect.Trip, tags map[int]store.TripTag, fillUps []FillUpView, start, end time.Time) recapMonth {
	var sum tally
	workDistance := 0.0
	for _, trip := range trips {
		if trip.StartedAt.Before(start) || !trip.StartedAt.Before(end) {
			continue
		}
		sum.add(trip)
		workDistance += workDistanceOf(trip, tags)
	}
	month := recapMonth{
		totals:          sum.totals(),
		economyDistance: sum.economyDistance,
		economyFuel:     sum.economyFuel,
		fuelCost:        fuelCostIn(fillUps, start, end),
		workDistance:    workDistance,
	}
	if month.totals.Distance > 0 {
		month.workShare = workDistance / month.totals.Distance
	}
	return month
}

// averageEarlier averages the earlier months that had trips into Before.
// Months says how many of the three had any, so the app can tell nothing to
// compare from a quiet month. Economy stays a ratio of the combined fuel and
// distance, not an average of each month's.
func (r *Recap) averageEarlier(months []recapMonth) {
	var trips int
	var seconds int64
	var distance, fuel, economyDistance, economyFuel, workDistance, fuelCost float64
	var monthsWithTrips, priced int
	for _, month := range months {
		if month.totals.Trips == 0 {
			continue
		}
		monthsWithTrips++
		trips += month.totals.Trips
		seconds += month.totals.Seconds
		distance += month.totals.Distance
		fuel += month.totals.Fuel
		economyDistance += month.economyDistance
		economyFuel += month.economyFuel
		workDistance += month.workDistance
		if month.fuelCost != nil {
			fuelCost += *month.fuelCost
			priced++
		}
	}
	r.Months = monthsWithTrips
	if monthsWithTrips == 0 {
		return
	}
	divisor := float64(monthsWithTrips)
	before := Totals{
		Trips:    int(math.Round(float64(trips) / divisor)),
		Distance: distance / divisor,
		Seconds:  int64(math.Round(float64(seconds) / divisor)),
		Fuel:     fuel / divisor,
	}
	if economyDistance > 0 {
		economy := fuelPer100(economyFuel, economyDistance)
		before.Economy = &economy
	}
	r.Before = before
	r.BeforeWorkDistance = workDistance / divisor
	if before.Distance > 0 {
		r.BeforeWorkShare = r.BeforeWorkDistance / before.Distance
	}
	if priced > 0 {
		cost := fuelCost / divisor
		r.BeforeFuelCost = &cost
	}
}

// workDistanceOf is the trip's distance when the mileage log calls it work.
func workDistanceOf(trip uconnect.Trip, tags map[int]store.TripTag) float64 {
	if trip.Distance == nil || mileageEntry(trip, tags).Purpose != PurposeWork {
		return 0
	}
	return trip.Distance.Value
}

// fuelCostIn is what the priced fill-ups that happened in a month cost, or
// nil when none was priced.
func fuelCostIn(fillUps []FillUpView, start, end time.Time) *float64 {
	cost := 0.0
	priced := false
	for _, fillUp := range fillUps {
		if fillUp.Dismissed || fillUp.Cost == nil || !happenedBetween(fillUp.At, start, end) {
			continue
		}
		cost += *fillUp.Cost
		priced = true
	}
	if !priced {
		return nil
	}
	return &cost
}
