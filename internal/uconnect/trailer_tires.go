package uconnect

import "slices"

// trailerTiresFrom lists the tires Ram reports beyond the truck's own four.
// The truck has trailer tire monitoring (TRAILERTP), and on Dec 8, with no
// trailer hooked up, Ram listed exactly FL, FR, RL and RR, so anything else
// is taken to be the trailer's. Their position is Ram's own code, since we
// haven't seen what it calls them yet.
func trailerTiresFrom(info vehicleInfoAnswer) []Tire {
	var trailerTires []Tire
	for _, tyre := range info.VehicleInfo.TyrePressure {
		if isTruckTire(tyre.Type) || tyre.Type == "" {
			continue
		}
		trailerTires = append(trailerTires, Tire{
			Position: tyre.Type,
			Pressure: tyre.Pressure.measurement(),
			Warning:  tyre.Warning.value,
			Status:   tyre.Status,
		})
	}
	return trailerTires
}

func isTruckTire(apiType string) bool {
	return slices.ContainsFunc(tirePositions, func(wheel struct{ apiType, position string }) bool {
		return wheel.apiType == apiType
	})
}
