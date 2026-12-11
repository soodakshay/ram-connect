package server

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"ram-connect/internal/truck"
)

// An item or a service is a name, a few numbers and a short note; anything
// much bigger isn't one.
const maxServiceBodyBytes = 1 << 10

// serviceIDPattern is an item's or a record's ID: a whole number, digits
// only.
var serviceIDPattern = regexp.MustCompile(`^[0-9]{1,15}$`)

// service answers every service item and where it stands on the app's
// date. It's worked out from saved services and readings, so it never asks
// Ram.
func (a truckAPI) service(writer http.ResponseWriter, request *http.Request) {
	zone, err := zoneFrom(request)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "bad_zone")
		return
	}
	report, err := a.ramTruck.Service(request.Context(), time.Now().In(zone))
	if err != nil {
		writeServiceError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusOK, report)
}

// setServiceItem changes an item's name, intervals and whether it's on.
func (a truckAPI) setServiceItem(writer http.ResponseWriter, request *http.Request) {
	var change truck.ServiceChange
	if !readServiceBody(writer, request, &change, "bad_service_item") {
		return
	}
	id, valid := serviceIDFrom(request.PathValue("id"))
	if !valid {
		writeError(writer, http.StatusBadRequest, "bad_service_item")
		return
	}
	item, err := a.ramTruck.SetServiceItem(request.Context(), id, change)
	if err != nil {
		writeServiceError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusOK, item)
}

// addServiceItem keeps a custom item of the owner's own.
func (a truckAPI) addServiceItem(writer http.ResponseWriter, request *http.Request) {
	var change truck.ServiceChange
	if !readServiceBody(writer, request, &change, "bad_service_item") {
		return
	}
	item, err := a.ramTruck.AddServiceItem(request.Context(), change)
	if err != nil {
		writeServiceError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusCreated, item)
}

// recordService keeps a time an item was done.
func (a truckAPI) recordService(writer http.ResponseWriter, request *http.Request) {
	var done truck.ServiceDone
	if !readServiceBody(writer, request, &done, "bad_service_record") {
		return
	}
	itemID, valid := serviceIDFrom(request.PathValue("id"))
	if !valid {
		writeError(writer, http.StatusBadRequest, "bad_service_item")
		return
	}
	kept, err := a.ramTruck.RecordService(request.Context(), itemID, done)
	if err != nil {
		writeServiceError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusCreated, kept)
}

// forgetServiceRecord forgets a time an item was done, for one kept by
// mistake.
func (a truckAPI) forgetServiceRecord(writer http.ResponseWriter, request *http.Request) {
	recordID, valid := serviceIDFrom(request.PathValue("id"))
	if !valid {
		writeError(writer, http.StatusBadRequest, "bad_service_record")
		return
	}
	if err := a.ramTruck.ForgetServiceRecord(request.Context(), recordID); err != nil {
		writeServiceError(writer, a.logger, err)
		return
	}
	writer.WriteHeader(http.StatusNoContent)
}

// readServiceBody decodes a JSON body into into, answering for it when it
// can't: JSON is required so other sites can't change the reminders.
func readServiceBody(writer http.ResponseWriter, request *http.Request, into any, badCode string) bool {
	if !isJSON(request) {
		writeError(writer, http.StatusUnsupportedMediaType, "json_required")
		return false
	}
	body := http.MaxBytesReader(writer, request.Body, maxServiceBodyBytes)
	if err := json.NewDecoder(body).Decode(into); err != nil {
		writeError(writer, http.StatusBadRequest, badCode)
		return false
	}
	return true
}

// serviceIDFrom reads an ID. Fifteen digits always fit in an int64, so
// once the pattern matches it always parses.
func serviceIDFrom(text string) (int64, bool) {
	if !serviceIDPattern.MatchString(text) {
		return 0, false
	}
	id, _ := strconv.ParseInt(text, 10, 64)
	return id, true
}

func writeServiceError(writer http.ResponseWriter, logger *slog.Logger, err error) {
	switch {
	case errors.Is(err, truck.ErrBadServiceItem):
		writeError(writer, http.StatusBadRequest, "bad_service_item")
	case errors.Is(err, truck.ErrBadServiceRecord):
		writeError(writer, http.StatusBadRequest, "bad_service_record")
	case errors.Is(err, truck.ErrNoServiceItem):
		writeError(writer, http.StatusNotFound, "no_service_item")
	case errors.Is(err, truck.ErrNoServiceRecord):
		writeError(writer, http.StatusNotFound, "no_service_record")
	case errors.Is(err, truck.ErrServiceNotKept):
		writeError(writer, http.StatusServiceUnavailable, "storage_unavailable")
	default:
		writeRamError(writer, logger, err)
	}
}
