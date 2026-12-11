package server_test

import (
	"bytes"
	"context"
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

	"ram-connect/internal/server"
	"ram-connect/internal/store"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

func (f *fakeTruck) Activity(context.Context) (truck.Activity, error) {
	return f.activity, f.activityError
}

var _ = Describe("The recent activity list", func() {
	var (
		ramTruck     *fakeTruck
		logs         *bytes.Buffer
		handler      http.Handler
		deviceCookie *http.Cookie
		sentAt       time.Time
	)

	BeforeEach(func() {
		ramTruck = &fakeTruck{}
		logs = &bytes.Buffer{}
		devices := &fakeDeviceStore{Memory: store.NewMemory()}
		webFiles := fstest.MapFS{"index.html": {Data: []byte("<h1>ram-connect</h1>")}}
		handler = server.New(&fakeRamSession{}, ramTruck, devices, nil, webFiles,
			slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))

		signIn := httptest.NewRequest(http.MethodPost, "/api/session", strings.NewReader(goodSignIn))
		signIn.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, signIn)
		Expect(recorder.Result().Cookies()).NotTo(BeEmpty())
		deviceCookie = recorder.Result().Cookies()[0]
		sentAt = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	})

	askWith := func(cookie *http.Cookie) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, "/api/truck/activity", nil)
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

	It("lists what happened, newest first", func() {
		ramTruck.activity = truck.Activity{Items: []truck.ActivityItem{
			{Time: sentAt, Action: truck.Vent, Kind: "S12_RO_ACV_FAILED_SOC", Outcome: truck.OutcomeFailed,
				Reason: "ERR_ACV_SOC", Sender: truck.SenderApp},
			{Time: sentAt.Add(-time.Hour), Kind: "FAKE_TRUCK_NOTE", Outcome: truck.OutcomeNote},
		}}

		recorder := askWith(deviceCookie)

		Expect(recorder.Code).To(Equal(http.StatusOK))
		Expect(recorder.Body.String()).To(MatchJSON(`{"ramMissing": false, "items": [
			{"time": "2026-12-08T12:00:00Z", "action": "vent", "kind": "S12_RO_ACV_FAILED_SOC",
			 "outcome": "failed", "reason": "ERR_ACV_SOC", "sender": "app"},
			{"time": "2026-12-08T11:00:00Z", "kind": "FAKE_TRUCK_NOTE", "outcome": "note"}]}`))
	})

	It("still lists the commands sent from here when Ram held back its notifications, and logs why", func() {
		ramTruck.activity = truck.Activity{
			Items:          []truck.ActivityItem{{Time: sentAt, Action: truck.Lock, Outcome: truck.OutcomeUnknown, Sender: truck.SenderApp}},
			RamMissing:     true,
			MissingBecause: fmt.Errorf("reading the notifications: %w", &uconnect.HTTPError{StatusCode: http.StatusBadGateway}),
		}

		recorder := askWith(deviceCookie)

		Expect(recorder.Code).To(Equal(http.StatusOK))
		Expect(answerOf(recorder)).To(HaveKeyWithValue("ramMissing", true))
		Expect(answerOf(recorder)["items"]).To(HaveLen(1))
		Expect(logs.String()).To(ContainSubstring(`msg="Ram held back the truck's notifications`))
		Expect(logs.String()).To(ContainSubstring("HTTP 502"))
	})

	It("sends the app to sign in again when that's why Ram held back its notifications", func() {
		ramTruck.activity = truck.Activity{Items: []truck.ActivityItem{}, RamMissing: true, MissingBecause: uconnect.ErrSessionExpired}

		recorder := askWith(deviceCookie)

		Expect(recorder.Code).To(Equal(http.StatusUnauthorized))
		Expect(recorder.Body.String()).To(MatchJSON(`{"error": "session_expired"}`))
	})

	It("answers nothing when the browser stopped waiting for Ram", func() {
		ramTruck.activity = truck.Activity{Items: []truck.ActivityItem{}, RamMissing: true,
			MissingBecause: fmt.Errorf("reading the notifications: %w", context.Canceled)}

		recorder := askWith(deviceCookie)

		Expect(recorder.Body.String()).To(BeEmpty())
		Expect(logs.String()).NotTo(ContainSubstring("level=WARN"))
		Expect(strings.Count(logs.String(), "The app stopped waiting")).To(Equal(1))
	})

	It("reports trouble reading the list like any other request", func() {
		ramTruck.activityError = fmt.Errorf("reading the command log: %w", store.ErrUnavailable)

		recorder := askWith(deviceCookie)

		Expect(recorder.Code).To(Equal(http.StatusServiceUnavailable))
		Expect(recorder.Body.String()).To(MatchJSON(`{"error": "storage_unavailable"}`))
	})

	It("needs the device cookie", func() {
		ramTruck.activityError = errors.New("never asked")

		recorder := askWith(nil)

		Expect(recorder.Code).To(Equal(http.StatusUnauthorized))
	})
})
