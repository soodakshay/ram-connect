package server

import (
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"regexp"
	"strings"

	"ram-connect/internal/store"
	"ram-connect/internal/streetmap"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

// A sign-in body is two short strings; anything bigger isn't one.
const maxSignInBodyBytes = 4 << 10

var fourDigits = regexp.MustCompile(`^[0-9]{4}$`)

// sessionAPI signs the server in and out of the Ram account, and admits the
// browser that signed in.
//
// Whenever Ram needs a new sign-in, the answer is 401 with the reason in
// "error": signed_out, session_expired, sign_in_rejected or
// sign_in_incomplete. The PWA sends the user to the login page on any 401,
// so other endpoints get that for free by using writeRamError. The PIN
// isn't part of signing in: it's set afterwards (pin_api.go).
type sessionAPI struct {
	ramSession RamSession
	devices    deviceList
	passkeys   PasskeyService
	logger     *slog.Logger
}

type signInRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// problem names what's wrong with the request, or returns "" if nothing is.
func (r signInRequest) problem() string {
	if strings.TrimSpace(r.Email) == "" || r.Password == "" {
		return "missing_email_or_password"
	}
	return ""
}

// status checks the session, minting fresh credentials if needed, so an
// expired session shows up here rather than on the next command. pinSet
// says whether commands have a PIN to go with, never the PIN.
func (a sessionAPI) status(writer http.ResponseWriter, request *http.Request) {
	access, err := a.ramSession.Access(request.Context())
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]bool{"signedIn": true, "pinSet": access.PIN != ""})
}

func (a sessionAPI) signIn(writer http.ResponseWriter, request *http.Request) {
	// Browsers preflight cross-site JSON posts, so requiring JSON stops
	// another site from posting a sign-in form here.
	if !isJSON(request) {
		writeError(writer, http.StatusUnsupportedMediaType, "json_required")
		return
	}

	var signIn signInRequest
	body := http.MaxBytesReader(writer, request.Body, maxSignInBodyBytes)
	if err := json.NewDecoder(body).Decode(&signIn); err != nil {
		writeError(writer, http.StatusBadRequest, "bad_request")
		return
	}
	if problem := signIn.problem(); problem != "" {
		writeError(writer, http.StatusBadRequest, problem)
		return
	}

	email := strings.TrimSpace(signIn.Email)
	if err := a.ramSession.SignIn(request.Context(), email, signIn.Password); err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	if err := a.devices.admit(writer, request); err != nil {
		writeStorageError(writer, a.logger, err)
		return
	}
	writer.WriteHeader(http.StatusNoContent)
}

// signOut signs out of Ram and forgets every device, because they all
// share the one Ram session. Both happen in memory even if the database
// fails; the 503 says a restart might bring the session or devices back.
func (a sessionAPI) signOut(writer http.ResponseWriter, request *http.Request) {
	a.forgetDevicePasskeys(request)
	sessionErr := a.ramSession.SignOut(request.Context())
	devicesErr := a.devices.forgetAll(writer, request)
	if err := errors.Join(sessionErr, devicesErr); err != nil {
		writeStorageError(writer, a.logger, err)
		return
	}
	writer.WriteHeader(http.StatusNoContent)
}

// forgetDevicePasskeys throws away the signing-out device's credentials. A
// failure is logged but doesn't stop the sign-out; the session is still
// leaving this browser.
func (a sessionAPI) forgetDevicePasskeys(request *http.Request) {
	if a.passkeys == nil || !a.passkeys.Available() {
		return
	}
	deviceHash, found := deviceHashFrom(request.Context())
	if !found {
		return
	}
	if err := a.passkeys.DeleteForDevice(request.Context(), deviceHash); err != nil {
		a.logger.Warn("Couldn't forget the device's passkeys; signing out anyway", "error", err)
	}
}

// writeRamError turns an error from Ram into the answer the PWA acts on:
// a reason code, plus the HTTP status Ram answered with when there was
// one, so the app can say why. Nothing else from the error reaches the
// browser. Being signed out is normal, so that isn't logged. The errors
// never hold the password, tokens, PIN or VIN.
func writeRamError(writer http.ResponseWriter, logger *slog.Logger, err error) {
	if appStoppedWaiting(logger, err) {
		return
	}
	status, code := ramErrorAnswer(err)
	if code != "signed_out" {
		logger.Warn("A request from the app failed", "answer", code, "error", err)
	}
	writeJSON(writer, status, errorAnswer{Error: code, RamStatus: ramStatusShown(code, err)})
}

// ramStatusShown is Ram's HTTP status for the app's small print. A turned
// down PIN says only that, nothing about how Ram turned it down.
func ramStatusShown(code string, err error) int {
	if code == "pin_rejected" {
		return 0
	}
	return ramStatusOf(err)
}

func ramErrorAnswer(err error) (int, string) {
	switch {
	case errors.Is(err, uconnect.ErrSignedOut):
		return http.StatusUnauthorized, "signed_out"
	case errors.Is(err, uconnect.ErrSignInRejected):
		return http.StatusUnauthorized, "sign_in_rejected"
	case errors.Is(err, uconnect.ErrSignInIncomplete):
		return http.StatusUnauthorized, "sign_in_incomplete"
	case errors.Is(err, uconnect.ErrSessionExpired):
		return http.StatusUnauthorized, "session_expired"
	case errors.Is(err, uconnect.ErrPINRejected):
		return http.StatusUnprocessableEntity, "pin_rejected"
	case errors.Is(err, uconnect.ErrPINRequired):
		return http.StatusConflict, "pin_required"
	case errors.Is(err, truck.ErrPINAttempts):
		return http.StatusTooManyRequests, "pin_attempts"
	case errors.Is(err, uconnect.ErrCommandRefused):
		return http.StatusBadGateway, "command_refused"
	case errors.Is(err, truck.ErrNoVehicle):
		return http.StatusBadGateway, "no_vehicle"
	case errors.Is(err, uconnect.ErrNoImage):
		return http.StatusNotFound, "no_image"
	case errors.Is(err, uconnect.ErrNoTrip):
		return http.StatusNotFound, "no_trip"
	case errors.Is(err, truck.ErrNoLocation):
		return http.StatusNotFound, "no_location"
	case errors.Is(err, truck.ErrNoRoute):
		return http.StatusNotFound, "no_route"
	case errors.Is(err, streetmap.ErrUnavailable), errors.Is(err, streetmap.ErrBadPlace):
		return http.StatusBadGateway, "map_unavailable"
	case errors.Is(err, uconnect.ErrSessionNotSaved), errors.Is(err, store.ErrUnavailable):
		return http.StatusServiceUnavailable, "storage_unavailable"
	default:
		return ramTroubleAnswer(err)
	}
}

func isJSON(request *http.Request) bool {
	mediaType, _, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
	return err == nil && mediaType == "application/json"
}

// errorAnswer is the body of every error the API sends. RamStatus is the
// HTTP status Ram answered with, when the trouble was Ram's answer.
type errorAnswer struct {
	Error     string `json:"error"`
	RamStatus int    `json:"ramStatus,omitempty"`
}

func writeError(writer http.ResponseWriter, status int, code string) {
	writeJSON(writer, status, errorAnswer{Error: code})
}

// writeJSON ignores the encode error: the values are plain data that always
// encode, and a failed write means the client has already gone.
func writeJSON(writer http.ResponseWriter, status int, value any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(value)
}
