package server

import "net/http"

// battery serves the battery's last month of readings and how it's doing.
// They're saved as the status is read, so this never asks Ram for more.
func (a truckAPI) battery(writer http.ResponseWriter, request *http.Request) {
	report, err := a.ramTruck.Battery(request.Context())
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusOK, report)
}
