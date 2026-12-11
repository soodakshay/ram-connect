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

func (f *fakeTruck) Stats(_ context.Context, now time.Time) (truck.Stats, error) {
	f.statsAsOf = append(f.statsAsOf, now)
	return f.stats, f.statsError
}

var _ = Describe("Driving stats", func() {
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
		Expect(recorder.Result().Cookies()).NotTo(BeEmpty())
		deviceCookie = recorder.Result().Cookies()[0]
	})

	askForStats := func(path string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.AddCookie(deviceCookie)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}

	errorIn := func(recorder *httptest.ResponseRecorder) string {
		var answer struct{ Error string }
		Expect(json.Unmarshal(recorder.Body.Bytes(), &answer)).To(Succeed())
		return answer.Error
	}

	It("gives the stats, cut in the app's time zone", func() {
		ramTruck.stats = truck.Stats{Trips: 3, DistanceUnit: "km", FuelUnit: "L"}

		recorder := askForStats("/api/truck/stats?zone=America/New_York")

		Expect(recorder.Code).To(Equal(http.StatusOK))
		Expect(recorder.Body.String()).To(ContainSubstring(`"trips":3`))
		Expect(ramTruck.statsAsOf).To(HaveLen(1))
		Expect(ramTruck.statsAsOf[0].Location().String()).To(Equal("America/New_York"))
		Expect(ramTruck.statsAsOf[0]).To(BeTemporally("~", time.Now(), time.Minute))
	})

	It("uses the server's time zone when the app doesn't say", func() {
		askForStats("/api/truck/stats")

		Expect(ramTruck.statsAsOf).To(HaveLen(1))
		Expect(ramTruck.statsAsOf[0].Location()).To(Equal(time.Local))
	})

	DescribeTable("turns down a time zone that isn't one, without asking for stats",
		func(zone string) {
			recorder := askForStats("/api/truck/stats?zone=" + zone)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorIn(recorder)).To(Equal("bad_zone"))
			Expect(ramTruck.statsAsOf).To(BeEmpty())
		},
		Entry("made up", "Mars/Olympus_Mons"),
		Entry("a path", "..%2F..%2Fetc%2Fpasswd"),
	)

	It("answers 503 storage_unavailable when the saved trips can't be read", func() {
		ramTruck.statsError = fmt.Errorf("reading the saved trips for stats: %w", store.ErrUnavailable)

		recorder := askForStats("/api/truck/stats")

		Expect(recorder.Code).To(Equal(http.StatusServiceUnavailable))
		Expect(errorIn(recorder)).To(Equal("storage_unavailable"))
	})

	It("answers 401 when the Ram session has to be signed in again", func() {
		ramTruck.statsError = uconnect.ErrSignedOut

		recorder := askForStats("/api/truck/stats")

		Expect(recorder.Code).To(Equal(http.StatusUnauthorized))
	})

	It("needs the device cookie", func() {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/truck/stats", nil))

		Expect(recorder.Code).To(Equal(http.StatusUnauthorized))
		Expect(ramTruck.statsAsOf).To(BeEmpty())
	})
})
