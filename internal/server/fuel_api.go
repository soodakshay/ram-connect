package server

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"ram-connect/internal/store"
	"ram-connect/internal/truck"
)

// A fill-up or the fuel settings are a few numbers; anything much bigger
// isn't one.
const maxFuelBodyBytes = 1 << 10

// fillUpIDPattern is a fill-up's ID: its time in Unix seconds, digits only.
var fillUpIDPattern = regexp.MustCompile(`^[0-9]{1,12}$`)

// fuel answers the last year's fill-ups and what fuel cost by month, cut
// in the app's time zone. It's worked out from saved readings, trips and
// prices, so it never asks Ram.
func (a truckAPI) fuel(writer http.ResponseWriter, request *http.Request) {
	zone, err := zoneFrom(request)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "bad_zone")
		return
	}
	report, err := a.ramTruck.Fuel(request.Context(), time.Now().In(zone))
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusOK, report)
}

// setFillUp changes what a fill-up cost, or hides it.
func (a truckAPI) setFillUp(writer http.ResponseWriter, request *http.Request) {
	var change truck.FillUpChange
	if !readFuelBody(writer, request, &change, "bad_fill_up") {
		return
	}
	id, valid := fillUpIDFrom(request.PathValue("id"))
	if !valid {
		writeError(writer, http.StatusBadRequest, "bad_fill_up")
		return
	}
	err := a.ramTruck.SetFillUp(request.Context(), id, change)
	if err != nil {
		writeFuelError(writer, a.logger, err)
		return
	}
	writer.WriteHeader(http.StatusNoContent)
}

// addFillUp keeps a fill-up the owner adds himself.
func (a truckAPI) addFillUp(writer http.ResponseWriter, request *http.Request) {
	var added truck.NewFillUp
	if !readFuelBody(writer, request, &added, "bad_fill_up") {
		return
	}
	if err := a.ramTruck.AddFillUp(request.Context(), added); err != nil {
		writeFuelError(writer, a.logger, err)
		return
	}
	writer.WriteHeader(http.StatusNoContent)
}

// saveFuelSettings keeps the tank size and currency.
func (a truckAPI) saveFuelSettings(writer http.ResponseWriter, request *http.Request) {
	var asked store.FuelSettings
	if !readFuelBody(writer, request, &asked, "bad_fuel_settings") {
		return
	}
	settings, err := a.ramTruck.SetFuelSettings(request.Context(), asked)
	if err != nil {
		writeFuelError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusOK, settings)
}

// readFuelBody decodes a JSON body into into, answering for it when it
// can't: JSON is required so other sites can't change fuel.
func readFuelBody(writer http.ResponseWriter, request *http.Request, into any, badCode string) bool {
	if !isJSON(request) {
		writeError(writer, http.StatusUnsupportedMediaType, "json_required")
		return false
	}
	body := http.MaxBytesReader(writer, request.Body, maxFuelBodyBytes)
	if err := json.NewDecoder(body).Decode(into); err != nil {
		writeError(writer, http.StatusBadRequest, badCode)
		return false
	}
	return true
}

func fillUpIDFrom(text string) (int64, bool) {
	if !fillUpIDPattern.MatchString(text) {
		return 0, false
	}
	id, err := strconv.ParseInt(text, 10, 64)
	return id, err == nil
}

func writeFuelError(writer http.ResponseWriter, logger *slog.Logger, err error) {
	switch {
	case errors.Is(err, truck.ErrBadFillUp):
		writeError(writer, http.StatusBadRequest, "bad_fill_up")
	case errors.Is(err, truck.ErrNoFillUp):
		writeError(writer, http.StatusNotFound, "no_fill_up")
	case errors.Is(err, truck.ErrBadFuelSettings):
		writeError(writer, http.StatusBadRequest, "bad_fuel_settings")
	case errors.Is(err, truck.ErrFuelNotKept):
		writeError(writer, http.StatusServiceUnavailable, "storage_unavailable")
	default:
		writeRamError(writer, logger, err)
	}
}
