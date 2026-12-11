package server_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing/fstest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/go-webauthn/webauthn/protocol"

	"ram-connect/internal/auth"
	"ram-connect/internal/server"
	"ram-connect/internal/store"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

// fakePasskeyService answers from whatever the test sets and records the
// device hashes and actions it was asked about.
type fakePasskeyService struct {
	available bool
	origin    string

	registration      *protocol.CredentialCreation
	registrationError error
	registeredHashes  [][]byte

	finishRegistrationError error
	finishedRegistrations   [][]byte

	assertion       *protocol.CredentialAssertion
	assertionError  error
	begunAssertions []passkeyAssertion

	token                string
	expiresAt            time.Time
	finishAssertionError error
	finishedAssertions   []passkeyAssertion

	consumeError error
	consumed     []passkeyConsumption

	views        []auth.PasskeyView
	listError    error
	listedHashes [][]byte

	deleteError error
	deleted     []passkeyDeletion

	deleteForDeviceError error
	deletedForDevice     [][]byte
}

type passkeyAssertion struct {
	deviceHash []byte
	action     string
}

type passkeyConsumption struct {
	token      string
	deviceHash []byte
	action     string
}

type passkeyDeletion struct {
	deviceHash   []byte
	credentialID string
}

func (f *fakePasskeyService) Available() bool {
	return f.available
}

func (f *fakePasskeyService) Origin() string {
	return f.origin
}

func (f *fakePasskeyService) BeginRegistration(_ context.Context, deviceHash []byte) (*protocol.CredentialCreation, error) {
	f.registeredHashes = append(f.registeredHashes, deviceHash)
	return f.registration, f.registrationError
}

func (f *fakePasskeyService) FinishRegistration(_ context.Context, deviceHash []byte, _ *http.Request) error {
	f.finishedRegistrations = append(f.finishedRegistrations, deviceHash)
	return f.finishRegistrationError
}

func (f *fakePasskeyService) BeginAssertion(_ context.Context, deviceHash []byte, action string) (*protocol.CredentialAssertion, error) {
	f.begunAssertions = append(f.begunAssertions, passkeyAssertion{deviceHash: deviceHash, action: action})
	return f.assertion, f.assertionError
}

func (f *fakePasskeyService) FinishAssertion(_ context.Context, deviceHash []byte, action string, _ *http.Request) (string, time.Time, error) {
	f.finishedAssertions = append(f.finishedAssertions, passkeyAssertion{deviceHash: deviceHash, action: action})
	return f.token, f.expiresAt, f.finishAssertionError
}

func (f *fakePasskeyService) ConsumeToken(token string, deviceHash []byte, action string) error {
	f.consumed = append(f.consumed, passkeyConsumption{token: token, deviceHash: deviceHash, action: action})
	return f.consumeError
}

func (f *fakePasskeyService) List(_ context.Context, deviceHash []byte) ([]auth.PasskeyView, error) {
	f.listedHashes = append(f.listedHashes, deviceHash)
	return f.views, f.listError
}

func (f *fakePasskeyService) Delete(_ context.Context, deviceHash []byte, credentialID string) error {
	f.deleted = append(f.deleted, passkeyDeletion{deviceHash: deviceHash, credentialID: credentialID})
	return f.deleteError
}

func (f *fakePasskeyService) DeleteForDevice(_ context.Context, deviceHash []byte) error {
	f.deletedForDevice = append(f.deletedForDevice, deviceHash)
	return f.deleteForDeviceError
}

