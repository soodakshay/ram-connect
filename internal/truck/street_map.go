package truck

import (
	"context"
	"errors"
	"sync"

	"ram-connect/internal/streetmap"
	"ram-connect/internal/uconnect"
)

// ErrNoLocation means the truck hasn't said where it is.
var ErrNoLocation = errors.New("the truck hasn't reported where it is")

// MapMaker draws street maps: around a place, and of a route.
// *streetmap.Maker is the real one.
type MapMaker interface {
	Picture(ctx context.Context, latitude, longitude float64) ([]byte, error)
	RoutePicture(ctx context.Context, route []streetmap.Point, width, height int) ([]byte, error)
}

type place struct {
	latitude, longitude float64
}

// lastSeen is where the truck last reported being, and the map drawn
// there. Places are kept per VIN, so another account never sees them.
type lastSeen struct {
	mutex sync.Mutex
	vin   string
	where *place

	mapMutex   sync.Mutex
	mapPlace   place
	mapPicture []byte
}

// Map returns a street map centred on where the truck last reported being.
// The place comes from the last overview, so the home screen asks Ram
// once, and the browser never says which place to draw.
func (t *Truck) Map(ctx context.Context) ([]byte, error) {
	where, err := t.whereTruckIs(ctx)
	if err != nil {
		return nil, err
	}
	return t.mapAround(ctx, where)
}

func (t *Truck) whereTruckIs(ctx context.Context) (place, error) {
	access, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return place{}, err
	}
	if where, known := t.rememberedPlace(vehicle.VIN); known {
		return where, nil
	}
	status, err := t.ramAPI.Status(ctx, access, vehicle.VIN)
	if err != nil {
		return place{}, err
	}
	t.rememberPlace(vehicle.VIN, status.Location)
	if status.Location == nil {
		return place{}, ErrNoLocation
	}
	return placeOf(*status.Location), nil
}

func (t *Truck) rememberPlace(vin string, location *uconnect.Location) {
	t.lastSeen.mutex.Lock()
	defer t.lastSeen.mutex.Unlock()
	t.lastSeen.vin = vin
	t.lastSeen.where = nil
	if location != nil {
		where := placeOf(*location)
		t.lastSeen.where = &where
	}
}

func (t *Truck) rememberedPlace(vin string) (place, bool) {
	t.lastSeen.mutex.Lock()
	defer t.lastSeen.mutex.Unlock()
	if t.lastSeen.vin != vin || t.lastSeen.where == nil {
		return place{}, false
	}
	return *t.lastSeen.where, true
}

// mapAround draws the map once per place; the truck is parked most of the
// time, so the home screen usually gets the same picture.
func (t *Truck) mapAround(ctx context.Context, where place) ([]byte, error) {
	t.lastSeen.mapMutex.Lock()
	defer t.lastSeen.mapMutex.Unlock()
	if t.lastSeen.mapPicture != nil && t.lastSeen.mapPlace == where {
		return t.lastSeen.mapPicture, nil
	}
	picture, err := t.mapMaker.Picture(ctx, where.latitude, where.longitude)
	if err != nil {
		return nil, err
	}
	t.lastSeen.mapPlace, t.lastSeen.mapPicture = where, picture
	return picture, nil
}

func placeOf(location uconnect.Location) place {
	return place{latitude: location.Latitude, longitude: location.Longitude}
}
