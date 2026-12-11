package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"ram-connect/internal/auth"
	"ram-connect/internal/store"
	"ram-connect/internal/truck"
)

// A passkey credential is small JSON; anything bigger isn't one.
const maxPasskeyBodyBytes = 16 << 10

// passkeyAPI registers a device's passkeys and checks them before a
// command. Every route sits behind devices.require, so the device hash is
// already in the request context.
type passkeyAPI struct {
	passkeys PasskeyService
	logger   *slog.Logger
}

// list gives the device's passkeys, without the credentials themselves, and
// whether passkeys are set up at all. An unavailable service is an empty
// list, so the screen still opens.
func (a passkeyAPI) list(writer http.ResponseWriter, request *http.Request) {
	if a.passkeys == nil || !a.passkeys.Available() {
		writePasskeyList(writer, nil, false, "")
		return
	}
	deviceHash, found := deviceHashFrom(request.Context())
	if !found {
		writeError(writer, http.StatusBadRequest, "passkey_unavailable")
		return
	}
	views, err := a.passkeys.List(request.Context(), deviceHash)
	if errors.Is(err, auth.ErrUnavailable) {
		writePasskeyList(writer, nil, false, "")
		return
	}
	if err != nil {
		writePasskeyError(writer, a.logger, err)
		return
	}
	writePasskeyList(writer, views, true, a.passkeys.Origin())
}

func writePasskeyList(writer http.ResponseWriter, views []auth.PasskeyView, available bool, origin string) {
	if views == nil {
		views = []auth.PasskeyView{}
	}
	writeJSON(writer, http.StatusOK, struct {
		Passkeys  []auth.PasskeyView `json:"passkeys"`
		Available bool               `json:"available"`
		Origin    string             `json:"origin,omitempty"`
	}{Passkeys: views, Available: available, Origin: origin})
}

// registrationOptions starts enrolling this device's passkey.
func (a passkeyAPI) registrationOptions(writer http.ResponseWriter, request *http.Request) {
	if a.passkeys == nil {
		writeError(writer, http.StatusBadRequest, "passkey_unavailable")
		return
	}
	deviceHash, found := deviceHashFrom(request.Context())
	if !found {
		writeError(writer, http.StatusBadRequest, "passkey_unavailable")
		return
	}
	creation, err := a.passkeys.BeginRegistration(request.Context(), deviceHash)
	if err != nil {
		writePasskeyError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusOK, creation)
}

// finishRegistration keeps the passkey the browser just made.
func (a passkeyAPI) finishRegistration(writer http.ResponseWriter, request *http.Request) {
	if a.passkeys == nil {
		writeError(writer, http.StatusBadRequest, "passkey_unavailable")
		return
	}
	deviceHash, found := deviceHashFrom(request.Context())
	if !found {
		writeError(writer, http.StatusBadRequest, "passkey_unavailable")
		return
	}
	if !passkeyCredentialBody(writer, request) {
		return
	}
	if err := a.passkeys.FinishRegistration(request.Context(), deviceHash, request); err != nil {
		writePasskeyError(writer, a.logger, err)
		return
	}
	writer.WriteHeader(http.StatusNoContent)
}

// delete forgets one of this device's passkeys.
func (a passkeyAPI) delete(writer http.ResponseWriter, request *http.Request) {
	if a.passkeys == nil {
		writeError(writer, http.StatusBadRequest, "passkey_unavailable")
		return
	}
	deviceHash, found := deviceHashFrom(request.Context())
	if !found {
		writeError(writer, http.StatusBadRequest, "passkey_unavailable")
		return
	}
	credentialID := request.PathValue("id")
	if credentialID == "" {
		writeError(writer, http.StatusBadRequest, "bad_passkey")
		return
	}
	if err := a.passkeys.Delete(request.Context(), deviceHash, credentialID); err != nil {
		writePasskeyError(writer, a.logger, err)
		return
	}
	writer.WriteHeader(http.StatusNoContent)
}