var _ = Describe("Passkeys", func() {
	var (
		ramSession *fakeRamSession
		ramTruck   *fakeTruck
		devices    *fakeDeviceStore
		passkeys   *fakePasskeyService
		logs       *bytes.Buffer
		handler    http.Handler
		cookie     *http.Cookie
		webFiles   fstest.MapFS
	)

	sendWith := func(cookie *http.Cookie, method, path, contentType, body string,
		headers map[string]string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		if contentType != "" {
			request.Header.Set("Content-Type", contentType)
		}
		for name, value := range headers {
			request.Header.Set(name, value)
		}
		if cookie != nil {
			request.AddCookie(cookie)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}

	send := func(method, path, contentType, body string) *httptest.ResponseRecorder {
		return sendWith(cookie, method, path, contentType, body, nil)
	}

	cookieFrom := func(recorder *httptest.ResponseRecorder) *http.Cookie {
		for _, cookie := range recorder.Result().Cookies() {
			if cookie.Name == "ram_connect_device" {
				return cookie
			}
		}
		return nil
	}

	signIn := func(headers map[string]string) *http.Cookie {
		recorder := sendWith(nil, http.MethodPost, "/api/session", "application/json", goodSignIn, headers)
		Expect(recorder.Code).To(Equal(http.StatusNoContent))
		return cookieFrom(recorder)
	}

	errorCode := func(recorder *httptest.ResponseRecorder) string {
		var answer struct {
			Error string `json:"error"`
		}
		Expect(json.Unmarshal(recorder.Body.Bytes(), &answer)).To(Succeed())
		return answer.Error
	}

	hashOf := func(cookie *http.Cookie) []byte {
		hash := sha256.Sum256([]byte(cookie.Value))
		return hash[:]
	}

	BeforeEach(func() {
		ramSession = &fakeRamSession{access: uconnect.Access{UID: "fake-uid"}}
		ramTruck = &fakeTruck{}
		devices = &fakeDeviceStore{Memory: store.NewMemory()}
		passkeys = &fakePasskeyService{available: true}
		logs = &bytes.Buffer{}
		webFiles = fstest.MapFS{"index.html": {Data: []byte("<h1>ram-connect</h1>")}}
		handler = server.New(ramSession, ramTruck, devices, passkeys, webFiles,
			slog.New(slog.NewTextHandler(logs, nil)))
		cookie = signIn(nil)
		ramSession.signedIn = nil
	})

	Describe("the device cookie", func() {
		It("is Secure when passkeys are available, even over plain HTTP", func() {
			Expect(cookie.Secure).To(BeTrue())
		})

		It("isn't Secure when passkeys are off and the request is plain HTTP", func() {
			passkeys.available = false
			handler = server.New(ramSession, ramTruck, devices, passkeys, webFiles,
				slog.New(slog.NewTextHandler(logs, nil)))

			Expect(signIn(nil).Secure).To(BeFalse())
		})

		It("keeps the HTTPS header fallback when passkeys are off", func() {
			passkeys.available = false
			handler = server.New(ramSession, ramTruck, devices, passkeys, webFiles,
				slog.New(slog.NewTextHandler(logs, nil)))

			secureCookie := signIn(map[string]string{"X-Forwarded-Proto": "https"})

			Expect(secureCookie.Secure).To(BeTrue())
		})
	})

	Describe("signing out", func() {
		It("forgets this device's passkeys before signing out", func() {
			recorder := send(http.MethodDelete, "/api/session", "", "")

			Expect(recorder.Code).To(Equal(http.StatusNoContent))
			Expect(passkeys.deletedForDevice).To(Equal([][]byte{hashOf(cookie)}))
			Expect(ramSession.signedOut).To(BeTrue())
			Expect(cookieFrom(recorder).MaxAge).To(BeNumerically("<", 0))
		})

		It("still signs out when forgetting the passkeys fails", func() {
			passkeys.deleteForDeviceError = errors.New("fake passkey store trouble")

			recorder := send(http.MethodDelete, "/api/session", "", "")

			Expect(recorder.Code).To(Equal(http.StatusNoContent))
			Expect(ramSession.signedOut).To(BeTrue())
			Expect(logs.String()).To(ContainSubstring("Couldn't forget the device's passkeys"))
			Expect(logs.String()).To(ContainSubstring("fake passkey store trouble"))
		})

		It("doesn't ask for passkeys when they're off", func() {
			passkeys.available = false

			recorder := send(http.MethodDelete, "/api/session", "", "")

			Expect(recorder.Code).To(Equal(http.StatusNoContent))
			Expect(passkeys.deletedForDevice).To(BeEmpty())
			Expect(ramSession.signedOut).To(BeTrue())
		})
	})

	Describe("listing passkeys", func() {
		It("gives this device's passkeys, without their credentials", func() {
			passkeys.views = []auth.PasskeyView{{
				ID:        "fake-id",
				Name:      "This device",
				CreatedAt: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC),
			}}
			passkeys.origin = "https://example.test"

			recorder := send(http.MethodGet, "/api/passkeys", "", "")

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(MatchJSON(`{"passkeys": [{"id": "fake-id", "name": "This device",
				"createdAt": "2026-12-09T10:00:00Z"}], "available": true, "origin": "https://example.test"}`))
			Expect(passkeys.listedHashes).To(Equal([][]byte{hashOf(cookie)}))
		})

		It("gives an empty list when passkeys are off", func() {
			passkeys.available = false

			recorder := send(http.MethodGet, "/api/passkeys", "", "")

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(MatchJSON(`{"passkeys": [], "available": false}`))
		})

		It("gives an empty list when there's no passkey service at all", func() {
			handler = server.New(ramSession, ramTruck, devices, nil, webFiles,
				slog.New(slog.NewTextHandler(logs, nil)))

			recorder := send(http.MethodGet, "/api/passkeys", "", "")

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(MatchJSON(`{"passkeys": [], "available": false}`))
		})

		It("gives an empty list when the service says it's unavailable while listing", func() {
			passkeys.listError = auth.ErrUnavailable

			recorder := send(http.MethodGet, "/api/passkeys", "", "")

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(MatchJSON(`{"passkeys": [], "available": false}`))
		})

		It("gives an empty list when the device has no passkeys", func() {
			passkeys.views = nil

			recorder := send(http.MethodGet, "/api/passkeys", "", "")

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(MatchJSON(`{"passkeys": [], "available": true}`))
		})

		DescribeTable("maps a listing failure",
			func(err error, wantedStatus int, wantedCode string) {
				passkeys.listError = err

				recorder := send(http.MethodGet, "/api/passkeys", "", "")

				Expect(recorder.Code).To(Equal(wantedStatus))
				Expect(errorCode(recorder)).To(Equal(wantedCode))
			},
			Entry("the store is unavailable", fmt.Errorf("reading the device's passkeys: %w", store.ErrUnavailable),
				http.StatusServiceUnavailable, "storage_unavailable"),
			Entry("something unexpected", errors.New("the passkey store broke"),
				http.StatusInternalServerError, "passkey_rejected"),
		)

		It("says nothing when the browser stopped waiting", func() {
			passkeys.listError = fmt.Errorf("reading the device's passkeys: %w", context.Canceled)

			recorder := send(http.MethodGet, "/api/passkeys", "", "")

			Expect(recorder.Body.String()).To(BeEmpty())
		})
	})

	Describe("registering a passkey", func() {
		BeforeEach(func() {
			passkeys.registration = &protocol.CredentialCreation{
				Response: protocol.PublicKeyCredentialCreationOptions{Challenge: []byte("fake-challenge")},
			}
		})

		It("starts registration for the signed-in device", func() {
			recorder := send(http.MethodPost, "/api/passkeys/options", "application/json", `{}`)

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(ContainSubstring(`"publicKey"`))
			Expect(passkeys.registeredHashes).To(Equal([][]byte{hashOf(cookie)}))
		})

		It("keeps the passkey the browser made", func() {
			recorder := send(http.MethodPost, "/api/passkeys", "application/json", `{"id": "fake-credential"}`)

			Expect(recorder.Code).To(Equal(http.StatusNoContent))
			Expect(passkeys.finishedRegistrations).To(Equal([][]byte{hashOf(cookie)}))
		})

		It("refuses a body that isn't JSON", func() {
			recorder := send(http.MethodPost, "/api/passkeys", "text/plain", `{"id": "fake-credential"}`)

			Expect(recorder.Code).To(Equal(http.StatusUnsupportedMediaType))
			Expect(errorCode(recorder)).To(Equal("json_required"))
			Expect(passkeys.finishedRegistrations).To(BeEmpty())
		})

		It("refuses a body that isn't passkey JSON", func() {
			recorder := send(http.MethodPost, "/api/passkeys", "application/json", `{"id":`)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorCode(recorder)).To(Equal("bad_passkey"))
			Expect(passkeys.finishedRegistrations).To(BeEmpty())
		})

		It("refuses a body too big to be a passkey", func() {
			recorder := send(http.MethodPost, "/api/passkeys", "application/json",
				`{"id": "`+strings.Repeat("a", 20_000)+`"}`)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorCode(recorder)).To(Equal("bad_passkey"))
			Expect(passkeys.finishedRegistrations).To(BeEmpty())
		})

		It("answers passkey_unavailable when there's no service", func() {
			handler = server.New(ramSession, ramTruck, devices, nil, webFiles,
				slog.New(slog.NewTextHandler(logs, nil)))

			recorder := send(http.MethodPost, "/api/passkeys/options", "application/json", `{}`)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorCode(recorder)).To(Equal("passkey_unavailable"))
		})

		It("answers passkey_unavailable when there's no service to finish with", func() {
			handler = server.New(ramSession, ramTruck, devices, nil, webFiles,
				slog.New(slog.NewTextHandler(logs, nil)))

			recorder := send(http.MethodPost, "/api/passkeys", "application/json", `{"id": "fake-credential"}`)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorCode(recorder)).To(Equal("passkey_unavailable"))
		})

		DescribeTable("maps a refused registration finish",
			func(err error, wantedStatus int, wantedCode string) {
				passkeys.finishRegistrationError = err

				recorder := send(http.MethodPost, "/api/passkeys", "application/json", `{"id": "fake-credential"}`)

				Expect(recorder.Code).To(Equal(wantedStatus))
				Expect(errorCode(recorder)).To(Equal(wantedCode))
			},
			Entry("rejected", auth.ErrRejected, http.StatusUnprocessableEntity, "passkey_rejected"),
			Entry("expired", auth.ErrExpired, http.StatusUnprocessableEntity, "passkey_rejected"),
			Entry("no passkeys", auth.ErrNoPasskeys, http.StatusConflict, "passkey_not_set_up"),
		)

		DescribeTable("maps a refused registration",
			func(err error, wantedStatus int, wantedCode string) {
				passkeys.registrationError = err

				recorder := send(http.MethodPost, "/api/passkeys/options", "application/json", `{}`)

				Expect(recorder.Code).To(Equal(wantedStatus))
				Expect(errorCode(recorder)).To(Equal(wantedCode))
			},
			Entry("unavailable", auth.ErrUnavailable, http.StatusBadRequest, "passkey_unavailable"),
			Entry("rejected", auth.ErrRejected, http.StatusUnprocessableEntity, "passkey_rejected"),
		)
	})

	Describe("removing a passkey", func() {
		It("forgets the one named, for this device", func() {
			recorder := send(http.MethodDelete, "/api/passkeys/fake-id", "", "")

			Expect(recorder.Code).To(Equal(http.StatusNoContent))
			Expect(passkeys.deleted).To(Equal([]passkeyDeletion{{
				deviceHash: hashOf(cookie), credentialID: "fake-id",
			}}))
		})

		It("answers passkey_not_found when the device doesn't have it", func() {
			passkeys.deleteError = auth.ErrNotFound

			recorder := send(http.MethodDelete, "/api/passkeys/fake-id", "", "")

			Expect(recorder.Code).To(Equal(http.StatusNotFound))
			Expect(errorCode(recorder)).To(Equal("passkey_not_found"))
		})

		It("answers passkey_unavailable when there's no service", func() {
			handler = server.New(ramSession, ramTruck, devices, nil, webFiles,
				slog.New(slog.NewTextHandler(logs, nil)))

			recorder := send(http.MethodDelete, "/api/passkeys/fake-id", "", "")

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorCode(recorder)).To(Equal("passkey_unavailable"))
		})
	})

	Describe("approving a command with a passkey", func() {
		BeforeEach(func() {
			passkeys.assertion = &protocol.CredentialAssertion{
				Response: protocol.PublicKeyCredentialRequestOptions{Challenge: []byte("fake-challenge")},
			}
			passkeys.token = "fake-approval-token"
			passkeys.expiresAt = time.Date(2026, 12, 9, 10, 1, 0, 0, time.UTC)
		})

		It("starts an assertion for an action the app can send", func() {
			recorder := send(http.MethodPost, "/api/passkeys/assert/options?action=lock", "application/json", `{}`)

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(ContainSubstring(`"publicKey"`))
			Expect(passkeys.begunAssertions).To(Equal([]passkeyAssertion{{
				deviceHash: hashOf(cookie), action: "lock",
			}}))
		})

		It("refuses an action the app can't send", func() {
			recorder := send(http.MethodPost, "/api/passkeys/assert/options?action=ROCLRPERSDATA",
				"application/json", `{}`)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorCode(recorder)).To(Equal("bad_action"))
			Expect(passkeys.begunAssertions).To(BeEmpty())
		})

		It("finishes the assertion and gives a short-lived token", func() {
			recorder := send(http.MethodPost, "/api/passkeys/assert?action=unlock",
				"application/json", `{"id": "fake-credential"}`)

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(MatchJSON(
				`{"token": "fake-approval-token", "expiresAt": "2026-12-09T10:01:00Z"}`))
			Expect(passkeys.finishedAssertions).To(Equal([]passkeyAssertion{{
				deviceHash: hashOf(cookie), action: "unlock",
			}}))
			Expect(logs.String()).NotTo(ContainSubstring("fake-approval-token"))
		})

		It("refuses an action the app can't send before reading the answer", func() {
			recorder := send(http.MethodPost, "/api/passkeys/assert?action=ROCLRPERSDATA",
				"application/json", `{"id": "fake-credential"}`)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorCode(recorder)).To(Equal("bad_action"))
			Expect(passkeys.finishedAssertions).To(BeEmpty())
		})

		It("answers passkey_not_set_up when the device has no passkeys", func() {
			passkeys.assertionError = auth.ErrNoPasskeys

			recorder := send(http.MethodPost, "/api/passkeys/assert/options?action=lock", "application/json", `{}`)

			Expect(recorder.Code).To(Equal(http.StatusConflict))
			Expect(errorCode(recorder)).To(Equal("passkey_not_set_up"))
		})

		It("refuses to start an assertion with no action", func() {
			recorder := send(http.MethodPost, "/api/passkeys/assert/options", "application/json", `{}`)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorCode(recorder)).To(Equal("bad_action"))
			Expect(passkeys.begunAssertions).To(BeEmpty())
		})

		It("answers passkey_unavailable when there's no service for options", func() {
			handler = server.New(ramSession, ramTruck, devices, nil, webFiles,
				slog.New(slog.NewTextHandler(logs, nil)))

			recorder := send(http.MethodPost, "/api/passkeys/assert/options?action=lock", "application/json", `{}`)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorCode(recorder)).To(Equal("passkey_unavailable"))
		})

		It("refuses to finish an assertion with no action", func() {
			recorder := send(http.MethodPost, "/api/passkeys/assert",
				"application/json", `{"id": "fake-credential"}`)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorCode(recorder)).To(Equal("bad_action"))
			Expect(passkeys.finishedAssertions).To(BeEmpty())
		})

		It("refuses a finish body that isn't JSON", func() {
			recorder := send(http.MethodPost, "/api/passkeys/assert?action=lock",
				"text/plain", `{"id": "fake-credential"}`)

			Expect(recorder.Code).To(Equal(http.StatusUnsupportedMediaType))
			Expect(errorCode(recorder)).To(Equal("json_required"))
			Expect(passkeys.finishedAssertions).To(BeEmpty())
		})

		It("answers passkey_unavailable when there's no service to finish with", func() {
			handler = server.New(ramSession, ramTruck, devices, nil, webFiles,
				slog.New(slog.NewTextHandler(logs, nil)))

			recorder := send(http.MethodPost, "/api/passkeys/assert?action=lock",
				"application/json", `{"id": "fake-credential"}`)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorCode(recorder)).To(Equal("passkey_unavailable"))
		})

		DescribeTable("maps a refused assertion",
			func(err error, wantedStatus int, wantedCode string) {
				passkeys.finishAssertionError = err

				recorder := send(http.MethodPost, "/api/passkeys/assert?action=lock",
					"application/json", `{"id": "fake-credential"}`)

				Expect(recorder.Code).To(Equal(wantedStatus))
				Expect(errorCode(recorder)).To(Equal(wantedCode))
			},
			Entry("rejected", auth.ErrRejected, http.StatusUnprocessableEntity, "passkey_rejected"),
			Entry("expired", auth.ErrExpired, http.StatusUnprocessableEntity, "passkey_rejected"),
			Entry("invalid token", auth.ErrInvalidToken, http.StatusUnprocessableEntity, "passkey_rejected"),
			Entry("not found", auth.ErrNotFound, http.StatusNotFound, "passkey_not_found"),
			Entry("no passkeys", auth.ErrNoPasskeys, http.StatusConflict, "passkey_not_set_up"),
		)
	})

	Describe("sending a command with a passkey token", func() {
		It("spends the token for this device and action, then sends with the saved PIN", func() {
			recorder := send(http.MethodPost, "/api/truck/commands", "application/json",
				`{"action": "lock", "passkeyToken": "fake-approval-token"}`)

			Expect(recorder.Code).To(Equal(http.StatusAccepted))
			Expect(recorder.Body.String()).To(MatchJSON(`{"commandId": "fake-command-id"}`))
			Expect(passkeys.consumed).To(Equal([]passkeyConsumption{{
				token: "fake-approval-token", deviceHash: hashOf(cookie), action: "lock",
			}}))
			Expect(ramTruck.sent).To(Equal([]truck.Action{truck.Lock}))
			Expect(ramTruck.sentWithPIN).To(BeEmpty())
			Expect(logs.String()).NotTo(ContainSubstring("fake-approval-token"))
		})

		DescribeTable("turns down a token that doesn't stand",
			func(err error, wantedStatus int, wantedCode string) {
				passkeys.consumeError = err

				recorder := send(http.MethodPost, "/api/truck/commands", "application/json",
					`{"action": "lock", "passkeyToken": "fake-approval-token"}`)

				Expect(recorder.Code).To(Equal(wantedStatus))
				Expect(errorCode(recorder)).To(Equal(wantedCode))
				Expect(ramTruck.sent).To(BeEmpty())
				Expect(logs.String()).NotTo(ContainSubstring("fake-approval-token"))
			},
			Entry("invalid", auth.ErrInvalidToken, http.StatusUnprocessableEntity, "passkey_rejected"),
			Entry("expired", auth.ErrExpired, http.StatusUnprocessableEntity, "passkey_rejected"),
			Entry("rejected", auth.ErrRejected, http.StatusUnprocessableEntity, "passkey_rejected"),
			Entry("unavailable", auth.ErrUnavailable, http.StatusBadRequest, "passkey_unavailable"),
			Entry("no passkeys", auth.ErrNoPasskeys, http.StatusConflict, "passkey_not_set_up"),
			Entry("not found", auth.ErrNotFound, http.StatusNotFound, "passkey_not_found"),
			Entry("store unavailable", fmt.Errorf("spending the token: %w", store.ErrUnavailable),
				http.StatusServiceUnavailable, "storage_unavailable"),
		)

		It("answers passkey_unavailable when there's no service", func() {
			handler = server.New(ramSession, ramTruck, devices, nil, webFiles,
				slog.New(slog.NewTextHandler(logs, nil)))

			recorder := send(http.MethodPost, "/api/truck/commands", "application/json",
				`{"action": "lock", "passkeyToken": "fake-approval-token"}`)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorCode(recorder)).To(Equal("passkey_unavailable"))
			Expect(ramTruck.sent).To(BeEmpty())
		})

		It("still says pin_required when the Ram session has no saved PIN", func() {
			ramTruck.sendError = uconnect.ErrPINRequired

			recorder := send(http.MethodPost, "/api/truck/commands", "application/json",
				`{"action": "lock", "passkeyToken": "fake-approval-token"}`)

			Expect(recorder.Code).To(Equal(http.StatusConflict))
			Expect(errorCode(recorder)).To(Equal("pin_required"))
		})

		It("still sends a command without a token, as before", func() {
			recorder := send(http.MethodPost, "/api/truck/commands", "application/json", `{"action": "honk"}`)

			Expect(recorder.Code).To(Equal(http.StatusAccepted))
			Expect(ramTruck.sent).To(Equal([]truck.Action{truck.Honk}))
			Expect(passkeys.consumed).To(BeEmpty())
		})

		It("ignores a malformed PIN when a token is present", func() {
			recorder := send(http.MethodPost, "/api/truck/commands", "application/json",
				`{"action": "lock", "pin": "not-a-pin", "passkeyToken": "fake-approval-token"}`)

			Expect(recorder.Code).To(Equal(http.StatusAccepted))
			Expect(passkeys.consumed).To(HaveLen(1))
			Expect(ramTruck.sent).To(Equal([]truck.Action{truck.Lock}))
			Expect(ramTruck.sentWithPIN).To(BeEmpty())
		})

		It("uses a typed PIN when no token is present", func() {
			recorder := send(http.MethodPost, "/api/truck/commands", "application/json",
				`{"action": "start", "pin": "1234"}`)

			Expect(recorder.Code).To(Equal(http.StatusAccepted))
			Expect(ramTruck.sentWithPIN).To(Equal([]sentCommandPIN{{action: truck.Start, pin: "1234"}}))
			Expect(passkeys.consumed).To(BeEmpty())
		})
	})
})
