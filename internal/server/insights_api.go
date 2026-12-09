package server

import (
	"net/http"
	"time"
)

// insights answers how this week's driving went next to last week's, from
// the saved trips, with weeks cut in the app's time zone like the stats.
func (a truckAPI) insights(writer http.ResponseWriter, request *http.Request) {
	zone, err := zoneFrom(request)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "bad_zone")
		return
	}
	insights, err := a.ramTruck.Insights(request.Context(), time.Now().In(zone))
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusOK, insights)
}
