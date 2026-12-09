package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"ram-remote/internal/truck"
	"ram-remote/internal/uconnect"
)

// A command body is one short action name.
const maxCommandBodyBytes = 1 << 10

// Command IDs go into Ram's URLs, so only plain ID characters are let
// through.
var commandIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)

// Trip numbers go into Ram's URLs too. The cap keeps them within what a
// JavaScript number holds exactly (2^53-1), since the app carries them as
// JSON numbers. Ram's topped 4 billion on Dec 9, past a 32-bit integer.
const maxTripNumber = 1<<53 - 1

// truckAPI reads the truck's status and sends it commands. Commands are
// answered as soon as Ram takes them; the PWA then asks how each one is
// going, so no request waits the minute a truck can take.
type truckAPI struct {
	ramTruck     Truck
	passkeys     PasskeyService
	commandWords *commandWords
	logger       *slog.Logger
}

func (a truckAPI) overview(writer http.ResponseWriter, request *http.Request) {
	overview, err := a.ramTruck.Overview(request.Context())
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusOK, overview)
}

// image serves the truck's picture, which the server downloaded from Ram,
// so the page never loads anything from another site.
func (a truckAPI) image(writer http.ResponseWriter, request *http.Request) {
	picture, err := a.ramTruck.Image(request.Context())
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	writer.Header().Set("Content-Type", picture.ContentType)
	// The picture doesn't change, so this browser may keep it for a day.
	writer.Header().Set("Cache-Control", "private, max-age=86400")
	_, _ = writer.Write(picture.Data)
}

// streetMap serves the street map around where the truck was last seen.
// It takes no place from the browser, so it can't be used to fetch tiles
// for anywhere else.
func (a truckAPI) streetMap(writer http.ResponseWriter, request *http.Request) {
	picture, err := a.ramTruck.Map(request.Context())
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	writer.Header().Set("Content-Type", "image/png")
	_, _ = writer.Write(picture)
}

func (a truckAPI) lastTrip(writer http.ResponseWriter, request *http.Request) {
	trip, err := a.ramTruck.LastTrip(request.Context())
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	trip.Route = nil
	writeJSON(writer, http.StatusOK, trip)
}

// trips answers a page of trips. ?from=N starts at trip number N; without
// it the page starts at the last trip.
func (a truckAPI) trips(writer http.ResponseWriter, request *http.Request) {
	from, valid := tripNumberFrom(request.URL.Query().Get("from"))
	if !valid {
		writeError(writer, http.StatusBadRequest, "bad_trip_number")
		return
	}
	page, err := a.ramTruck.Trips(request.Context(), from)
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	if page.Missing > 0 {
		a.logger.Warn("Ram held back some trips; the app asks again next time",
			"missing", page.Missing, "error", page.MissingBecause)
	}
	page.Trips = withoutRoutes(page.Trips)
	writeJSON(writer, http.StatusOK, page)
}

// savedTrips answers the newest saved trips without asking Ram about trips,
// for the trips screen to show while it asks.
func (a truckAPI) savedTrips(writer http.ResponseWriter, request *http.Request) {
	page, err := a.ramTruck.SavedTrips(request.Context())
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	page.Trips = withoutRoutes(page.Trips)
	writeJSON(writer, http.StatusOK, page)
}

// withoutRoutes leaves routes out of what the app is sent: it shows the
// places, and the server draws the maps.
func withoutRoutes(trips []uconnect.Trip) []uconnect.Trip {
	stripped := make([]uconnect.Trip, len(trips))
	for index, trip := range trips {
		trip.Route = nil
		stripped[index] = trip
	}
	return stripped
}

// The trip map sizes the app asks for: nothing for the trip screen's map,
// "thumb" for a trip's tile.
var tripMapSizes = map[string]truck.TripMapSize{
	"":      truck.TripMapFull,
	"thumb": truck.TripMapThumbnail,
}

// tripMap serves a picture of a trip's route. A finished trip's map
// doesn't change, so the browser may keep it for a week.
func (a truckAPI) tripMap(writer http.ResponseWriter, request *http.Request) {
	tripNumber, valid := tripNumberFrom(request.PathValue("number"))
	if !valid || tripNumber == 0 {
		writeError(writer, http.StatusBadRequest, "bad_trip_number")
		return
	}
	size, known := tripMapSizes[request.URL.Query().Get("size")]
	if !known {
		writeError(writer, http.StatusBadRequest, "bad_map_size")
		return
	}

	picture, err := a.ramTruck.TripMap(request.Context(), tripNumber, size)
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	writer.Header().Set("Content-Type", "image/jpeg")
	writer.Header().Set("Cache-Control", "private, max-age=604800")
	_, _ = writer.Write(picture)
}

