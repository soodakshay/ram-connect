package server

import (
	"encoding/json"
	"net/http"
)

// A PIN body is four digits; anything much bigger isn't one.
const maxPINBodyBytes = 256

type pinRequest struct {
	PIN string `json:"pin"`
}

// setPIN checks a new Ram PIN with Ram and keeps it for commands. It's
// asked for after signing in, and again from Settings to change it. A PIN
// Ram turns down is 422, not 401: the session is fine, and a 401 would send
// the app to the login page.
func (a truckAPI) setPIN(writer http.ResponseWriter, request *http.Request) {
	// Requiring JSON stops other sites from posting a PIN here.
	if !isJSON(request) {
		writeError(writer, http.StatusUnsupportedMediaType, "json_required")
		return
	}

	var asked pinRequest
	body := http.MaxBytesReader(writer, request.Body, maxPINBodyBytes)
	if err := json.NewDecoder(body).Decode(&asked); err != nil {
		writeError(writer, http.StatusBadRequest, "bad_request")
		return
	}
	if !fourDigits.MatchString(asked.PIN) {
		writeError(writer, http.StatusBadRequest, "invalid_pin")
		return
	}

	if err := a.ramTruck.SetPIN(request.Context(), asked.PIN); err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	writer.WriteHeader(http.StatusNoContent)
}
