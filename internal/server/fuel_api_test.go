package server_test

import (
	"bytes"
	"context"
	"encoding/json"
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

type setFillUp struct {
	id     int64
	change truck.FillUpChange
}

// fakeFuel is the fake truck's fuel.
type fakeFuel struct {
	report            truck.FuelReport
	reportError       error
	reportAsked       []time.Time
	fillUpsSet        []setFillUp
	setFillUpError    error
	fillUpsAdded      []truck.NewFillUp
	addFillUpError    error
	settingsSaved     []store.FuelSettings
	saveSettingsError error
}

func (f *fakeTruck) Fuel(_ context.Context, now time.Time) (truck.FuelReport, error) {
	f.fuel.reportAsked = append(f.fuel.reportAsked, now)
	return f.fuel.report, f.fuel.reportError
}

func (f *fakeTruck) SetFillUp(_ context.Context, id int64, change truck.FillUpChange) error {
	f.fuel.fillUpsSet = append(f.fuel.fillUpsSet, setFillUp{id: id, change: change})
	return f.fuel.setFillUpError
}

func (f *fakeTruck) AddFillUp(_ context.Context, added truck.NewFillUp) error {
	f.fuel.fillUpsAdded = append(f.fuel.fillUpsAdded, added)
	return f.fuel.addFillUpError
}

func (f *fakeTruck) SetFuelSettings(_ context.Context, settings store.FuelSettings) (store.FuelSettings, error) {
	f.fuel.settingsSaved = append(f.fuel.settingsSaved, settings)
	return settings, f.fuel.saveSettingsError
}

var _ = Describe("Fuel", func() {
	var (
		ramTruck     *fakeTruck
		handler      http.Handler
		deviceCookie *http.Cookie
	)

	BeforeEach(func() {
		ramTruck = &fakeTruck{}
		devices := &fakeDeviceStore{Memory: store.NewMemory()}
		webFiles := fstest.MapFS{"index.html": {Data: []byte("<h1>ram-connect</h1>")}}
		logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
		handler = server.New(&fakeRamSession{}, ramTruck, devices, nil, webFiles, logger)

		signIn := httptest.NewRequest(http.MethodPost, "/api/session", strings.NewReader(goodSignIn))
		signIn.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, signIn)
		deviceCookie = recorder.Result().Cookies()[0]
	})

	ask := func(method, path, contentType, body string, withCookie bool) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		if contentType != "" {
			request.Header.Set("Content-Type", contentType)
		}
		if withCookie {
			request.AddCookie(deviceCookie)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
	sendJSON := func(method, path, body string) *httptest.ResponseRecorder {
		return ask(method, path, "application/json", body, true)
	}
	errorIn := func(recorder *httptest.ResponseRecorder) string {
		var answer struct{ Error string }
		Expect(json.Unmarshal(recorder.Body.Bytes(), &answer)).To(Succeed())
		return answer.Error
	}

	Describe("the report", func() {
		It("answers the truck's fuel report, cut in the app's time zone", func() {
			ramTruck.fuel.report = truck.FuelReport{Currency: "CAD", FillUps: []truck.FillUpView{}}

			recorder := ask(http.MethodGet, "/api/truck/fuel?zone=America/New_York", "", "", true)

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(ContainSubstring(`"currency":"CAD"`))
			Expect(ramTruck.fuel.reportAsked).To(HaveLen(1))
			Expect(ramTruck.fuel.reportAsked[0].Location().String()).To(Equal("America/New_York"))
		})

		It("turns down a time zone it doesn't know", func() {
			recorder := ask(http.MethodGet, "/api/truck/fuel?zone=Nowhere/Fake", "", "", true)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorIn(recorder)).To(Equal("bad_zone"))
		})

		It("reports trouble like any Ram call", func() {
			ramTruck.fuel.reportError = uconnect.ErrSessionExpired

			Expect(ask(http.MethodGet, "/api/truck/fuel", "", "", true).Code).To(Equal(http.StatusUnauthorized))
		})

		It("needs the device cookie", func() {
			Expect(ask(http.MethodGet, "/api/truck/fuel", "", "", false).Code).To(Equal(http.StatusUnauthorized))
		})
	})

	Describe("pricing or hiding a fill-up", func() {
		It("passes the ID and change on", func() {
			recorder := sendJSON(http.MethodPut, "/api/truck/fuel/fill-ups/1700000614", `{"pricePerLitre": 1.55, "dismissed": true}`)

			Expect(recorder.Code).To(Equal(http.StatusNoContent))
			price := 1.55
			Expect(ramTruck.fuel.fillUpsSet).To(Equal([]setFillUp{{id: 1700000614, change: truck.FillUpChange{PricePerLitre: &price, Dismissed: true}}}))
		})

		DescribeTable("turns down an ID that isn't a time",
			func(id string) {
				recorder := sendJSON(http.MethodPut, "/api/truck/fuel/fill-ups/"+id, `{}`)

				Expect(recorder.Code).To(Equal(http.StatusBadRequest))
				Expect(errorIn(recorder)).To(Equal("bad_fill_up"))
				Expect(ramTruck.fuel.fillUpsSet).To(BeEmpty())
			},
			Entry("a sign", "+12"),
			Entry("letters", "abc"),
			Entry("too long", "1234567890123"),
			Entry("too big for a number", "999999999999"+"9"),
		)

		DescribeTable("answers each kind of trouble",
			func(trouble error, status int, code string) {
				ramTruck.fuel.setFillUpError = trouble

				recorder := sendJSON(http.MethodPut, "/api/truck/fuel/fill-ups/12", `{}`)

				Expect(recorder.Code).To(Equal(status))
				Expect(errorIn(recorder)).To(Equal(code))
			},
			Entry("a price it can't use", truck.ErrBadFillUp, http.StatusBadRequest, "bad_fill_up"),
			Entry("no such fill-up", truck.ErrNoFillUp, http.StatusNotFound, "no_fill_up"),
			Entry("fuel isn't kept", truck.ErrFuelNotKept, http.StatusServiceUnavailable, "storage_unavailable"),
			Entry("signed out of Ram", uconnect.ErrSessionExpired, http.StatusUnauthorized, "session_expired"),
		)

		It("needs JSON, so other sites can't change fuel", func() {
			recorder := ask(http.MethodPut, "/api/truck/fuel/fill-ups/12", "text/plain", `{}`, true)

			Expect(recorder.Code).To(Equal(http.StatusUnsupportedMediaType))
			Expect(errorIn(recorder)).To(Equal("json_required"))
		})

		It("turns down a body that won't decode", func() {
			recorder := sendJSON(http.MethodPut, "/api/truck/fuel/fill-ups/12", `{"pricePerLitre": "cheap"}`)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorIn(recorder)).To(Equal("bad_fill_up"))
		})
	})

	Describe("adding a fill-up", func() {
		It("passes it on", func() {
			recorder := sendJSON(http.MethodPost, "/api/truck/fuel/fill-ups", `{"at": "2026-12-05T23:00:00Z", "litres": 50}`)

			Expect(recorder.Code).To(Equal(http.StatusNoContent))
			litres := 50.0
			Expect(ramTruck.fuel.fillUpsAdded).To(Equal([]truck.NewFillUp{{At: time.Date(2026, 12, 5, 23, 0, 0, 0, time.UTC), Litres: &litres}}))
		})

		It("turns down one it can't use", func() {
			ramTruck.fuel.addFillUpError = truck.ErrBadFillUp

			recorder := sendJSON(http.MethodPost, "/api/truck/fuel/fill-ups", `{"at": "2026-12-05T23:00:00Z"}`)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorIn(recorder)).To(Equal("bad_fill_up"))
		})

		It("turns down a time that isn't one", func() {
			recorder := sendJSON(http.MethodPost, "/api/truck/fuel/fill-ups", `{"at": "yesterday"}`)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(ramTruck.fuel.fillUpsAdded).To(BeEmpty())
		})
	})

	Describe("the fuel settings", func() {
		It("answers them as kept", func() {
			recorder := sendJSON(http.MethodPut, "/api/truck/fuel/settings", `{"tankLitres": 98, "currency": "CAD"}`)

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(MatchJSON(`{"tankLitres": 98, "currency": "CAD"}`))
		})

		It("turns down settings it can't use", func() {
			ramTruck.fuel.saveSettingsError = truck.ErrBadFuelSettings

			recorder := sendJSON(http.MethodPut, "/api/truck/fuel/settings", `{"currency": "XYZ"}`)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorIn(recorder)).To(Equal("bad_fuel_settings"))
		})

		It("turns down a body that won't decode, or is far too big", func() {
			notJSON := sendJSON(http.MethodPut, "/api/truck/fuel/settings", `{`)
			tooBig := sendJSON(http.MethodPut, "/api/truck/fuel/settings", `{"currency": "`+strings.Repeat("C", 2000)+`"}`)

			Expect(errorIn(notJSON)).To(Equal("bad_fuel_settings"))
			Expect(errorIn(tooBig)).To(Equal("bad_fuel_settings"))
			Expect(ramTruck.fuel.settingsSaved).To(BeEmpty())
		})

		It("reports other trouble like any Ram call", func() {
			ramTruck.fuel.saveSettingsError = store.ErrUnavailable

			Expect(sendJSON(http.MethodPut, "/api/truck/fuel/settings", `{"currency": "CAD"}`).Code).
				To(Equal(http.StatusServiceUnavailable))
		})
	})
})
