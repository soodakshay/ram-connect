package server

import (
	"net/http"
	"strconv"

	"ram-connect/internal/truck"
)

// battery serves the battery's readings over the last ?days= (7, 30, 90 or
// 180; 30 when it doesn't say) and how it's doing, with days cut in the
// app's ?zone=. They're saved as the status is read, so this never asks Ram
// for more.
func (a truckAPI) battery(writer http.ResponseWriter, request *http.Request) {
	zone, err := zoneFrom(request)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "bad_zone")
		return
	}
	days, known := batteryDaysFrom(request)
	if !known {
		writeError(writer, http.StatusBadRequest, "bad_battery_range")
		return
	}
	report, err := a.ramTruck.Battery(request.Context(), truck.BatteryView{Days: days, Zone: zone})
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusOK, report)
}

// batteryDaysFrom reads ?days=, which is 0 (the truck's default) when it's
// left out.
func batteryDaysFrom(request *http.Request) (int, bool) {
	text := request.URL.Query().Get("days")
	if text == "" {
		return 0, true
	}
	days, err := strconv.Atoi(text)
	return days, err == nil && truck.BatteryRangeOffered(days)
}
