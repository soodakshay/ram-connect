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

func (f *fakeTruck) Insights(_ context.Context, now time.Time) (truck.Insights, error) {
	f.insightsAsOf = append(f.insightsAsOf, now)
	return f.insights, f.insightsError
}

var _ = Describe("Driving insights", func() {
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

	askForInsights := func(path string) *httptest.ResponseRecorder {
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

	It("gives this week and last, cut in the app's time zone", func() {
		smoothness := 92
		ramTruck.insights = truck.Insights{DistanceUnit: "km", ThisWeek: truck.WeekInsights{Drives: 3, Smoothness: &smoothness}}

		recorder := askForInsights("/api/truck/insights?zone=America/New_York")

		Expect(recorder.Code).To(Equal(http.StatusOK))
		Expect(recorder.Body.String()).To(ContainSubstring(`"drives":3`))
		Expect(ramTruck.insightsAsOf).To(HaveLen(1))
		Expect(ramTruck.insightsAsOf[0].Location().String()).To(Equal("America/New_York"))
		Expect(ramTruck.insightsAsOf[0]).To(BeTemporally("~", time.Now(), time.Minute))
	})

	It("uses the server's time zone when the app doesn't say", func() {
		askForInsights("/api/truck/insights")

		Expect(ramTruck.insightsAsOf).To(HaveLen(1))
		Expect(ramTruck.insightsAsOf[0].Location()).To(Equal(time.Local))
	})

	DescribeTable("turns down a time zone that isn't one, without working anything out",
		func(zone string) {
			recorder := askForInsights("/api/truck/insights?zone=" + zone)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorIn(recorder)).To(Equal("bad_zone"))
			Expect(ramTruck.insightsAsOf).To(BeEmpty())
		},
		Entry("made up", "Mars/Olympus_Mons"),
		Entry("a path", "..%2F..%2Fetc%2Fpasswd"),
	)

	It("answers 503 storage_unavailable when the saved trips can't be read", func() {
		ramTruck.insightsError = fmt.Errorf("reading the saved trips for insights: %w", store.ErrUnavailable)

		recorder := askForInsights("/api/truck/insights")

		Expect(recorder.Code).To(Equal(http.StatusServiceUnavailable))
		Expect(errorIn(recorder)).To(Equal("storage_unavailable"))
	})

	It("answers 401 when the Ram session has to be signed in again", func() {
		ramTruck.insightsError = uconnect.ErrSignedOut

		recorder := askForInsights("/api/truck/insights")

		Expect(recorder.Code).To(Equal(http.StatusUnauthorized))
	})

	It("needs the device cookie", func() {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/truck/insights", nil))

		Expect(recorder.Code).To(Equal(http.StatusUnauthorized))
		Expect(ramTruck.insightsAsOf).To(BeEmpty())
	})
})
