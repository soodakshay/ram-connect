package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"net/http"
	"time"
)

const deviceCookieName = "ram_remote_device"

const deviceCookieLifetime = 90 * 24 * time.Hour

// DeviceStore remembers the signed-in devices by the hashes of their
// cookies. *store.Postgres and *store.Memory are the real ones.
type DeviceStore interface {
	AddDevice(ctx context.Context, tokenHash []byte, expiresAt time.Time) error
	HasDevice(ctx context.Context, tokenHash []byte, now time.Time) (bool, error)
	ForgetDevices(ctx context.Context) error
}

// deviceList knows the browsers that signed in to Ram through this server.
// Every other API call needs one of their cookies, so someone on the same
// network who hasn't typed the Ram password can't read the truck's status
// or send it commands. Only hashes of the cookies are stored.
type deviceList struct {
	store  DeviceStore
	logger *slog.Logger
}

// admit gives the browser a new device cookie.
func (d deviceList) admit(writer http.ResponseWriter, request *http.Request) error {
	token := rand.Text()
	tokenHash := sha256.Sum256([]byte(token))
	if err := d.store.AddDevice(request.Context(), tokenHash[:], time.Now().Add(deviceCookieLifetime)); err != nil {
		return fmt.Errorf("remembering the device: %w", err)
	}
	http.SetCookie(writer, deviceCookie(token, int(deviceCookieLifetime.Seconds())))
	return nil
}

// forgetAll signs every device out, since they all share the one Ram
// session. This browser's cookie goes either way.
func (d deviceList) forgetAll(writer http.ResponseWriter, request *http.Request) error {
	http.SetCookie(writer, deviceCookie("", -1))
	if err := d.store.ForgetDevices(request.Context()); err != nil {
		return fmt.Errorf("forgetting the devices: %w", err)
	}
	return nil
}

func (d deviceList) knows(request *http.Request) (bool, error) {
	cookie, err := request.Cookie(deviceCookieName)
	if err != nil {
		return false, nil
	}
	tokenHash := sha256.Sum256([]byte(cookie.Value))
	return d.store.HasDevice(request.Context(), tokenHash[:], time.Now())
}

// require answers 401 signed_out to any browser that hasn't signed in here,
// which sends the PWA to its login page. If the store can't say, it's 503
// storage_unavailable instead, so a database hiccup doesn't sign anyone
// out.
func (d deviceList) require(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		known, err := d.knows(request)
		if err != nil {
			writeStorageError(writer, d.logger, err)
			return
		}
		if !known {
			writeError(writer, http.StatusUnauthorized, "signed_out")
			return
		}
		next(writer, request)
	})
}

func writeStorageError(writer http.ResponseWriter, logger *slog.Logger, err error) {
	if appStoppedWaiting(logger, err) {
		return
	}
	logger.Error("The database let us down", "error", err)
	writeError(writer, http.StatusServiceUnavailable, "storage_unavailable")
}

// deviceCookie is HttpOnly so scripts can't read it, and SameSite=Strict so
// other sites can't make the browser use it. It isn't Secure yet because
// the server still speaks plain HTTP.
func deviceCookie(token string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     deviceCookieName,
		Value:    token,
		Path:     "/api/",
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	}
}
