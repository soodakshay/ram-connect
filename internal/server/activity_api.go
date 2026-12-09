package server

import (
	"context"
	"errors"
	"net/http"
)

// activity serves the recent activity list: the commands sent from here
// and the truck's notifications from Ram. If Ram's notifications couldn't
// be read, the commands are still listed and ramMissing says so, unless
// Ram's trouble means signing in again, which is answered like any other
// endpoint so the app goes to the login page.
func (a truckAPI) activity(writer http.ResponseWriter, request *http.Request) {
	activity, err := a.ramTruck.Activity(request.Context())
	if err != nil {
		writeRamError(writer, a.logger, err)
		return
	}
	if activity.MissingBecause != nil && !a.noteMissingNotifications(writer, activity.MissingBecause) {
		return
	}
	writeJSON(writer, http.StatusOK, activity)
}

// noteMissingNotifications logs why Ram's notifications are missing, and
// reports whether the list is still worth sending. It isn't when the
// browser gave up, or when Ram's trouble means signing in again; then this
// has answered already, if anyone is left to answer.
func (a truckAPI) noteMissingNotifications(writer http.ResponseWriter, err error) bool {
	status, _ := ramErrorAnswer(err)
	if status == http.StatusUnauthorized || errors.Is(err, context.Canceled) {
		writeRamError(writer, a.logger, err)
		return false
	}
	a.logger.Warn("Ram held back the truck's notifications; the activity list shows only commands sent from here",
		"error", err)
	return true
}
