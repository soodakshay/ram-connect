package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	"ram-connect/internal/warmup"
	"ram-connect/internal/warmup/schedule"
)

func (f *fakeTruck) Warmup(context.Context) (warmup.View, error) {
	return f.warmup, f.warmupError
}

func (f *fakeTruck) SaveWarmup(_ context.Context, plan schedule.Plan) (warmup.View, error) {
	f.savedPlans = append(f.savedPlans, plan)
	if f.saveWarmupError != nil {
		return warmup.View{}, f.saveWarmupError
	}
	return warmup.View{Plan: plan}, nil
}

const goodWarmupPlan = `{"enabled": true, "time": "07:30", "days": ["mon", "fri"], "zone": "America/New_York", "belowCelsius": -5}`

var _ = Describe("The warm-up plan", func() {
	var (
		ramTruck     *fakeTruck
		handler      http.Handler
		deviceCookie *http.Cookie
		logs         *bytes.Buffer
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

	send := func(cookie *http.Cookie, method, contentType, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, "/api/truck/warmup", strings.NewReader(body))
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

	errorIn := func(recorder *httptest.ResponseRecorder) string {
		var answer struct {
			Error string `json:"error"`
		}
		Expect(json.Unmarshal(recorder.Body.Bytes(), &answer)).To(Succeed())
		return answer.Error
	}

	Describe("reading it", func() {
		It("answers the plan, whether the server may send, and when it next runs", func() {
			nextRun := time.Date(2026, 12, 9, 12, 30, 0, 0, time.UTC)
			ramTruck.warmup = warmup.View{
				Plan:    schedule.Plan{Enabled: true, Time: "07:30", Days: []string{"wed"}, Zone: "America/New_York", BelowCelsius: -5},
				NextRun: &nextRun,
				LastOutcome: &schedule.Outcome{
					At: time.Date(2026, 12, 8, 12, 30, 1, 0, time.UTC), Result: schedule.ResultSkipped,
					Reason: schedule.ReasonNoOutsideTemperature,
				},
			}

			recorder := send(deviceCookie, http.MethodGet, "", "")

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(MatchJSON(`{
				"plan": {"enabled": true, "time": "07:30", "days": ["wed"], "zone": "America/New_York", "belowCelsius": -5},
				"sends": false,
				"knowsOutsideTemperature": false,
				"nextRun": "2026-12-09T12:30:00Z",
				"lastOutcome": {"at": "2026-12-08T12:30:01Z", "result": "skipped", "reason": "no_outside_temperature"}
			}`))
		})

		It("answers 503 when the plan can't be read", func() {
			ramTruck.warmupError = errors.New("reading the warm-up plan: " + store.ErrUnavailable.Error())

			recorder := send(deviceCookie, http.MethodGet, "", "")

			Expect(recorder.Code).To(Equal(http.StatusServiceUnavailable))
			Expect(errorIn(recorder)).To(Equal("storage_unavailable"))
		})

		It("needs the device cookie", func() {
			Expect(send(nil, http.MethodGet, "", "").Code).To(Equal(http.StatusUnauthorized))
		})
	})

	Describe("saving it", func() {
		It("keeps the plan and answers it back", func() {
			recorder := send(deviceCookie, http.MethodPut, "application/json", goodWarmupPlan)

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(ramTruck.savedPlans).To(Equal([]schedule.Plan{{
				Enabled: true, Time: "07:30", Days: []string{"mon", "fri"}, Zone: "America/New_York", BelowCelsius: -5,
			}}))
			Expect(recorder.Body.String()).To(ContainSubstring(`"time":"07:30"`))
		})

		DescribeTable("says what's wrong with a plan that doesn't check out",
			func(problem error, code string) {
				ramTruck.saveWarmupError = problem

				recorder := send(deviceCookie, http.MethodPut, "application/json", goodWarmupPlan)

				Expect(recorder.Code).To(Equal(http.StatusBadRequest))
				Expect(errorIn(recorder)).To(Equal(code))
			},
			Entry("the time", schedule.ErrBadTime, "bad_warmup_time"),
			Entry("the days", schedule.ErrBadDays, "bad_warmup_days"),
			Entry("the time zone", schedule.ErrBadZone, "bad_warmup_zone"),
			Entry("the temperature", schedule.ErrBadThreshold, "bad_warmup_temperature"),
		)

		DescribeTable("turns down a body that isn't a plan",
			func(body string) {
				recorder := send(deviceCookie, http.MethodPut, "application/json", body)

				Expect(recorder.Code).To(Equal(http.StatusBadRequest))
				Expect(errorIn(recorder)).To(Equal("bad_warmup_plan"))
				Expect(ramTruck.savedPlans).To(BeEmpty())
			},
			Entry("not JSON", "not json"),
			Entry("the wrong shape", `{"time": 730}`),
			Entry("too big", `{"zone": "`+strings.Repeat("x", 2000)+`"}`),
		)

		It("needs JSON, so other sites can't post a plan", func() {
			recorder := send(deviceCookie, http.MethodPut, "text/plain", goodWarmupPlan)

			Expect(recorder.Code).To(Equal(http.StatusUnsupportedMediaType))
			Expect(errorIn(recorder)).To(Equal("json_required"))
		})

		It("answers 503 when the plan can't be kept", func() {
			ramTruck.saveWarmupError = errors.New("saving the warm-up plan: " + store.ErrUnavailable.Error())

			recorder := send(deviceCookie, http.MethodPut, "application/json", goodWarmupPlan)

			Expect(recorder.Code).To(Equal(http.StatusServiceUnavailable))
			Expect(errorIn(recorder)).To(Equal("storage_unavailable"))
		})

		It("needs the device cookie", func() {
			Expect(send(nil, http.MethodPut, "application/json", goodWarmupPlan).Code).To(Equal(http.StatusUnauthorized))
			Expect(ramTruck.savedPlans).To(BeEmpty())
		})
	})
})
