package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

const deviceCookieName = "ram_connect_device"

// Before the rename to ram-connect (Dec 11) the cookie was called this. A
// browser that still has it is let in on it once and handed the same token
// under the new name, so its passkeys, which hash the token, still match.
const oldDeviceCookieName = "ram_remote_device"

// deviceHashKey carries the hash of the device cookie through a request
// that the device list admitted, so passkeys can tell devices apart.
type deviceHashKey struct{}

// deviceHashFrom returns the hash of the device cookie the request came
// with. It's only set once devices.require has checked the cookie.
func deviceHashFrom(ctx context.Context) ([]byte, bool) {
	hash, ok := ctx.Value(deviceHashKey{}).([]byte)
	return hash, ok
}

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
	secure bool
	logger *slog.Logger
}

// admit gives the browser a new device cookie.
func (d deviceList) admit(writer http.ResponseWriter, request *http.Request) error {
	token := rand.Text()
	tokenHash := sha256.Sum256([]byte(token))
	if err := d.store.AddDevice(request.Context(), tokenHash[:], time.Now().Add(deviceCookieLifetime)); err != nil {
		return fmt.Errorf("remembering the device: %w", err)
	}
	http.SetCookie(writer, deviceCookie(token, int(deviceCookieLifetime.Seconds()), d.secure || requestIsHTTPS(request)))
	return nil
}

// forgetAll signs every device out, since they all share the one Ram
// session. This browser's cookie goes either way.
func (d deviceList) forgetAll(writer http.ResponseWriter, request *http.Request) error {
	http.SetCookie(writer, deviceCookie("", -1, d.secure || requestIsHTTPS(request)))
	http.SetCookie(writer, oldDeviceCookieGone(d.secure || requestIsHTTPS(request)))
	if err := d.store.ForgetDevices(request.Context()); err != nil {
		return fmt.Errorf("forgetting the devices: %w", err)
	}
	return nil
}

// deviceTokenHash reads the cookie and hashes it the same way the store
// keeps it and passkeys name a device.
func deviceTokenHash(request *http.Request) ([]byte, bool) {
	token, found, _ := deviceToken(request)
	if !found {
		return nil, false
	}
	tokenHash := sha256.Sum256([]byte(token))
	return tokenHash[:], true
}

// deviceToken is the device cookie's token, from the old cookie name when
// the new one isn't there yet.
func deviceToken(request *http.Request) (token string, found, oldName bool) {
	if cookie, err := request.Cookie(deviceCookieName); err == nil {
		return cookie.Value, true, false
	}
	if cookie, err := request.Cookie(oldDeviceCookieName); err == nil {
		return cookie.Value, true, true
	}
	return "", false, false
}

// renameOldCookie hands a browser still on the old cookie name the same
// token under the new one, and lets the old one go.
func (d deviceList) renameOldCookie(writer http.ResponseWriter, request *http.Request) {
	token, _, oldName := deviceToken(request)
	if !oldName {
		return
	}
	secure := d.secure || requestIsHTTPS(request)
	http.SetCookie(writer, deviceCookie(token, int(deviceCookieLifetime.Seconds()), secure))
	http.SetCookie(writer, oldDeviceCookieGone(secure))
}

// require answers 401 signed_out to any browser that hasn't signed in here,
// which sends the PWA to its login page. If the store can't say, it's 503
// storage_unavailable instead, so a database hiccup doesn't sign anyone
// out.
func (d deviceList) require(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		tokenHash, found := deviceTokenHash(request)
		if !found {
			writeError(writer, http.StatusUnauthorized, "signed_out")
			return
		}
		known, err := d.store.HasDevice(request.Context(), tokenHash, time.Now())
		if err != nil {
			writeStorageError(writer, d.logger, err)
			return
		}
		if !known {
			writeError(writer, http.StatusUnauthorized, "signed_out")
			return
		}
		d.renameOldCookie(writer, request)
		ctx := context.WithValue(request.Context(), deviceHashKey{}, tokenHash)
		next(writer, request.WithContext(ctx))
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
// other sites can't make the browser use it. It's Secure when passkeys are
// set up or the request came over HTTPS, and not on the plain-HTTP test URL.
func deviceCookie(token string, maxAge int, secure bool) *http.Cookie {
	return &http.Cookie{
		Name:     deviceCookieName,
		Value:    token,
		Path:     "/api/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	}
}

// requestIsHTTPS says whether the browser reached the server over HTTPS,
// directly or through a proxy that says so.
func requestIsHTTPS(request *http.Request) bool {
	if request.TLS != nil {
		return true
	}
	return strings.EqualFold(request.Header.Get("X-Forwarded-Proto"), "https")
}

// oldDeviceCookieGone clears the cookie from before the rename.
func oldDeviceCookieGone(secure bool) *http.Cookie {
	gone := deviceCookie("", -1, secure)
	gone.Name = oldDeviceCookieName
	return gone
}