// tripNumberFrom reads ?from=, where nothing means 0, the last trip.
func tripNumberFrom(text string) (int, bool) {
	if text == "" {
		return 0, true
	}
	number, err := strconv.Atoi(text)
	return number, err == nil && number >= 1 && number <= maxTripNumber
}

type commandRequest struct {
	Action string `json:"action"`
	// PIN is typed by the user when Settings asks for it before commands.
	// It's used for this command only and never saved.
	PIN string `json:"pin"`
	// PasskeyToken is the short-lived approval a passkey just gave for this
	// action. It stands in for a typed PIN and is never saved or logged.
	PasskeyToken string `json:"passkeyToken"`
}

func (a truckAPI) send(writer http.ResponseWriter, request *http.Request) {
	// Same as signing in: requiring JSON stops other sites posting here.
	if !isJSON(request) {
		writeError(writer, http.StatusUnsupportedMediaType, "json_required")
		return
	}

	var command commandRequest
	body := http.MaxBytesReader(writer, request.Body, maxCommandBodyBytes)
	if err := json.NewDecoder(body).Decode(&command); err != nil {
		writeError(writer, http.StatusBadRequest, "bad_request")
		return
	}
	action, known := truck.ParseAction(command.Action)
	if !known {
		writeError(writer, http.StatusBadRequest, "unknown_action")
		return
	}
	if command.PasskeyToken == "" && command.PIN != "" && !fourDigits.MatchString(command.PIN) {
		writeError(writer, http.StatusBadRequest, "invalid_pin")
		return
	}

	var commandID string
	var err error
	if command.PasskeyToken != "" {
		if !a.consumePasskey(writer, request, command.PasskeyToken, action) {
			return
		}
		commandID, err = a.ramTruck.Send(request.Context(), action)
	} else if command.PIN != "" {
		commandID, err = a.ramTruck.SendWithPIN(request.Context(), action, command.PIN)
	} else {
		commandID, err = a.ramTruck.Send(request.Context(), action)
	}
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	a.logger.Info("Sent the truck a command", "action", action, "command", commandID)
	writeJSON(writer, http.StatusAccepted, map[string]string{"commandId": commandID})
}

// consumePasskey spends the token the passkey gave for this action and
// device, before anything reaches the truck. The token itself never reaches
// the log.
func (a truckAPI) consumePasskey(writer http.ResponseWriter, request *http.Request, token string, action truck.Action) bool {
	if a.passkeys == nil {
		writeError(writer, http.StatusBadRequest, "passkey_unavailable")
		return false
	}
	deviceHash, found := deviceHashFrom(request.Context())
	if !found {
		writeError(writer, http.StatusBadRequest, "passkey_unavailable")
		return false
	}
	err := a.passkeys.ConsumeToken(token, deviceHash, string(action))
	if err == nil {
		return true
	}
	status, code := passkeyErrorAnswer(err)
	writeError(writer, status, code)
	return false
}

// commandProgress says how a command is going, with Ram's own word for it.
func (a truckAPI) commandProgress(writer http.ResponseWriter, request *http.Request) {
	commandID := request.PathValue("id")
	if !commandIDPattern.MatchString(commandID) {
		writeError(writer, http.StatusBadRequest, "bad_command_id")
		return
	}

	progress, err := a.ramTruck.CommandProgress(request.Context(), commandID)
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	a.logProgress(commandID, progress)
	writeJSON(writer, http.StatusOK, map[string]string{
		"state":     string(progress.State),
		"ramStatus": progress.RamStatus,
	})
}

// logProgress logs Ram's word for a command, next to the "Sent" line's
// command ID: each new word while it's going, so a command that never
// finishes still shows what Ram said, and the answer once it's done.
func (a truckAPI) logProgress(commandID string, progress uconnect.CommandProgress) {
	if progress.State != uconnect.CommandPending {
		a.commandWords.finished(commandID)
		a.logger.Info("The truck answered a command", "command", commandID,
			"result", progress.State, "ram_status", progress.RamStatus, "source", progress.Source)
		return
	}
	if a.commandWords.isNews(commandID, progress, time.Now()) {
		a.logger.Info("The truck's command is still going", "command", commandID,
			"ram_status", progress.RamStatus, "source", progress.Source)
	}
}
