package truck

import (
	"context"
	"slices"
	"time"

	"ram-connect/internal/store"
	"ram-connect/internal/uconnect"
)

// A rise this big between two reports is a fill-up: well past what the
// gauge wobbles by as the truck sits on a slope or the fuel settles.
const (
	fillUpRisePercent = 15.0
	fillUpRiseLitres  = 10.0
)

// Burning a fill-up's worth off takes well over 30 km of driving, so a
// drop back within that (or within six hours, without odometers) is the
// gauge, not the driving.
const (
	blipDriving = 30.0
	blipWithin  = 6 * time.Hour
)

// The app asks what a fill-up cost while it's fresh in the owner's mind.
const askPriceWithin = 14 * 24 * time.Hour

// A month's cost per 100 km needs this much priced driving to mean much.
const leastPricedDistance = 10.0

// monthsShown is how many months the fuel screen goes back.
const monthsShown = 12

// The next-fill-up guess looks at a month of driving for the economy and
// the last two weeks for the pace.
const (
	forecastEconomyWindow = 30 * 24 * time.Hour
	forecastPaceWindow    = 14 * 24 * time.Hour
	forecastPaceDays      = 14.0
)

// A tank this close to full is full enough that a fill-up wouldn't take
// much, so the guess says so instead of costing it.
const nearlyFullTank = 0.99

// The fuel check compares a month of driving with the one before it. It
// needs this much driving in each month to say anything, and only speaks
// up when the economy is this much worse.
const (
	checkWindow      = 30 * 24 * time.Hour
	checkShortestRun = 100.0
	checkWorseShare  = 15.0
	checkShortTripKm = 5.0
	checkShortShare  = 40.0
	checkSmoothDrop  = 5.0
)

// FuelReport is the fill-ups of the last year, what they and the driving
// cost by month, and the fuel settings.
type FuelReport struct {
	Currency   string       `json:"currency"`
	Currencies []string     `json:"currencies"`
	TankLitres *float64     `json:"tankLitres"`
	FillUps    []FillUpView `json:"fillUps"`
	Months     []FuelMonth  `json:"months"`
	// AskPrice is the newest fill-up spotted in the last two weeks that has
	// no price, for the home card to ask about.
	AskPrice *FillUpView `json:"askPrice,omitempty"`
	// TripCosts is each saved trip's fuel at the price of the fill-up before
	// it (or the nearest after, before the first priced one), by trip ID.
	TripCosts map[string]float64 `json:"tripCosts"`
	// NextFillUp is a rough guess at when the tank runs out and what
	// filling it costs, or nil when it can't be guessed.
	NextFillUp *FillUpForecast `json:"nextFillUp,omitempty"`
	// FuelCheck is a nudge to look when the last 30 days' driving used more
	// fuel than the 30 days before, or nil when it didn't.
	FuelCheck *FuelCheck `json:"fuelCheck,omitempty"`
}

// FillUpForecast is a rough guess at the next fill-up: the litres left, how
// far and how many days that might last, and what filling the tank might
// cost. LitresLeft comes from the newest reading. RangeKm and DaysLeft are
// worked out from the last month's economy and the last two weeks' pace.
// CostToFill is the litres to fill at the newest price. Everything is
// approximate; a nearly full tank has no range, days or cost.
type FillUpForecast struct {
	LitresLeft    float64  `json:"litresLeft"`
	RangeKm       *float64 `json:"rangeKm,omitempty"`
	DaysLeft      *float64 `json:"daysLeft,omitempty"`
	CostToFill    *float64 `json:"costToFill,omitempty"`
	PricePerLitre *float64 `json:"pricePerLitre,omitempty"`
	FullTank      bool     `json:"fullTank"`
}

// FuelCheck says the last 30 days' driving used more fuel than the 30 days
// before, with the things that might explain it. PercentWorse is how much
// worse the economy is. Reasons is a list of short codes (short_trips,
// smoothness, winter). It's worth a look, never a diagnosis.
type FuelCheck struct {
	PercentWorse float64  `json:"percentWorse"`
	Reasons      []string `json:"reasons"`
}

