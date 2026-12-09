package uconnect

import (
	"encoding/json"
	"strings"
)

// TripPlace is where a trip started or ended. the owner asked for trips to
// show their addresses and route (Dec 8), so places are kept now.
type TripPlace struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Name      string  `json:"name,omitempty"`
	Address   string  `json:"address,omitempty"`
}

// RoutePoint is one point along a trip's route.
type RoutePoint struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

// Ram sends hundreds of points for a short drive (523 for 9 minutes);
// this many still draws a smooth line on a phone-sized map.
const maxRoutePoints = 400

// placeData is a trip's startLocation or endLocation. Anything that isn't
// the expected shape reads as missing rather than failing the trip.
type placeData struct {
	Latitude     optionalNumber `json:"latitude"`
	Longitude    optionalNumber `json:"longitude"`
	LocationName flexibleText   `json:"locationName"`
	Address      addressData    `json:"address"`
}

func (p *placeData) UnmarshalJSON(data []byte) error {
	type plainPlace placeData
	var decoded plainPlace
	_ = json.Unmarshal(data, &decoded)
	*p = placeData(decoded)
	return nil
}

type addressData struct {
	FreeformAddress flexibleText `json:"freeformAddress"`
	Municipality    flexibleText `json:"municipality"`
	StreetName      flexibleText `json:"streetName"`
	StreetNumber    flexibleText `json:"streetNumber"`
}

func (a *addressData) UnmarshalJSON(data []byte) error {
	type plainAddress addressData
	var decoded plainAddress
	_ = json.Unmarshal(data, &decoded)
	*a = addressData(decoded)
	return nil
}

type routePointData struct {
	Latitude  optionalNumber `json:"latitude"`
	Longitude optionalNumber `json:"longitude"`
}

// routeData is a trip's fullLocation. Points that aren't objects are
// skipped; a route that isn't a list reads as no route.
type routeData []routePointData

func (r *routeData) UnmarshalJSON(data []byte) error {
	var points []routePointData
	_ = json.Unmarshal(data, &points)
	*r = points
	return nil
}

// tripPlace needs both coordinates; a name or address alone can't be put
// on a map.
func tripPlace(data placeData) *TripPlace {
	if !data.Latitude.present || !data.Longitude.present {
		return nil
	}
	return &TripPlace{
		Latitude:  data.Latitude.value,
		Longitude: data.Longitude.value,
		Name:      strings.TrimSpace(string(data.LocationName)),
		Address:   shortAddress(data.Address),
	}
}

// shortAddress is "12 Fake St, Faketown" when Ram gives the street, else
// its own one-line address, else just the town.
func shortAddress(address addressData) string {
	street := joinPresent(" ", string(address.StreetNumber), string(address.StreetName))
	if street != "" {
		return joinPresent(", ", street, string(address.Municipality))
	}
	if freeform := strings.TrimSpace(string(address.FreeformAddress)); freeform != "" {
		return freeform
	}
	return strings.TrimSpace(string(address.Municipality))
}

func joinPresent(separator string, parts ...string) string {
	present := []string{}
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			present = append(present, trimmed)
		}
	}
	return strings.Join(present, separator)
}

// tripRoute keeps the points that have both coordinates, thinned out.
func tripRoute(points routeData) []RoutePoint {
	var route []RoutePoint
	for _, point := range points {
		if point.Latitude.present && point.Longitude.present {
			route = append(route, RoutePoint{Latitude: point.Latitude.value, Longitude: point.Longitude.value})
		}
	}
	return thinnedRoute(route, maxRoutePoints)
}

// thinnedRoute keeps at most limit points, spread evenly along the route,
// always with its first and last.
func thinnedRoute(route []RoutePoint, limit int) []RoutePoint {
	if len(route) <= limit {
		return route
	}
	last := len(route) - 1
	kept := make([]RoutePoint, 0, limit)
	for index := range limit {
		kept = append(kept, route[index*last/(limit-1)])
	}
	return kept
}
