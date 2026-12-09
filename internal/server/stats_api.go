package server

import (
	"net/http"
	"time"
	// The image is distroless, without the system's zone files, so the zone
	// names the app sends are looked up in a copy built into the binary.
	_ "time/tzdata"
)

// stats answers the driving stats from the saved trips. Weeks and months
// are cut in the app's time zone (?zone=America/New_York), so they match the
// days it shows trips under, or the server's own when it doesn't say.
func (a truckAPI) stats(writer http.ResponseWriter, request *http.Request) {
	zone, err := zoneFrom(request)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "bad_zone")
		return
	}
	stats, err := a.ramTruck.Stats(request.Context(), time.Now().In(zone))
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusOK, stats)
}

func zoneFrom(request *http.Request) (*time.Location, error) {
	name := request.URL.Query().Get("zone")
	if name == "" {
		return time.Local, nil
	}
	return time.LoadLocation(name)
}
