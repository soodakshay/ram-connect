package server

import "net/http"

// extras answers the home screen's extras: open recalls, the theft alarm
// and stolen vehicle tracking. A part Ram left out is just missing from
// the answer; the log says why, once per time Ram was asked.
func (a truckAPI) extras(writer http.ResponseWriter, request *http.Request) {
	extras, err := a.ramTruck.Extras(request.Context())
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	for _, part := range extras.LeftOut {
		a.logger.Info("Ram left a part out of the truck's extras", "part", part.Part, "error", part.Err)
	}
	writeJSON(writer, http.StatusOK, extras)
}
