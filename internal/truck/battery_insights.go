package truck

import (
	"math"
	"sort"
	"time"

	"ram-connect/internal/store"
)

// A rise this big between two readings is a drive or a charger, not the
// sensor's whole-percent wobble.
const rechargeAtLeast = 5.0

// A drain rate is only worked out between readings this far apart: closer
// and a one-percent step looks like a cliff; further and a drive may hide
// in between.
const (
	minDrainGap = 6 * time.Hour
	maxDrainGap = 72 * time.Hour
	minDrains   = 2
)

// Resting voltage bands for a 12-volt lead-acid battery. Above
// chargingVoltsFrom the alternator (or a charger) is holding it up, so the
// reading says nothing about how charged it is.
const (
	chargingVoltsFrom = 13.2
	fullVoltsFrom     = 12.6
	goodVoltsFrom     = 12.4
)

// BatteryMark is one reading's charge, for the highest and lowest.
type BatteryMark struct {
	ReportedAt time.Time `json:"reportedAt"`
	Charge     float64   `json:"charge"`
}

// BatteryRecharge is a rise in charge between two readings.
type BatteryRecharge struct {
	ReportedAt time.Time `json:"reportedAt"`
	From       float64   `json:"from"`
	To         float64   `json:"to"`
}

// BatteryVolts is the newest voltage and the band it's in: charging, full,
// good, fair or low.
type BatteryVolts struct {
	ReportedAt time.Time `json:"reportedAt"`
	Volts      float64   `json:"volts"`
	State      string    `json:"state"`
}

// BatteryInsights sum up the readings in the stretch the app shows. Anything
// there's too little to go on for is left out.
type BatteryInsights struct {
	Lowest            *BatteryMark     `json:"lowest,omitempty"`
	Highest           *BatteryMark     `json:"highest,omitempty"`
	AverageCharge     *float64         `json:"averageCharge,omitempty"`
	DaysRecorded      int              `json:"daysRecorded"`
	DaysBelowLow      int              `json:"daysBelowLow"`
	ParkedDrainPerDay *float64         `json:"parkedDrainPerDay,omitempty"`
	Recharges         int              `json:"recharges"`
	LastRecharge      *BatteryRecharge `json:"lastRecharge,omitempty"`
	DaysToLow         *int             `json:"daysToLow,omitempty"`
	Volts             *BatteryVolts    `json:"volts,omitempty"`
}

// batteryInsights sums up readings, oldest first, with days cut in zone.
// chargePerDay is the month's trend, for when it reaches low.
func batteryInsights(readings []store.BatteryReading, chargePerDay *float64, zone *time.Location) *BatteryInsights {
	if len(readings) == 0 {
		return nil
	}
	charged := chargedReadings(readings)
	insights := &BatteryInsights{Volts: newestVolts(readings)}
	if len(charged) == 0 {
		return insights
	}
	insights.Lowest, insights.Highest = chargeExtremes(charged)
	average := roundToTenth(meanCharge(charged))
	insights.AverageCharge = &average
	insights.DaysRecorded, insights.DaysBelowLow = daysBelowLow(charged, zone)
	insights.ParkedDrainPerDay = parkedDrainPerDay(charged)
	insights.Recharges, insights.LastRecharge = recharges(charged)
	insights.DaysToLow = daysToLow(*charged[len(charged)-1].Charge, chargePerDay)
	return insights
}

func chargedReadings(readings []store.BatteryReading) []store.BatteryReading {
	var charged []store.BatteryReading
	for _, reading := range readings {
		if reading.Charge != nil {
			charged = append(charged, reading)
		}
	}
	return charged
}

