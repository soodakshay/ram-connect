package server_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing/fstest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-remote/internal/server"
	"ram-remote/internal/store"
	"ram-remote/internal/truck"
	"ram-remote/internal/uconnect"
)

func (f *fakeTruck) Battery(context.Context) (truck.BatteryReport, error) {
	return f.battery, f.batteryError
}

var _ = Describe("The battery", func() {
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
		webFiles := fstest.MapFS{"index.html": {Data: []byte("<h1>ram-remote</h1>")}}
		handler = server.New(&fakeRamSession{}, ramTruck, devices, nil, webFiles, slog.New(slog.NewTextHandler(logs, nil)))

		signIn := httptest.NewRequest(http.MethodPost, "/api/session", strings.NewReader(goodSignIn))
		signIn.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, signIn)
		Expect(recorder.Result().Cookies()).NotTo(BeEmpty())
		deviceCookie = recorder.Result().Cookies()[0]
	})

	askWith := func(cookie *http.Cookie) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, "/api/truck/battery", nil)
		if cookie != nil {
			request.AddCookie(cookie)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}

	It("gives the month's readings and what they add up to", func() {
		charge, volts, chargePerDay := 55.0, 12.4, -3.5
		reading := store.BatteryReading{ReportedAt: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC), Charge: &charge, Volts: &volts}
		ramTruck.battery = truck.BatteryReport{
			Readings: []store.BatteryReading{reading}, Latest: &reading,
			Trend: truck.BatteryFalling, ChargePerDay: &chargePerDay, Level: truck.BatteryLow, LowChargeBelow: 65,
		}

		recorder := askWith(deviceCookie)

		Expect(recorder.Code).To(Equal(http.StatusOK))
		Expect(recorder.Body.String()).To(MatchJSON(`{
			"readings": [{"reportedAt": "2026-12-08T12:00:00Z", "charge": 55, "volts": 12.4}],
			"latest": {"reportedAt": "2026-12-08T12:00:00Z", "charge": 55, "volts": 12.4},
			"trend": "falling", "chargePerDay": -3.5, "level": "low", "lowChargeBelow": 65
		}`))
	})

	It("gives an empty list before there are readings", func() {
		ramTruck.battery = truck.BatteryReport{Readings: []store.BatteryReading{}, LowChargeBelow: 65}

		recorder := askWith(deviceCookie)

		Expect(recorder.Code).To(Equal(http.StatusOK))
		Expect(recorder.Body.String()).To(MatchJSON(`{"readings": [], "lowChargeBelow": 65}`))
	})

	It("needs the device cookie", func() {
		recorder := askWith(nil)

		Expect(recorder.Code).To(Equal(http.StatusUnauthorized))
	})

	DescribeTable("says why there are no readings",
		func(err error, wantedStatus int, wantedCode string) {
			ramTruck.batteryError = err

			recorder := askWith(deviceCookie)

			Expect(recorder.Code).To(Equal(wantedStatus))
			Expect(recorder.Body.String()).To(ContainSubstring(`"error":"` + wantedCode + `"`))
		},
		Entry("the session ran out", uconnect.ErrSessionExpired, http.StatusUnauthorized, "session_expired"),
		Entry("the database is down", fmt.Errorf("reading the battery readings: %w", store.ErrUnavailable),
			http.StatusServiceUnavailable, "storage_unavailable"),
	)
})