// FillUpView is a fill-up as the app shows it. ID is its time in Unix
// seconds. Litres is as reported, entered, or worked out from the gauge's
// percent and the tank size (LitresEstimated). Cost is what was paid, or
// the price times the litres; PricePerLitre is as entered, or worked out
// from the total. DistanceSincePrevious is the saved driving between this
// fill-up and the one before it.
type FillUpView struct {
	ID                    int64     `json:"id"`
	At                    time.Time `json:"at"`
	Manual                bool      `json:"manual"`
	Dismissed             bool      `json:"dismissed"`
	Litres                *float64  `json:"litres,omitempty"`
	LitresEstimated       bool      `json:"litresEstimated,omitempty"`
	PercentAdded          *float64  `json:"percentAdded,omitempty"`
	Odometer              *float64  `json:"odometer,omitempty"`
	PricePerLitre         *float64  `json:"pricePerLitre,omitempty"`
	TotalPaid             *float64  `json:"totalPaid,omitempty"`
	Cost                  *float64  `json:"cost,omitempty"`
	DistanceSincePrevious *float64  `json:"distanceSincePrevious,omitempty"`
}

// FuelMonth is one month's fill-ups and driving. Spend is what the priced
// fill-ups cost. TripsCost is the fuel used on drives at the price before
// each, over PricedDistance; CostPer100 is that per 100 km. Work is the
// same for drives marked work in the mileage log.
type FuelMonth struct {
	Month          string   `json:"month"`
	FillUps        int      `json:"fillUps"`
	Unpriced       int      `json:"unpriced"`
	Litres         float64  `json:"litres"`
	Spend          float64  `json:"spend"`
	Distance       float64  `json:"distance"`
	PricedDistance float64  `json:"pricedDistance"`
	TripsCost      float64  `json:"tripsCost"`
	CostPer100     *float64 `json:"costPer100,omitempty"`
	WorkDistance   float64  `json:"workDistance"`
	WorkCost       float64  `json:"workCost"`
}

// spottedFillUp is a fill-up found in the readings.
type spottedFillUp struct {
	at              time.Time
	litres          *float64
	litresEstimated bool
	percentAdded    *float64
	odometer        *float64
}

// keptFuel is what the store has for one truck.
type keptFuel struct {
	readings []store.FuelReading
	saved    []store.FillUp
	settings store.FuelSettings
}

func (w *fuelWatch) load(ctx context.Context, vin string, since time.Time) (keptFuel, error) {
	readings, err := w.fuel.FuelReadingsSince(ctx, vin, since)
	if err != nil {
		return keptFuel{}, err
	}
	saved, err := w.fuel.FillUpsSince(ctx, vin, since)
	if err != nil {
		return keptFuel{}, err
	}
	settings, err := w.fuel.FuelSettings(ctx, vin)
	if err != nil {
		return keptFuel{}, err
	}
	return keptFuel{readings: readings, saved: saved, settings: settings}, nil
}

// Fuel reports the last year's fill-ups and what fuel cost by month, with
// months cut in now's time zone. It reads only what's saved; it asks Ram
// nothing.
func (t *Truck) Fuel(ctx context.Context, now time.Time) (FuelReport, error) {
	if t.fuel == nil {
		return buildFuelReport(now, keptFuel{settings: store.FuelSettings{Currency: store.DefaultCurrency}}, nil, nil), nil
	}
	_, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return FuelReport{}, err
	}
	fuel, err := t.fuel.load(ctx, vehicle.VIN, now.Add(-fillUpsShown))
	if err != nil {
		return FuelReport{}, err
	}
	trips, err := t.tripStore.SavedTripsSince(ctx, vehicle.VIN, now.Add(-fillUpsShown))
	if err != nil {
		return FuelReport{}, err
	}
	tags, err := t.tagsFor(ctx, vehicle.VIN)
	if err != nil {
		return FuelReport{}, err
	}
	return buildFuelReport(now, fuel, trips, tags), nil
}

func buildFuelReport(now time.Time, fuel keptFuel, trips []uconnect.Trip, tags map[int]store.TripTag) FuelReport {
	fillUps := fillUpViews(detectFillUps(fuel.readings, fuel.settings.TankLitres), fuel.saved)
	addDistances(fillUps, trips)
	tripCosts := costsOfTrips(trips, fillUps)
	return FuelReport{
		Currency: fuel.settings.Currency, Currencies: Currencies, TankLitres: fuel.settings.TankLitres,
		FillUps: newestFirst(fillUps), TripCosts: tripCosts,
		Months:     fuelMonths(now, fillUps, trips, tripCosts, tags),
		AskPrice:   fillUpToPrice(now, fillUps),
		NextFillUp: nextFillUpForecast(now, fuel, fillUps, trips),
		FuelCheck:  fuelCheck(now, trips),
	}
}

