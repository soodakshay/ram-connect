package server

import (
	"encoding/json"
	"errors"
	"net/http"

	"ram-connect/internal/store"
	"ram-connect/internal/truck"
)

// A plate is a few characters and its place five numbers; anything much
// bigger isn't one.
const maxPlateBodyBytes = 512

// plate answers the truck's licence plate, "" when none was saved, and
// where it sits on Ram's picture (null until someone places it).
func (a truckAPI) plate(writer http.ResponseWriter, request *http.Request) {
	plate, err := a.ramTruck.Plate(request.Context())
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusOK, plate)
}

// savePlate replaces the plate and its place: a body without a mount puts
// the plate back where the app guesses.
func (a truckAPI) savePlate(writer http.ResponseWriter, request *http.Request) {
	// Requiring JSON stops other sites from setting the plate.
	if !isJSON(request) {
		writeError(writer, http.StatusUnsupportedMediaType, "json_required")
		return
	}

	var asked store.Plate
	body := http.MaxBytesReader(writer, request.Body, maxPlateBodyBytes)
	if err := json.NewDecoder(body).Decode(&asked); err != nil {
		writeError(writer, http.StatusBadRequest, "bad_plate")
		return
	}

	plate, err := a.ramTruck.SetPlate(request.Context(), asked)
	if errors.Is(err, truck.ErrBadPlate) {
		writeError(writer, http.StatusBadRequest, "bad_plate")
		return
	}
	if errors.Is(err, truck.ErrBadPlateMount) {
		writeError(writer, http.StatusBadRequest, "bad_plate_mount")
		return
	}
	if errors.Is(err, truck.ErrPlatesNotKept) {
		writeError(writer, http.StatusServiceUnavailable, "storage_unavailable")
		return
	}
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusOK, plate)
}
