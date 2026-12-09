package uconnect

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// ErrNoTrip means Ram has no finished trip on record for the truck.
var ErrNoTrip = errors.New("no trip on record")

// Trip is one finished drive from Ram's trip report: when, how far, where
// it started and ended, and the route between. The route is for drawing
// maps on the server; the server leaves it out of what it sends the app.
type Trip struct {
	ID           string       `json:"id"`
	StartedAt    time.Time    `json:"startedAt"`
	EndedAt      time.Time    `json:"endedAt"`
	Distance     *Measurement `json:"distance,omitempty"`
	AverageSpeed *Measurement `json:"averageSpeed,omitempty"`
	TopSpeed     *Measurement `json:"topSpeed,omitempty"`
	FuelUsed     *Measurement `json:"fuelUsed,omitempty"`
	Start        *TripPlace   `json:"start,omitempty"`
	End          *TripPlace   `json:"end,omitempty"`
	Route        []RoutePoint `json:"route,omitempty"`
	Driving      *TripDriving `json:"driving,omitempty"`
	// BusinessByRam is the trip report's own work flag, nil when it didn't
	// say. the owner's own tag (truck/mileage.go) wins over it.
	BusinessByRam *bool `json:"businessByRam,omitempty"`
}

// The trip report gives no units. Distance and speed are in km and km/h
// (average speed times the duration is the distance it reported), and fuel
// in litres (next to the km per unit it gave).
const (
	tripDistanceUnit = "km"
	tripSpeedUnit    = "km/h"
	tripFuelUnit     = "L"
)

// The last trip comes wrapped as an event; a trip by ID comes as a list of
// one.
type lastTripAnswer struct {
	Data tripData `json:"Data"`
}

type tripByIDAnswer struct {
	Trips []tripData `json:"trips"`
}

type tripData struct {
	TripID               flexibleText   `json:"tripId"`
	StartTime            optionalNumber `json:"startTime"`
	EndTime              optionalNumber `json:"endTime"`
	Distance             optionalNumber `json:"distance"`
	AverageSpeed         optionalNumber `json:"averageSpeed"`
	TopSpeed             optionalNumber `json:"topSpeed"`
	TotalFuelConsumption optionalNumber `json:"totalFuelConsumption"`
	StartLocation        placeData      `json:"startLocation"`
	EndLocation          placeData      `json:"endLocation"`
	FullLocation         routeData      `json:"fullLocation"`
	IsBusinessTrip       optionalBool   `json:"isBusinessTrip"`
	drivingData
}

// LastTrip reads the truck's most recent finished trip.
func (api *VehicleAPI) LastTrip(ctx context.Context, access Access, vin string) (Trip, error) {
	var answer lastTripAnswer
	err := api.get(ctx, access, vehiclePath("v2", access.UID, vin, "tripreport/trips/last/"), nil, &answer)
	if hasStatus(err, http.StatusNotFound) {
		return Trip{}, ErrNoTrip
	}
	if err != nil {
		return Trip{}, fmt.Errorf("reading the last trip: %w", err)
	}
	return tripFrom(answer.Data)
}

// Trip reads one finished trip by its number. Ram numbers a truck's trips
// one after another (IDs "198", "199", "200"). Taking a number keeps
// anything but digits out of the path.
func (api *VehicleAPI) Trip(ctx context.Context, access Access, vin string, tripNumber int) (Trip, error) {
	var answer tripByIDAnswer
	path := vehiclePath("v2", access.UID, vin, "tripreport/trips/"+strconv.Itoa(tripNumber)+"/")
	err := api.get(ctx, access, path, nil, &answer)
	if hasStatus(err, http.StatusNotFound) {
		return Trip{}, ErrNoTrip
	}
	if err != nil {
		return Trip{}, fmt.Errorf("reading a trip: %w", err)
	}
	if len(answer.Trips) == 0 {
		return Trip{}, ErrNoTrip
	}
	return tripFrom(answer.Trips[0])
}

// tripFrom needs a trip's ID and both its times; without them there's
// nothing to show.
func tripFrom(data tripData) (Trip, error) {
	startedAt := timeFromMillis(data.StartTime)
	endedAt := timeFromMillis(data.EndTime)
	if data.TripID == "" || startedAt == nil || endedAt == nil {
		return Trip{}, ErrNoTrip
	}
	return Trip{
		ID:            string(data.TripID),
		StartedAt:     *startedAt,
		EndedAt:       *endedAt,
		Distance:      tripMeasurement(data.Distance, tripDistanceUnit),
		AverageSpeed:  tripMeasurement(data.AverageSpeed, tripSpeedUnit),
		TopSpeed:      tripMeasurement(data.TopSpeed, tripSpeedUnit),
		FuelUsed:      tripMeasurement(data.TotalFuelConsumption, tripFuelUnit),
		Start:         tripPlace(data.StartLocation),
		End:           tripPlace(data.EndLocation),
		Route:         tripRoute(data.FullLocation),
		Driving:       tripDriving(data.drivingData),
		BusinessByRam: data.IsBusinessTrip.pointer(),
	}, nil
}

// tripMeasurement treats a negative number as missing: the trip report
// says -1 for figures it doesn't have.
func tripMeasurement(number optionalNumber, unit string) *Measurement {
	if !number.present || number.value < 0 {
		return nil
	}
	return &Measurement{Value: number.value, Unit: unit}
}
