package server_test

import (
	"bytes"
	"context"
	"encoding/json"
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

func (f *fakeTruck) Battery(_ context.Context, view truck.BatteryView) (truck.BatteryReport, error) {
	f.batteryView = view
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
		webFiles := fstest.MapFS{"index.html": {Data: []byte("<h1>ram-connect</h1>")}}
		handler = server.New(&fakeRamSession{}, ramTruck, devices, nil, webFiles, slog.New(slog.NewTextHandler(logs, nil)))

		signIn := httptest.NewRequest(http.MethodPost, "/api/session", strings.NewReader(goodSignIn))
		signIn.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, signIn)
		Expect(recorder.Result().Cookies()).NotTo(BeEmpty())
		deviceCookie = recorder.Result().Cookies()[0]
	})

	askFor := func(query string, cookie *http.Cookie) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, "/api/truck/battery"+query, nil)
		if cookie != nil {
			request.AddCookie(cookie)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
	askWith := func(cookie *http.Cookie) *httptest.ResponseRecorder { return askFor("", cookie) }
	errorIn := func(recorder *httptest.ResponseRecorder) string {
		var answer struct{ Error string }
		Expect(json.Unmarshal(recorder.Body.Bytes(), &answer)).To(Succeed())
		return answer.Error
	}

	It("gives the month's readings and what they add up to", func() {
		charge, volts, chargePerDay := 55.0, 12.4, -3.5
		reading := store.BatteryReading{ReportedAt: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC), Charge: &charge, Volts: &volts}
		ramTruck.battery = truck.BatteryReport{
			Days: 30, Readings: []store.BatteryReading{reading}, Latest: &reading,
			Trend: truck.BatteryFalling, ChargePerDay: &chargePerDay, Level: truck.BatteryLow, LowChargeBelow: 65,
		}

		recorder := askWith(deviceCookie)

		Expect(recorder.Code).To(Equal(http.StatusOK))
		Expect(recorder.Body.String()).To(MatchJSON(`{
			"days": 30,
			"readings": [{"reportedAt": "2026-12-08T12:00:00Z", "charge": 55, "volts": 12.4}],
			"latest": {"reportedAt": "2026-12-08T12:00:00Z", "charge": 55, "volts": 12.4},
			"trend": "falling", "chargePerDay": -3.5, "level": "low", "lowChargeBelow": 65
		}`))
	})

	It("gives an empty list before there are readings", func() {
		ramTruck.battery = truck.BatteryReport{Days: 30, Readings: []store.BatteryReading{}, LowChargeBelow: 65}

		recorder := askWith(deviceCookie)

		Expect(recorder.Code).To(Equal(http.StatusOK))
		Expect(recorder.Body.String()).To(MatchJSON(`{"days": 30, "readings": [], "lowChargeBelow": 65}`))
	})

	It("shows the last 30 days in the server's zone when the app doesn't say", func() {
		askWith(deviceCookie)

		Expect(ramTruck.batteryView).To(Equal(truck.BatteryView{Days: 0, Zone: time.Local}))
	})

	It("shows the stretch the app asks for, with days in its zone", func() {
		recorder := askFor("?days=90&zone=America/Toronto", deviceCookie)

		Expect(recorder.Code).To(Equal(http.StatusOK))
		Expect(ramTruck.batteryView.Days).To(Equal(90))
		Expect(ramTruck.batteryView.Zone.String()).To(Equal("America/Toronto"))
	})

	DescribeTable("turns down a stretch it doesn't offer",
		func(query string) {
			recorder := askFor(query, deviceCookie)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorIn(recorder)).To(Equal("bad_battery_range"))
		},
		Entry("a number of days it doesn't show", "?days=14"),
		Entry("something that isn't a number", "?days=week"),
	)

	It("turns down a zone it doesn't know", func() {
		recorder := askFor("?zone=Not/AZone", deviceCookie)

		Expect(recorder.Code).To(Equal(http.StatusBadRequest))
		Expect(errorIn(recorder)).To(Equal("bad_zone"))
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