// addDistances works out how far the truck drove between each fill-up and
// the one before it, from the saved trips that started in between. A
// dismissed fill-up wasn't one, so the next fill-up counts from before it.
// The first fill-up has nothing before it to measure from.
func addDistances(fillUps []FillUpView, trips []uconnect.Trip) {
	var previous *FillUpView
	for index := range fillUps {
		fillUp := &fillUps[index]
		if fillUp.Dismissed {
			continue
		}
		if previous != nil {
			distance := 0.0
			for _, trip := range trips {
				if trip.Distance == nil || trip.StartedAt.Before(previous.At) || !trip.StartedAt.Before(fillUp.At) {
					continue
				}
				distance += trip.Distance.Value
			}
			fillUp.DistanceSincePrevious = &distance
		}
		previous = fillUp
	}
}

// detectFillUps finds the fill-ups in readings, oldest first: a rise of 15%
// of the tank or 10 litres between two reports, which the next report
// doesn't undo. Without a next report the rise counts as it is.
func detectFillUps(readings []store.FuelReading, tankLitres *float64) []spottedFillUp {
	spotted := []spottedFillUp{}
	for index := 1; index < len(readings); index++ {
		before, after := readings[index-1], readings[index]
		if !rose(before, after) || undone(readings, index) {
			continue
		}
		spotted = append(spotted, spottedBetween(before, after, tankLitres))
	}
	return spotted
}

// rose is whether the tank went up by a fill-up's worth between two
// readings, by percent where both have one, else by litres.
func rose(before, after store.FuelReading) bool {
	if rise := difference(before.Percent, after.Percent); rise != nil {
		return *rise >= fillUpRisePercent
	}
	if rise := difference(before.Litres, after.Litres); rise != nil {
		return *rise >= fillUpRiseLitres
	}
	return false
}

// undone is whether the reading after the rise is back down near where the
// tank was before it, with the truck barely moved, which makes the rise a
// blip. A next reading that can't be compared leaves the rise standing.
func undone(readings []store.FuelReading, index int) bool {
	if index+1 >= len(readings) {
		return false
	}
	before, after, next := readings[index-1], readings[index], readings[index+1]
	comparable := difference(before.Percent, next.Percent) != nil || difference(before.Litres, next.Litres) != nil
	return comparable && !rose(before, next) && barelyMoved(after, next)
}

// barelyMoved is whether the truck could hardly have burned a fill-up off
// between two readings: under 30 km on the odometer, or without odometers,
// within six hours.
func barelyMoved(from, to store.FuelReading) bool {
	if driven := difference(from.Odometer, to.Odometer); driven != nil {
		return *driven < blipDriving
	}
	return to.ReportedAt.Sub(from.ReportedAt) < blipWithin
}

func spottedBetween(before, after store.FuelReading, tankLitres *float64) spottedFillUp {
	fillUp := spottedFillUp{at: after.ReportedAt, odometer: after.Odometer,
		percentAdded: difference(before.Percent, after.Percent)}
	fillUp.litres = difference(before.Litres, after.Litres)
	if fillUp.litres == nil && fillUp.percentAdded != nil && tankLitres != nil {
		litres := *fillUp.percentAdded * *tankLitres / 100
		fillUp.litres, fillUp.litresEstimated = &litres, true
	}
	return fillUp
}

// difference is to minus from, or nil when either is missing.
func difference(from, to *float64) *float64 {
	if from == nil || to == nil {
		return nil
	}
	change := *to - *from
	return &change
}

