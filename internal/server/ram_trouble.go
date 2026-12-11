package server

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"

	"ram-connect/internal/uconnect"
)

// appStoppedWaiting reports whether the browser gave up on the request (a
// thumbnail scrolled away, the screen closed). Then nothing went wrong and
// nobody is left to answer, so, like nginx's 499, it's only noted at debug
// level and the caller writes nothing.
func appStoppedWaiting(logger *slog.Logger, err error) bool {
	if !errors.Is(err, context.Canceled) {
		return false
	}
	logger.Debug("The app stopped waiting for a request", "error", err)
	return true
}

// ramTroubleAnswer says what went wrong talking to Ram as precisely as the
// error allows, so the app can say more than "can't reach Ram". None of
// these is a 401: they're worth trying again, not signing in again.
func ramTroubleAnswer(err error) (int, string) {
	ramStatus := ramStatusOf(err)
	switch {
	case ramStatus == http.StatusTooManyRequests:
		return http.StatusServiceUnavailable, "ram_busy"
	case ramStatus >= http.StatusInternalServerError:
		return http.StatusBadGateway, "ram_trouble"
	case ramStatus >= http.StatusBadRequest:
		return http.StatusBadGateway, "ram_refused"
	case timedOut(err):
		return http.StatusGatewayTimeout, "ram_slow"
	case couldNotConnect(err):
		return http.StatusBadGateway, "ram_unreachable"
	default:
		return http.StatusBadGateway, "ram_unavailable"
	}
}

// ramStatusOf is the HTTP status Ram answered with, or 0 when the trouble
// wasn't an answer from Ram.
func ramStatusOf(err error) int {
	var httpError *uconnect.HTTPError
	if errors.As(err, &httpError) {
		return httpError.StatusCode
	}
	return 0
}

// timedOut covers both the request's own deadline and the HTTP client's
// timeout, which reports itself as a net.Error.
func timedOut(err error) bool {
	var netError net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netError) && netError.Timeout())
}

// couldNotConnect covers DNS failures, refused connections and other
// network trouble on the way to Ram.
func couldNotConnect(err error) bool {
	var netError net.Error
	return errors.As(err, &netError)
}
