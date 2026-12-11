package server_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing/fstest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/server"
	"ram-connect/internal/store"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

var _ = Describe("Setting the Ram PIN", func() {
	var (
		ramSession *fakeRamSession
		ramTruck   *fakeTruck
		logs       *bytes.Buffer
		handler    http.Handler
		cookie     *http.Cookie
	)

	send := func(contentType, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPut, "/api/session/pin", strings.NewReader(body))
		if contentType != "" {
			request.Header.Set("Content-Type", contentType)
		}
		if cookie != nil {
			request.AddCookie(cookie)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}

	answerOf := func(recorder *httptest.ResponseRecorder) map[string]any {
		var answer map[string]any
		Expect(json.Unmarshal(recorder.Body.Bytes(), &answer)).To(Succeed())
		return answer
	}

	BeforeEach(func() {
		ramSession = &fakeRamSession{access: uconnect.Access{UID: "fake-uid"}}
		ramTruck = &fakeTruck{}
		logs = &bytes.Buffer{}
		webFiles := fstest.MapFS{"index.html": {Data: []byte("<h1>ram-connect</h1>")}}
		handler = server.New(ramSession, ramTruck, &fakeDeviceStore{Memory: store.NewMemory()}, nil, webFiles,
			slog.New(slog.NewTextHandler(logs, nil)))

		signIn := httptest.NewRequest(http.MethodPost, "/api/session",
			strings.NewReader(`{"email": "driver@example.com", "password": "fake-password"}`))
		signIn.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, signIn)
		cookie = recorder.Result().Cookies()[0]
	})

	It("checks and keeps the PIN, answering 204", func() {
		recorder := send("application/json", `{"pin": "1234"}`)

		Expect(recorder.Code).To(Equal(http.StatusNoContent))
		Expect(ramTruck.pinsSet).To(Equal([]string{"1234"}))
	})

	It("needs the device cookie", func() {
		cookie = nil

		recorder := send("application/json", `{"pin": "1234"}`)

		Expect(recorder.Code).To(Equal(http.StatusUnauthorized))
		Expect(ramTruck.pinsSet).To(BeEmpty())
	})

	It("refuses anything that isn't JSON, so other sites can't post a PIN", func() {
		recorder := send("application/x-www-form-urlencoded", "pin=1234")

		Expect(recorder.Code).To(Equal(http.StatusUnsupportedMediaType))
		Expect(answerOf(recorder)).To(Equal(map[string]any{"error": "json_required"}))
		Expect(ramTruck.pinsSet).To(BeEmpty())
	})

	DescribeTable("refusing a body that isn't a PIN without asking Ram",
		func(body, wantedCode string) {
			recorder := send("application/json", body)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(answerOf(recorder)).To(Equal(map[string]any{"error": wantedCode}))
			Expect(ramTruck.pinsSet).To(BeEmpty())
		},
		Entry("broken JSON", `{"pin":`, "bad_request"),
		Entry("a body too big to be a PIN", `{"pin": "`+strings.Repeat("1", 300)+`"}`, "bad_request"),
		Entry("no PIN", `{}`, "invalid_pin"),
		Entry("three digits", `{"pin": "123"}`, "invalid_pin"),
		Entry("five digits", `{"pin": "12345"}`, "invalid_pin"),
		Entry("letters", `{"pin": "12a4"}`, "invalid_pin"),
	)

	It("answers 422 pin_rejected, not 401, when Ram turns it down, and never logs it", func() {
		ramTruck.setPINError = fmt.Errorf("checking the PIN: %w: %w", uconnect.ErrPINRejected, &uconnect.HTTPError{StatusCode: 403})

		recorder := send("application/json", `{"pin": "9876"}`)

		Expect(recorder.Code).To(Equal(http.StatusUnprocessableEntity))
		Expect(answerOf(recorder)).To(Equal(map[string]any{"error": "pin_rejected"}))
		Expect(logs.String()).NotTo(ContainSubstring("9876"))
	})

	It("answers 429 pin_attempts after too many wrong PINs", func() {
		ramTruck.setPINError = truck.ErrPINAttempts

		recorder := send("application/json", `{"pin": "1234"}`)

		Expect(recorder.Code).To(Equal(http.StatusTooManyRequests))
		Expect(answerOf(recorder)).To(Equal(map[string]any{"error": "pin_attempts"}))
	})

	It("answers like any Ram trouble when Ram can't be reached", func() {
		ramTruck.setPINError = errors.New("checking the PIN: connection refused")

		recorder := send("application/json", `{"pin": "1234"}`)

		Expect(recorder.Code).To(Equal(http.StatusBadGateway))
		Expect(answerOf(recorder)).To(Equal(map[string]any{"error": "ram_unavailable"}))
	})

	It("sends the app to sign in again when the session ran out", func() {
		ramTruck.setPINError = uconnect.ErrSessionExpired

		recorder := send("application/json", `{"pin": "1234"}`)

		Expect(recorder.Code).To(Equal(http.StatusUnauthorized))
		Expect(answerOf(recorder)).To(Equal(map[string]any{"error": "session_expired"}))
	})
})