// fillUpViews puts the spotted fill-ups and the kept ones together, oldest
// first. A kept one at a spotted one's time carries its price and whether
// it's hidden.
func fillUpViews(spotted []spottedFillUp, saved []store.FillUp) []FillUpView {
	keptAt := map[int64]store.FillUp{}
	for _, kept := range saved {
		keptAt[kept.At.Unix()] = kept
	}
	views := []FillUpView{}
	for _, found := range spotted {
		view := FillUpView{ID: found.at.Unix(), At: found.at, Litres: found.litres, LitresEstimated: found.litresEstimated,
			PercentAdded: found.percentAdded, Odometer: found.odometer}
		if kept, isKept := keptAt[view.ID]; isKept {
			view.PricePerLitre, view.TotalPaid, view.Dismissed = kept.PricePerLitre, kept.TotalPaid, kept.Dismissed
			delete(keptAt, view.ID)
		}
		views = append(views, priced(view))
	}
	for _, kept := range keptAt {
		views = append(views, priced(FillUpView{ID: kept.At.Unix(), At: kept.At, Manual: kept.Manual, Dismissed: kept.Dismissed,
			Litres: kept.Litres, Odometer: kept.Odometer, PricePerLitre: kept.PricePerLitre, TotalPaid: kept.TotalPaid}))
	}
	slices.SortFunc(views, func(a, b FillUpView) int { return a.At.Compare(b.At) })
	return views
}

// priced works out the cost, and the price per litre from the total when
// only the total was entered.
func priced(view FillUpView) FillUpView {
	switch {
	case view.TotalPaid != nil:
		view.Cost = view.TotalPaid
		if view.PricePerLitre == nil && view.Litres != nil && *view.Litres > 0 {
			price := *view.TotalPaid / *view.Litres
			view.PricePerLitre = &price
		}
	case view.PricePerLitre != nil && view.Litres != nil:
		cost := *view.PricePerLitre * *view.Litres
		view.Cost = &cost
	}
	return view
}

func newestFirst(views []FillUpView) []FillUpView {
	sorted := slices.Clone(views)
	slices.Reverse(sorted)
	return sorted
}

// fillUpToPrice is the newest spotted fill-up of the last two weeks that
// has no price yet and isn't hidden.
func fillUpToPrice(now time.Time, fillUps []FillUpView) *FillUpView {
	for _, fillUp := range newestFirst(fillUps) {
		if now.Sub(fillUp.At) > askPriceWithin {
			return nil
		}
		if !fillUp.Manual && !fillUp.Dismissed && fillUp.PricePerLitre == nil && fillUp.TotalPaid == nil {
			return &fillUp
		}
	}
	return nil
}

// costsOfTrips is each trip's fuel at the price per litre of the last
// priced fill-up before it set off; trips before the first priced fill-up
// use that one's price.
func costsOfTrips(trips []uconnect.Trip, fillUps []FillUpView) map[string]float64 {
	prices := []FillUpView{}
	for _, fillUp := range fillUps {
		if !fillUp.Dismissed && fillUp.PricePerLitre != nil {
			prices = append(prices, fillUp)
		}
	}
	costs := map[string]float64{}
	if len(prices) == 0 {
		return costs
	}
	for _, trip := range trips {
		if trip.FuelUsed != nil {
			costs[trip.ID] = trip.FuelUsed.Value * *priceBefore(prices, trip.StartedAt).PricePerLitre
		}
	}
	return costs
}

// priceBefore is the last priced fill-up at or before when, or the first
// when none is.
func priceBefore(prices []FillUpView, when time.Time) FillUpView {
	chosen := prices[0]
	for _, price := range prices {
		if price.At.After(when) {
			break
		}
		chosen = price
	}
	return chosen
}

// fuelMonths is the last twelve months, newest first. A month with no
// fill-ups or driving is left out, except this one.
func fuelMonths(now time.Time, fillUps []FillUpView, trips []uconnect.Trip, tripCosts map[string]float64,
	tags map[int]store.TripTag) []FuelMonth {
	months := []FuelMonth{}
	for back := range monthsShown {
		start := time.Date(now.Year(), now.Month()-time.Month(back), 1, 0, 0, 0, 0, now.Location())
		month := fuelMonth(start, fillUps, trips, tripCosts, tags)
		if back == 0 || month.FillUps > 0 || month.Distance > 0 {
			months = append(months, month)
		}
	}
	return months
}

func fuelMonth(start time.Time, fillUps []FillUpView, trips []uconnect.Trip, tripCosts map[string]float64,
	tags map[int]store.TripTag) FuelMonth {
	end := start.AddDate(0, 1, 0)
	month := FuelMonth{Month: start.Format("2006-01")}
	for _, fillUp := range fillUps {
		if !fillUp.Dismissed && happenedBetween(fillUp.At, start, end) {
			month.addFillUp(fillUp)
		}
	}
	for _, trip := range trips {
		if happenedBetween(trip.StartedAt, start, end) {
			cost, isPriced := tripCosts[trip.ID]
			month.addTrip(trip, cost, isPriced, mileageEntry(trip, tags).Purpose == PurposeWork)
		}
	}
	if month.PricedDistance >= leastPricedDistance {
		per100 := month.TripsCost / month.PricedDistance * 100
		month.CostPer100 = &per100
	}
	return month
}

