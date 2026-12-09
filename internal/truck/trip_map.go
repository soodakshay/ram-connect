package truck

import (
	"context"
	"errors"
	"fmt"
	"image"

	"ram-remote/internal/streetmap"
	"ram-remote/internal/uconnect"
)

var (
	// ErrNoRoute means Ram sent the trip without a route to draw.
	ErrNoRoute = errors.New("the trip has no route")

	// ErrUnknownMapSize means the map size isn't one the app uses.
	ErrUnknownMapSize = errors.New("unknown trip map size")
)

// TripMapSize is which picture of a trip's route to draw.
type TripMapSize string

const (
	TripMapFull      TripMapSize = "full"
	TripMapThumbnail TripMapSize = "thumbnail"
)

// The full map fills the trip screen; the thumbnail sits in a trip's tile.
// Both are about twice the size they show at, for sharp phone screens.
var tripMapDimensions = map[TripMapSize]image.Point{
	TripMapFull: {X: 720, Y: 420},
	// The trip tile's banner is 2.2:1 and about 330 points wide on a phone,
	// so this stays sharp on a 2x screen.
	TripMapThumbnail: {X: 660, Y: 300},
}

// TripMap draws the trip's route on a street map. The trip comes from the
// store when it's saved there, else from Ram.
func (t *Truck) TripMap(ctx context.Context, tripNumber int, size TripMapSize) ([]byte, error) {
	dimensions, known := tripMapDimensions[size]
	if !known {
		return nil, fmt.Errorf("%w: %q", ErrUnknownMapSize, size)
	}
	access, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return nil, err
	}
	outcome := t.tripNumbered(ctx, access, vehicle.VIN, tripNumber)
	if err := errors.Join(outcome.storeErr, outcome.ramErr); err != nil {
		return nil, err
	}
	if len(outcome.trip.Route) == 0 {
		return nil, ErrNoRoute
	}
	return t.mapMaker.RoutePicture(ctx, mapPoints(outcome.trip.Route), dimensions.X, dimensions.Y)
}

func mapPoints(route []uconnect.RoutePoint) []streetmap.Point {
	points := make([]streetmap.Point, len(route))
	for index, point := range route {
		points[index] = streetmap.Point{Latitude: point.Latitude, Longitude: point.Longitude}
	}
	return points
}
