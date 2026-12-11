package truck

import (
	"context"
	"math"
	"time"

	"ram-connect/internal/uconnect"
)

// smoothnessShortestWeek is the least rated driving a week needs before it
// gets a smoothness score; a couple of hard brakes on one short errand
// would otherwise sink it.
const smoothnessShortestWeek = 10.0

// smoothnessPerHardEvent is how many points each hard brake, launch or
// corner per 100 km takes off a perfect 100.
const smoothnessPerHardEvent = 10.0

// Insights is how this week's driving went next to last week's, from the
// trip report's own scoring of each saved drive. It holds no places.
type Insights struct {
	DistanceUnit string       `json:"distanceUnit"`
	ThisWeek     WeekInsights `json:"thisWeek"`
	LastWeek     WeekInsights `json:"lastWeek"`
}

// WeekInsights sums up one week, from Start (a Monday).
//
// Drives counts every saved drive; Scored the ones the trip report scored
// (drives saved before Dec 8 weren't kept with their scoring). Distance and
// the hard counts are over the scored drives. HardPer100 and Smoothness
// leave out drives under 2 km, like the economy does, and Smoothness is
// 100 less 10 points per hard event per 100 km, only once the week has 10
// km of those. IdlePercent and NightPercent are shares of driving time.
type WeekInsights struct {
	Start            time.Time `json:"start"`
	Drives           int       `json:"drives"`
	Scored           int       `json:"scored"`
	Distance         float64   `json:"distance"`
	HardBraking      int       `json:"hardBraking"`
	HardAcceleration int       `json:"hardAcceleration"`
	HardCornering    int       `json:"hardCornering"`
	HardPer100       *float64  `json:"hardPer100,omitempty"`
	Smoothness       *int      `json:"smoothness,omitempty"`
	IdlePercent      *float64  `json:"idlePercent,omitempty"`
	NightPercent     *float64  `json:"nightPercent,omitempty"`
}

// Insights works out this week's and last week's driving as of now, cut
// in now's time zone. It reads only saved trips and asks Ram nothing.
func (t *Truck) Insights(ctx context.Context, now time.Time) (Insights, error) {
	_, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return Insights{}, err
	}
	thisWeek := startOfWeek(now)
	lastWeek := thisWeek.AddDate(0, 0, -7)
	trips, err := t.tripStore.SavedTripsSince(ctx, vehicle.VIN, lastWeek)
	if err != nil {
		return Insights{}, err
	}
	return Insights{
		DistanceUnit: unitOf(trips, distanceOf, "km"),
		ThisWeek:     weekInsights(trips, thisWeek, time.Time{}),
		LastWeek:     weekInsights(trips, lastWeek, thisWeek),
	}, nil
}

// weekInsights sums up the drives that started from start until end, or
// with no end when end is zero.
func weekInsights(trips []uconnect.Trip, start, end time.Time) WeekInsights {
	var sum drivingTally
	for _, trip := range trips {
		startedInside := !trip.StartedAt.Before(start) && (end.IsZero() || trip.StartedAt.Before(end))
		if startedInside {
			sum.add(trip)
		}
	}
	week := sum.week()
	week.Start = start
	return week
}

// drivingTally keeps running sums of the scored drives. Time shares are
// weighted by each drive's length, and only over drives that gave them.
type drivingTally struct {
	drives           int
	scored           int
	distance         float64
	hardBraking      int
	hardAcceleration int
	hardCornering    int
	ratedDistance    float64
	ratedHardEvents  int
	idleSeconds      float64
	idleOutOf        float64
	nightSeconds     float64
	nightOutOf       float64
}

func (t *drivingTally) add(trip uconnect.Trip) {
	t.drives++
	if trip.Driving == nil {
		return
	}
	t.scored++
	distance := valueOf(trip.Distance)
	hardEvents := hardEventsOf(*trip.Driving)
	t.distance += distance
	t.hardBraking += countOf(trip.Driving.HardBraking)
	t.hardAcceleration += countOf(trip.Driving.HardAcceleration)
	t.hardCornering += countOf(trip.Driving.HardCornering)
	if distance >= economyShortestDrive {
		t.ratedDistance += distance
		t.ratedHardEvents += hardEvents
	}
	t.addTimeShares(trip)
}

// addTimeShares counts a drive's idling and night driving, each only when
// the report gave it.
func (t *drivingTally) addTimeShares(trip uconnect.Trip) {
	seconds := trip.EndedAt.Sub(trip.StartedAt).Seconds()
	if seconds <= 0 {
		return
	}
	if idle := trip.Driving.IdleSeconds; idle != nil {
		t.idleSeconds += min(*idle, seconds)
		t.idleOutOf += seconds
	}
	if night := trip.Driving.NightPercent; night != nil {
		t.nightSeconds += seconds * *night / 100
		t.nightOutOf += seconds
	}
}

func (t drivingTally) week() WeekInsights {
	week := WeekInsights{
		Drives:           t.drives,
		Scored:           t.scored,
		Distance:         t.distance,
		HardBraking:      t.hardBraking,
		HardAcceleration: t.hardAcceleration,
		HardCornering:    t.hardCornering,
		IdlePercent:      shareOf(t.idleSeconds, t.idleOutOf),
		NightPercent:     shareOf(t.nightSeconds, t.nightOutOf),
	}
	if t.ratedDistance > 0 {
		hardPer100 := float64(t.ratedHardEvents) / t.ratedDistance * 100
		week.HardPer100 = &hardPer100
		if t.ratedDistance >= smoothnessShortestWeek {
			score := smoothnessFor(hardPer100)
			week.Smoothness = &score
		}
	}
	return week
}

// smoothnessFor turns hard events per 100 km into a score out of 100.
func smoothnessFor(hardPer100 float64) int {
	return int(math.Max(0, math.Round(100-smoothnessPerHardEvent*hardPer100)))
}

func hardEventsOf(driving uconnect.TripDriving) int {
	return countOf(driving.HardBraking) + countOf(driving.HardAcceleration) + countOf(driving.HardCornering)
}

func countOf(count *int) int {
	if count == nil {
		return 0
	}
	return *count
}

// shareOf is part as a percent of whole, or nil when there's no whole.
func shareOf(part, whole float64) *float64 {
	if whole <= 0 {
		return nil
	}
	share := part / whole * 100
	return &share
}