func happenedBetween(moment, start, end time.Time) bool {
	return !moment.Before(start) && moment.Before(end)
}

func (month *FuelMonth) addFillUp(fillUp FillUpView) {
	month.FillUps++
	if fillUp.Litres != nil {
		month.Litres += *fillUp.Litres
	}
	if fillUp.PricePerLitre == nil && fillUp.TotalPaid == nil {
		month.Unpriced++
	}
	// A price without litres has no cost to add.
	if fillUp.Cost != nil {
		month.Spend += *fillUp.Cost
	}
}

func (month *FuelMonth) addTrip(trip uconnect.Trip, cost float64, isPriced, isWork bool) {
	if trip.Distance == nil {
		return
	}
	distance := trip.Distance.Value
	month.Distance += distance
	if isWork {
		month.WorkDistance += distance
	}
	if !isPriced {
		return
	}
	month.PricedDistance += distance
	month.TripsCost += cost
	if isWork {
		month.WorkCost += cost
	}
}

// nextFillUpForecast guesses the next fill-up from the newest reading, the
// last month's economy, the last two weeks' pace and the newest price. It
// needs all three of a tank size, an economy and a price, and some recent
// driving; without them there's nothing worth saying.
func nextFillUpForecast(now time.Time, fuel keptFuel, fillUps []FillUpView, trips []uconnect.Trip) *FillUpForecast {
	if fuel.settings.TankLitres == nil {
		return nil
	}
	tankLitres := *fuel.settings.TankLitres
	reading, found := latestReading(fuel.readings)
	if !found {
		return nil
	}
	litresLeft, known := litresLeftIn(reading, tankLitres)
	if !known {
		return nil
	}
	price := newestPrice(fillUps)
	if price == nil {
		return nil
	}
	economy, _ := economyBetween(trips, now.Add(-forecastEconomyWindow), now)
	if economy == nil || *economy <= 0 {
		return nil
	}
	pace := distancePerDay(trips, now.Add(-forecastPaceWindow), now)
	if pace == nil || *pace <= 0 {
		return nil
	}
	forecast := &FillUpForecast{LitresLeft: litresLeft, PricePerLitre: price}
	if litresLeft >= tankLitres*nearlyFullTank {
		forecast.FullTank = true
		return forecast
	}
	rangeKm := litresLeft / *economy * 100
	forecast.RangeKm = &rangeKm
	daysLeft := rangeKm / *pace
	forecast.DaysLeft = &daysLeft
	costToFill := (tankLitres - litresLeft) * *price
	forecast.CostToFill = &costToFill
	return forecast
}

// latestReading is the newest fuel reading, or false when there are none.
func latestReading(readings []store.FuelReading) (store.FuelReading, bool) {
	if len(readings) == 0 {
		return store.FuelReading{}, false
	}
	return readings[len(readings)-1], true
}

// litresLeftIn is how much fuel the reading says is left: its litres when
// it has them, else its percent of the tank.
func litresLeftIn(reading store.FuelReading, tankLitres float64) (float64, bool) {
	if reading.Litres != nil {
		return *reading.Litres, true
	}
	if reading.Percent != nil {
		return *reading.Percent * tankLitres / 100, true
	}
	return 0, false
}

// newestPrice is the price per litre of the newest priced fill-up that
// wasn't dismissed, or nil when there's none.
func newestPrice(fillUps []FillUpView) *float64 {
	for index := len(fillUps) - 1; index >= 0; index-- {
		fillUp := fillUps[index]
		if !fillUp.Dismissed && fillUp.PricePerLitre != nil {
			return fillUp.PricePerLitre
		}
	}
	return nil
}

// economyBetween is the fuel used per 100 km over the trips that started in
// [start, end) and gave both distance and fuel, with that distance, or nil
// when no trip did.
func economyBetween(trips []uconnect.Trip, start, end time.Time) (*float64, float64) {
	distance, fuel := 0.0, 0.0
	for _, trip := range trips {
		if !happenedBetween(trip.StartedAt, start, end) || trip.Distance == nil || trip.FuelUsed == nil {
			continue
		}
		distance += trip.Distance.Value
		fuel += trip.FuelUsed.Value
	}
	if distance <= 0 {
		return nil, 0
	}
	economy := fuelPer100(fuel, distance)
	return &economy, distance
}