// assertionOptions asks the device to confirm one of its passkeys for an
// action the app can send.
func (a passkeyAPI) assertionOptions(writer http.ResponseWriter, request *http.Request) {
	if a.passkeys == nil {
		writeError(writer, http.StatusBadRequest, "passkey_unavailable")
		return
	}
	action, known := passkeyAction(request)
	if !known {
		writeError(writer, http.StatusBadRequest, "bad_action")
		return
	}
	deviceHash, found := deviceHashFrom(request.Context())
	if !found {
		writeError(writer, http.StatusBadRequest, "passkey_unavailable")
		return
	}
	assertion, err := a.passkeys.BeginAssertion(request.Context(), deviceHash, string(action))
	if err != nil {
		writePasskeyError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusOK, assertion)
}

// finishAssertion checks the device's answer and gives it a single-use
// token for the action.
func (a passkeyAPI) finishAssertion(writer http.ResponseWriter, request *http.Request) {
	if a.passkeys == nil {
		writeError(writer, http.StatusBadRequest, "passkey_unavailable")
		return
	}
	action, known := passkeyAction(request)
	if !known {
		writeError(writer, http.StatusBadRequest, "bad_action")
		return
	}
	deviceHash, found := deviceHashFrom(request.Context())
	if !found {
		writeError(writer, http.StatusBadRequest, "passkey_unavailable")
		return
	}
	if !passkeyCredentialBody(writer, request) {
		return
	}
	token, expiresAt, err := a.passkeys.FinishAssertion(request.Context(), deviceHash, string(action), request)
	if err != nil {
		writePasskeyError(writer, a.logger, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"token": token, "expiresAt": expiresAt})
}

// passkeyAction reads ?action= and checks it against the actions the app
// can send, so only real ones reach the service.
func passkeyAction(request *http.Request) (truck.Action, bool) {
	return truck.ParseAction(request.URL.Query().Get("action"))
}

// passkeyCredentialBody makes sure the body is JSON and small enough, then
// puts it back for the WebAuthn library to read.
func passkeyCredentialBody(writer http.ResponseWriter, request *http.Request) bool {
	if !isJSON(request) {
		writeError(writer, http.StatusUnsupportedMediaType, "json_required")
		return false
	}
	body := http.MaxBytesReader(writer, request.Body, maxPasskeyBodyBytes)
	raw, err := io.ReadAll(body)
	if err != nil || !json.Valid(raw) {
		writeError(writer, http.StatusBadRequest, "bad_passkey")
		return false
	}
	request.Body = io.NopCloser(bytes.NewReader(raw))
	return true
}

// writePasskeyError turns a passkey failure into a non-401 answer, so a
// refused passkey never signs the app out. The token and assertion never
// reach the log.
func writePasskeyError(writer http.ResponseWriter, logger *slog.Logger, err error) {
	if appStoppedWaiting(logger, err) {
		return
	}
	status, code := passkeyErrorAnswer(err)
	if code != "passkey_unavailable" {
		logger.Warn("A passkey request failed", "answer", code, "error", err)
	}
	writeJSON(writer, status, errorAnswer{Error: code})
}

func passkeyErrorAnswer(err error) (int, string) {
	switch {
	case errors.Is(err, auth.ErrUnavailable):
		return http.StatusBadRequest, "passkey_unavailable"
	case errors.Is(err, auth.ErrNoPasskeys):
		return http.StatusConflict, "passkey_not_set_up"
	case errors.Is(err, auth.ErrNotFound):
		return http.StatusNotFound, "passkey_not_found"
	case errors.Is(err, auth.ErrRejected), errors.Is(err, auth.ErrExpired), errors.Is(err, auth.ErrInvalidToken):
		return http.StatusUnprocessableEntity, "passkey_rejected"
	case errors.Is(err, store.ErrUnavailable):
		return http.StatusServiceUnavailable, "storage_unavailable"
	default:
		return http.StatusInternalServerError, "passkey_rejected"
	}
}
