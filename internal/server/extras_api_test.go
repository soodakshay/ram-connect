package server_test

import (
	"bytes"
	"context"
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

func (f *fakeTruck) Extras(context.Context) (truck.Extras, error) {
	f.extrasAsked++
	return f.extras, f.extrasError
}

var _ = Describe("The truck's extras", func() {
	var (
		ramTruck     *fakeTruck
		logs         *bytes.Buffer
		handler      http.Handler
		deviceCookie *http.Cookie
	)

	BeforeEach(func() {
		ramTruck = &fakeTruck{}
		logs = &bytes.Buffer{}
		devices := &fakeDeviceStore{Memory: store.NewMemory()}
		webFiles := fstest.MapFS{"index.html": {Data: []byte("<h1>ram-connect</h1>")}}
		handler = server.New(&fakeRamSession{}, ramTruck, devices, nil, webFiles, slog.New(slog.NewTextHandler(logs, nil)))

		signIn := httptest.NewRequest(http.MethodPost, "/api/session", strings.NewReader(goodSignIn))
		signIn.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, signIn)
		Expect(recorder.Result().Cookies()).NotTo(BeEmpty())
		deviceCookie = recorder.Result().Cookies()[0]
	})

	askWith := func(cookie *http.Cookie) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, "/api/truck/extras", nil)
		if cookie != nil {
			request.AddCookie(cookie)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}

	It("gives the recalls, the alarm, tracking and the health report, without the reasons for anything left out", func() {
		checkEngineLit := true
		reportedAt := time.Date(2026, 12, 8, 14, 30, 0, 0, time.UTC)
		ramTruck.extras = truck.Extras{
			Recalls: &truck.Recalls{
				Open: []uconnect.Recall{{
					ID: "Z99", RecallNumber: "2026-000", Kind: "Safety Recall", Title: "Fake rear camera",
					StartedOn: &reportedAt, Status: "INCOMPLETE", Dismissed: true,
				}},
				Fixed: []uconnect.Recall{},
			},
			Alarm:        &uconnect.TheftAlarm{AlertsPaused: true, PausedFor: "TWOHOURS"},
			Tracking:     &uconnect.StolenVehicleTracking{Active: false},
			HealthReport: &uconnect.HealthReport{CheckEngineLight: &checkEngineLit, ReportedAt: &reportedAt},
			LeftOut:      []truck.LeftOutPart{{Part: "recalls", Err: errors.New("reading recalls: HTTP 502")}},
		}

		recorder := askWith(deviceCookie)

		Expect(recorder.Code).To(Equal(http.StatusOK))
		Expect(recorder.Body.String()).To(MatchJSON(`{
			"recalls": {
				"open": [{"id": "Z99", "recallNumber": "2026-000", "kind": "Safety Recall", "title": "Fake rear camera",
				          "startedOn": "2026-12-08T14:30:00Z", "status": "INCOMPLETE", "dismissed": true}],
				"fixed": []
			},
			"alarm": {"alertsPaused": true, "pausedFor": "TWOHOURS"},
			"tracking": {"active": false},
			"healthReport": {"checkEngineLight": true, "reportedAt": "2026-12-08T14:30:00Z"}
		}`))
	})

	It("logs each part Ram just left out, and why", func() {
		ramTruck.extras = truck.Extras{LeftOut: []truck.LeftOutPart{
			{Part: "recalls", Err: errors.New("reading recalls: HTTP 502")},
			{Part: "tracking", Err: uconnect.ErrNotOffered},
		}}

		recorder := askWith(deviceCookie)

		Expect(recorder.Code).To(Equal(http.StatusOK))
		Expect(recorder.Body.String()).To(MatchJSON(`{}`))
		Expect(logs.String()).To(ContainSubstring(`level=INFO msg="Ram left a part out of the truck's extras" part=recalls error="reading recalls: HTTP 502"`))
		Expect(logs.String()).To(ContainSubstring(`part=tracking error="ram doesn't offer this for the truck"`))
	})

	It("reports Ram's trouble the usual way when no part could be read", func() {
		ramTruck.extrasError = fmt.Errorf("reading the theft alarm: %w", &uconnect.HTTPError{StatusCode: http.StatusBadGateway})

		recorder := askWith(deviceCookie)

		Expect(recorder.Code).To(Equal(http.StatusBadGateway))
		Expect(recorder.Body.String()).To(MatchJSON(`{"error": "ram_trouble", "ramStatus": 502}`))
	})

	It("needs the device cookie, without asking Ram", func() {
		recorder := askWith(nil)

		Expect(recorder.Code).To(Equal(http.StatusUnauthorized))
		Expect(ramTruck.extrasAsked).To(BeZero())
	})
})