// distancePerDay is the kilometres driven a day over the trips that started
// in [start, end), or nil when none were saved.
func distancePerDay(trips []uconnect.Trip, start, end time.Time) *float64 {
	distance := 0.0
	for _, trip := range trips {
		if happenedBetween(trip.StartedAt, start, end) && trip.Distance != nil {
			distance += trip.Distance.Value
		}
	}
	if distance <= 0 {
		return nil
	}
	pace := distance / forecastPaceDays
	return &pace
}

// fuelCheck compares the last 30 days' driving with the 30 days before it,
// and only speaks up when the economy is more than 15% worse. It needs at
// least 100 km of driving in each stretch. The reasons are the short trips,
// a drop in smoothness, and winter, when they apply.
func fuelCheck(now time.Time, trips []uconnect.Trip) *FuelCheck {
	currentStart := now.Add(-checkWindow)
	previousStart := now.Add(-2 * checkWindow)
	current, currentDistance := economyBetween(trips, currentStart, now)
	previous, previousDistance := economyBetween(trips, previousStart, currentStart)
	if current == nil || previous == nil || currentDistance < checkShortestRun || previousDistance < checkShortestRun {
		return nil
	}
	if *previous <= 0 || *current <= *previous*(1+checkWorseShare/100) {
		return nil
	}
	percentWorse := (*current/(*previous) - 1) * 100
	return &FuelCheck{PercentWorse: percentWorse, Reasons: checkReasons(now, trips, currentStart, previousStart)}
}

// checkReasons is the things that might explain a worse stretch, in the
// order the app shows them. It can be empty.
func checkReasons(now time.Time, trips []uconnect.Trip, currentStart, previousStart time.Time) []string {
	reasons := []string{}
	if shortTripShare(trips, currentStart, now) >= checkShortShare {
		reasons = append(reasons, "short_trips")
	}
	if smoothnessDrop(trips, currentStart, previousStart, now) >= checkSmoothDrop {
		reasons = append(reasons, "smoothness")
	}
	if winterMonth(now.Month()) {
		reasons = append(reasons, "winter")
	}
	return reasons
}

// shortTripShare is the share of the distance driven in [start, end) that
// was on trips under 5 km, as a percent. It is only asked about a stretch
// that had driving, so the total is above zero.
func shortTripShare(trips []uconnect.Trip, start, end time.Time) float64 {
	total, short := 0.0, 0.0
	for _, trip := range trips {
		if !happenedBetween(trip.StartedAt, start, end) || trip.Distance == nil {
			continue
		}
		total += trip.Distance.Value
		if trip.Distance.Value < checkShortTripKm {
			short += trip.Distance.Value
		}
	}
	return short / total * 100
}

// smoothnessDrop is how many points the average per-trip smoothness fell
// from the 30 days before to the last 30 days. It's zero unless both
// stretches have a scored drive.
func smoothnessDrop(trips []uconnect.Trip, currentStart, previousStart, now time.Time) float64 {
	current := averageSmoothness(trips, currentStart, now)
	previous := averageSmoothness(trips, previousStart, currentStart)
	if current == nil || previous == nil {
		return 0
	}
	return *previous - *current
}

// averageSmoothness is the mean of the per-trip smoothness scores for the
// trips in [start, end) that the trip report scored and that have a
// distance, or nil when there are none.
func averageSmoothness(trips []uconnect.Trip, start, end time.Time) *float64 {
	total, scored := 0.0, 0
	for _, trip := range trips {
		if !happenedBetween(trip.StartedAt, start, end) || trip.Driving == nil ||
			trip.Distance == nil || trip.Distance.Value <= 0 {
			continue
		}
		hardPer100 := float64(hardEventsOf(*trip.Driving)) / trip.Distance.Value * 100
		total += float64(smoothnessFor(hardPer100))
		scored++
	}
	if scored == 0 {
		return nil
	}
	average := total / float64(scored)
	return &average
}

// winterMonth is whether the month is one of November through February.
func winterMonth(month time.Month) bool {
	return month >= time.November || month <= time.February
}
