package server_test

import (
	"bytes"
	"context"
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

func (f *fakeTruck) Plate(context.Context) (store.Plate, error) {
	return f.plate, f.plateError
}

func (f *fakeTruck) SetPlate(_ context.Context, plate store.Plate) (store.Plate, error) {
	f.platesSet = append(f.platesSet, plate)
	if f.setPlateError != nil {
		return store.Plate{}, f.setPlateError
	}
	plate.Plate = strings.ToUpper(plate.Plate)
	return plate, nil
}

var _ = Describe("The licence plate", func() {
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

	ask := func(method, body, contentType string, cookie *http.Cookie) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, "/api/truck/plate", strings.NewReader(body))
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

	Context("reading it", func() {
		It("gives the plate saved for the truck", func() {
			ramTruck.plate = store.Plate{Plate: "FAKE 01"}

			answer := ask(http.MethodGet, "", "", deviceCookie)

			Expect(answer.Code).To(Equal(http.StatusOK))
			Expect(answer.Body.String()).To(MatchJSON(`{"plate": "FAKE 01", "mount": null}`))
		})

		It("gives where the plate sits on the truck's picture", func() {
			ramTruck.plate = store.Plate{Plate: "FAKE 01", Mount: &store.PlateMount{X: 0.18, Y: 0.72, Width: 0.11, Turn: 32, Tilt: -2.5}}

			answer := ask(http.MethodGet, "", "", deviceCookie)

			Expect(answer.Body.String()).To(MatchJSON(`{"plate": "FAKE 01",
				"mount": {"x": 0.18, "y": 0.72, "width": 0.11, "turn": 32, "tilt": -2.5}}`))
		})

		It("gives an empty plate when none was saved", func() {
			answer := ask(http.MethodGet, "", "", deviceCookie)

			Expect(answer.Body.String()).To(MatchJSON(`{"plate": "", "mount": null}`))
		})

		It("asks to sign in again when the Ram session can't be used", func() {
			ramTruck.plateError = uconnect.ErrSessionExpired

			answer := ask(http.MethodGet, "", "", deviceCookie)

			Expect(answer.Code).To(Equal(http.StatusUnauthorized))
			Expect(answer.Body.String()).To(MatchJSON(`{"error": "session_expired"}`))
		})

		It("needs the device cookie", func() {
			Expect(ask(http.MethodGet, "", "", nil).Code).To(Equal(http.StatusUnauthorized))
		})
	})

	Context("setting it", func() {
		It("keeps the plate and answers it as kept", func() {
			answer := ask(http.MethodPut, `{"plate": "fake 01"}`, "application/json", deviceCookie)

			Expect(answer.Code).To(Equal(http.StatusOK))
			Expect(answer.Body.String()).To(MatchJSON(`{"plate": "FAKE 01", "mount": null}`))
			Expect(ramTruck.platesSet).To(Equal([]store.Plate{{Plate: "fake 01"}}))
		})

		It("keeps where the plate was put on the truck's picture", func() {
			answer := ask(http.MethodPut, `{"plate": "FAKE 01",
				"mount": {"x": 0.1834, "y": 0.7215, "width": 0.1123, "turn": 31.5, "tilt": -2.5}}`, "application/json", deviceCookie)

			Expect(answer.Code).To(Equal(http.StatusOK))
			Expect(answer.Body.String()).To(MatchJSON(`{"plate": "FAKE 01",
				"mount": {"x": 0.1834, "y": 0.7215, "width": 0.1123, "turn": 31.5, "tilt": -2.5}}`))
			Expect(ramTruck.platesSet).To(Equal([]store.Plate{{Plate: "FAKE 01",
				Mount: &store.PlateMount{X: 0.1834, Y: 0.7215, Width: 0.1123, Turn: 31.5, Tilt: -2.5}}}))
		})

		It("turns down a place the plate can't sit", func() {
			ramTruck.setPlateError = truck.ErrBadPlateMount

			answer := ask(http.MethodPut, `{"plate": "FAKE 01", "mount": {"x": 4, "y": 0.5, "width": 0.1, "turn": 0, "tilt": 0}}`,
				"application/json", deviceCookie)

			Expect(answer.Code).To(Equal(http.StatusBadRequest))
			Expect(answer.Body.String()).To(MatchJSON(`{"error": "bad_plate_mount"}`))
		})

		It("turns down a place that isn't numbers", func() {
			answer := ask(http.MethodPut, `{"plate": "FAKE 01", "mount": {"x": "left"}}`, "application/json", deviceCookie)

			Expect(answer.Code).To(Equal(http.StatusBadRequest))
			Expect(answer.Body.String()).To(MatchJSON(`{"error": "bad_plate"}`))
			Expect(ramTruck.platesSet).To(BeEmpty())
		})

		It("only takes JSON, so other sites can't set it", func() {
			answer := ask(http.MethodPut, `plate=FAKE+01`, "application/x-www-form-urlencoded", deviceCookie)

			Expect(answer.Code).To(Equal(http.StatusUnsupportedMediaType))
			Expect(answer.Body.String()).To(MatchJSON(`{"error": "json_required"}`))
			Expect(ramTruck.platesSet).To(BeEmpty())
		})

		It("turns down a body that isn't a plate", func() {
			answer := ask(http.MethodPut, `{"plate": 7}`, "application/json", deviceCookie)

			Expect(answer.Code).To(Equal(http.StatusBadRequest))
			Expect(answer.Body.String()).To(MatchJSON(`{"error": "bad_plate"}`))
		})

		It("turns down a body far too big for a plate", func() {
			answer := ask(http.MethodPut, `{"plate": "`+strings.Repeat("A", 600)+`"}`, "application/json", deviceCookie)

			Expect(answer.Code).To(Equal(http.StatusBadRequest))
			Expect(ramTruck.platesSet).To(BeEmpty())
		})

		It("turns down a plate a province wouldn't issue", func() {
			ramTruck.setPlateError = truck.ErrBadPlate

			answer := ask(http.MethodPut, `{"plate": "AB CD 12"}`, "application/json", deviceCookie)

			Expect(answer.Code).To(Equal(http.StatusBadRequest))
			Expect(answer.Body.String()).To(MatchJSON(`{"error": "bad_plate"}`))
		})

		It("says the store isn't there when plates aren't kept", func() {
			ramTruck.setPlateError = truck.ErrPlatesNotKept

			answer := ask(http.MethodPut, `{"plate": "FAKE 01"}`, "application/json", deviceCookie)

			Expect(answer.Code).To(Equal(http.StatusServiceUnavailable))
			Expect(answer.Body.String()).To(MatchJSON(`{"error": "storage_unavailable"}`))
		})

		It("reports database trouble the usual way, without the plate", func() {
			ramTruck.setPlateError = store.ErrUnavailable

			answer := ask(http.MethodPut, `{"plate": "FAKE 01"}`, "application/json", deviceCookie)

			Expect(answer.Code).To(Equal(http.StatusServiceUnavailable))
			Expect(answer.Body.String()).To(MatchJSON(`{"error": "storage_unavailable"}`))
			Expect(logs.String()).NotTo(ContainSubstring("FAKE 01"))
		})

		It("needs the device cookie", func() {
			Expect(ask(http.MethodPut, `{"plate": "FAKE 01"}`, "application/json", nil).Code).To(Equal(http.StatusUnauthorized))
			Expect(ramTruck.platesSet).To(BeEmpty())
		})
	})
})