// chargeExtremes are the lowest and highest charges; on a tie, the newest.
func chargeExtremes(charged []store.BatteryReading) (lowest, highest *BatteryMark) {
	lowest = &BatteryMark{ReportedAt: charged[0].ReportedAt, Charge: *charged[0].Charge}
	highest = &BatteryMark{ReportedAt: charged[0].ReportedAt, Charge: *charged[0].Charge}
	for _, reading := range charged[1:] {
		if *reading.Charge <= lowest.Charge {
			lowest = &BatteryMark{ReportedAt: reading.ReportedAt, Charge: *reading.Charge}
		}
		if *reading.Charge >= highest.Charge {
			highest = &BatteryMark{ReportedAt: reading.ReportedAt, Charge: *reading.Charge}
		}
	}
	return lowest, highest
}

func meanCharge(charged []store.BatteryReading) float64 {
	var sum float64
	for _, reading := range charged {
		sum += *reading.Charge
	}
	return sum / float64(len(charged))
}

// daysBelowLow counts the days with a reading, and those where any reading
// was under the low line.
func daysBelowLow(charged []store.BatteryReading, zone *time.Location) (recorded, belowLow int) {
	lowOnDay := map[string]bool{}
	for _, reading := range charged {
		day := reading.ReportedAt.In(zone).Format(time.DateOnly)
		lowOnDay[day] = lowOnDay[day] || *reading.Charge < lowChargeBelow
	}
	for _, low := range lowOnDay {
		if low {
			belowLow++
		}
	}
	return len(lowOnDay), belowLow
}

// parkedDrainPerDay is the median charge lost a day between neighbouring
// readings that didn't rise, so a drive in between doesn't count.
func parkedDrainPerDay(charged []store.BatteryReading) *float64 {
	var drains []float64
	for index := 1; index < len(charged); index++ {
		before, after := charged[index-1], charged[index]
		gap := after.ReportedAt.Sub(before.ReportedAt)
		if gap < minDrainGap || gap > maxDrainGap || *after.Charge > *before.Charge {
			continue
		}
		drains = append(drains, (*before.Charge-*after.Charge)/daysBetween(before.ReportedAt, after.ReportedAt))
	}
	if len(drains) < minDrains {
		return nil
	}
	drain := roundToTenth(median(drains))
	return &drain
}

func median(values []float64) float64 {
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	middle := len(sorted) / 2
	if len(sorted)%2 == 0 {
		return (sorted[middle-1] + sorted[middle]) / 2
	}
	return sorted[middle]
}

// recharges counts the rises of at least rechargeAtLeast between
// neighbouring readings, and gives the newest.
func recharges(charged []store.BatteryReading) (int, *BatteryRecharge) {
	count := 0
	var last *BatteryRecharge
	for index := 1; index < len(charged); index++ {
		before, after := *charged[index-1].Charge, *charged[index].Charge
		if after-before >= rechargeAtLeast {
			count++
			last = &BatteryRecharge{ReportedAt: charged[index].ReportedAt, From: before, To: after}
		}
	}
	return count, last
}

// daysToLow is how many days until the charge reaches low at the month's
// pace, when it's falling. Falling is at least 1% a day, so it's never more
// than about a month.
func daysToLow(latestCharge float64, chargePerDay *float64) *int {
	falling := chargePerDay != nil && *chargePerDay <= -steadyWithinPerDay
	if !falling || latestCharge < lowChargeBelow {
		return nil
	}
	days := int(math.Ceil((latestCharge - lowChargeBelow) / -*chargePerDay))
	return &days
}

func newestVolts(readings []store.BatteryReading) *BatteryVolts {
	for index := len(readings) - 1; index >= 0; index-- {
		if volts := readings[index].Volts; volts != nil {
			return &BatteryVolts{ReportedAt: readings[index].ReportedAt, Volts: *volts, State: voltsState(*volts)}
		}
	}
	return nil
}

func voltsState(volts float64) string {
	switch {
	case volts >= chargingVoltsFrom:
		return "charging"
	case volts >= fullVoltsFrom:
		return "full"
	case volts >= goodVoltsFrom:
		return "good"
	case volts >= lowVoltsBelow:
		return "fair"
	default:
		return "low"
	}
}

func roundToTenth(value float64) float64 {
	return math.Round(value*10) / 10
}
