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

type setServiceItem struct {
	id     int64
	change truck.ServiceChange
}

type recordedService struct {
	itemID int64
	done   truck.ServiceDone
}

// fakeService is the fake truck's service reminders.
type fakeService struct {
	report       truck.ServiceReport
	reportError  error
	reportAsked  []time.Time
	itemsSet     []setServiceItem
	setItemError error
	itemsAdded   []truck.ServiceChange
	addItemError error
	recorded     []recordedService
	recordError  error
	forgotten    []int64
	forgetError  error
}

func (f *fakeTruck) Service(_ context.Context, now time.Time) (truck.ServiceReport, error) {
	f.service.reportAsked = append(f.service.reportAsked, now)
	return f.service.report, f.service.reportError
}

func (f *fakeTruck) SetServiceItem(_ context.Context, id int64, change truck.ServiceChange) (store.ServiceItem, error) {
	f.service.itemsSet = append(f.service.itemsSet, setServiceItem{id: id, change: change})
	return store.ServiceItem{ID: id, Kind: "oil", Name: change.Name, IntervalKm: change.IntervalKm, Enabled: change.Enabled}, f.service.setItemError
}

func (f *fakeTruck) AddServiceItem(_ context.Context, change truck.ServiceChange) (store.ServiceItem, error) {
	f.service.itemsAdded = append(f.service.itemsAdded, change)
	return store.ServiceItem{ID: 9, Kind: "custom", Name: change.Name, IntervalMonths: change.IntervalMonths, Enabled: true}, f.service.addItemError
}

func (f *fakeTruck) RecordService(_ context.Context, itemID int64, done truck.ServiceDone) (truck.ServiceDone, error) {
	f.service.recorded = append(f.service.recorded, recordedService{itemID: itemID, done: done})
	done.ID = 31
	return done, f.service.recordError
}

func (f *fakeTruck) ForgetServiceRecord(_ context.Context, recordID int64) error {
	f.service.forgotten = append(f.service.forgotten, recordID)
	return f.service.forgetError
}

var _ = Describe("Service reminders", func() {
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
		It("answers every item on the app's date", func() {
			ramTruck.service.report = truck.ServiceReport{Items: []truck.ServiceStatus{}, Today: "2026-12-09"}

			recorder := ask(http.MethodGet, "/api/truck/service?zone=America/New_York", "", "", true)

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(MatchJSON(`{"items": [], "today": "2026-12-09"}`))
			Expect(ramTruck.service.reportAsked).To(HaveLen(1))
			Expect(ramTruck.service.reportAsked[0].Location().String()).To(Equal("America/New_York"))
		})

		It("turns down a time zone it doesn't know", func() {
			recorder := ask(http.MethodGet, "/api/truck/service?zone=Nowhere/Fake", "", "", true)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorIn(recorder)).To(Equal("bad_zone"))
		})

		It("says when reminders aren't kept", func() {
			ramTruck.service.reportError = truck.ErrServiceNotKept

			recorder := ask(http.MethodGet, "/api/truck/service", "", "", true)

			Expect(recorder.Code).To(Equal(http.StatusServiceUnavailable))
			Expect(errorIn(recorder)).To(Equal("storage_unavailable"))
		})

		It("reports trouble like any Ram call", func() {
			ramTruck.service.reportError = uconnect.ErrSessionExpired

			Expect(ask(http.MethodGet, "/api/truck/service", "", "", true).Code).To(Equal(http.StatusUnauthorized))
		})

		It("needs the device cookie", func() {
			Expect(ask(http.MethodGet, "/api/truck/service", "", "", false).Code).To(Equal(http.StatusUnauthorized))
		})
	})

	Describe("changing an item", func() {
		It("passes the ID and change on and answers the item", func() {
			recorder := sendJSON(http.MethodPut, "/api/truck/service/items/4", `{"name": "Oil", "intervalKm": 9000, "enabled": true}`)

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(MatchJSON(`{"id": 4, "kind": "oil", "name": "Oil", "intervalKm": 9000, "intervalMonths": null, "enabled": true}`))
			km := 9000.0
			Expect(ramTruck.service.itemsSet).To(Equal([]setServiceItem{{id: 4, change: truck.ServiceChange{Name: "Oil", IntervalKm: &km, Enabled: true}}}))
		})

		DescribeTable("turns down an ID that isn't a whole number",
			func(id string) {
				recorder := sendJSON(http.MethodPut, "/api/truck/service/items/"+id, `{}`)

				Expect(recorder.Code).To(Equal(http.StatusBadRequest))
				Expect(errorIn(recorder)).To(Equal("bad_service_item"))
				Expect(ramTruck.service.itemsSet).To(BeEmpty())
			},
			Entry("a sign", "-4"),
			Entry("letters", "oil"),
			Entry("too long", "1234567890123456"),
		)

		DescribeTable("answers each kind of trouble",
			func(trouble error, status int, code string) {
				ramTruck.service.setItemError = trouble

				recorder := sendJSON(http.MethodPut, "/api/truck/service/items/4", `{}`)

				Expect(recorder.Code).To(Equal(status))
				Expect(errorIn(recorder)).To(Equal(code))
			},
			Entry("an item it can't use", truck.ErrBadServiceItem, http.StatusBadRequest, "bad_service_item"),
			Entry("no such item", truck.ErrNoServiceItem, http.StatusNotFound, "no_service_item"),
			Entry("reminders aren't kept", truck.ErrServiceNotKept, http.StatusServiceUnavailable, "storage_unavailable"),
			Entry("signed out of Ram", uconnect.ErrSessionExpired, http.StatusUnauthorized, "session_expired"),
		)

		It("needs JSON, so other sites can't change reminders", func() {
			recorder := ask(http.MethodPut, "/api/truck/service/items/4", "text/plain", `{}`, true)

			Expect(recorder.Code).To(Equal(http.StatusUnsupportedMediaType))
			Expect(errorIn(recorder)).To(Equal("json_required"))
		})

		It("turns down a body that won't decode", func() {
			recorder := sendJSON(http.MethodPut, "/api/truck/service/items/4", `{"intervalKm": "lots"}`)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorIn(recorder)).To(Equal("bad_service_item"))
		})

		It("turns down a body far bigger than an item", func() {
			recorder := sendJSON(http.MethodPut, "/api/truck/service/items/4", `{"name": "`+strings.Repeat("a", 2000)+`"}`)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorIn(recorder)).To(Equal("bad_service_item"))
		})
	})

	Describe("adding an item", func() {
		It("passes it on and answers the new item", func() {
			recorder := sendJSON(http.MethodPost, "/api/truck/service/items", `{"name": "Wipers", "intervalMonths": 12}`)

			Expect(recorder.Code).To(Equal(http.StatusCreated))
			Expect(recorder.Body.String()).To(ContainSubstring(`"kind":"custom"`))
			twelve := 12
			Expect(ramTruck.service.itemsAdded).To(Equal([]truck.ServiceChange{{Name: "Wipers", IntervalMonths: &twelve}}))
		})

		It("turns down one it can't use", func() {
			ramTruck.service.addItemError = truck.ErrBadServiceItem

			recorder := sendJSON(http.MethodPost, "/api/truck/service/items", `{"name": ""}`)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorIn(recorder)).To(Equal("bad_service_item"))
		})

		It("needs JSON", func() {
			Expect(ask(http.MethodPost, "/api/truck/service/items", "", `{}`, true).Code).To(Equal(http.StatusUnsupportedMediaType))
		})
	})

	Describe("recording a service", func() {
		It("passes the item and service on and answers it with its ID", func() {
			recorder := sendJSON(http.MethodPost, "/api/truck/service/items/4/done", `{"date": "2026-12-09", "odometer": 9100, "note": "Fake Lube"}`)

			Expect(recorder.Code).To(Equal(http.StatusCreated))
			Expect(recorder.Body.String()).To(MatchJSON(`{"id": 31, "date": "2026-12-09", "odometer": 9100, "note": "Fake Lube"}`))
			odometer := 9100.0
			Expect(ramTruck.service.recorded).To(Equal([]recordedService{
				{itemID: 4, done: truck.ServiceDone{Date: "2026-12-09", Odometer: &odometer, Note: "Fake Lube"}},
			}))
		})

		It("turns down an item ID that isn't a whole number", func() {
			recorder := sendJSON(http.MethodPost, "/api/truck/service/items/x/done", `{"date": "2026-12-09"}`)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorIn(recorder)).To(Equal("bad_service_item"))
			Expect(ramTruck.service.recorded).To(BeEmpty())
		})

		DescribeTable("answers each kind of trouble",
			func(trouble error, status int, code string) {
				ramTruck.service.recordError = trouble

				recorder := sendJSON(http.MethodPost, "/api/truck/service/items/4/done", `{"date": "2026-12-09"}`)

				Expect(recorder.Code).To(Equal(status))
				Expect(errorIn(recorder)).To(Equal(code))
			},
			Entry("a service it can't use", truck.ErrBadServiceRecord, http.StatusBadRequest, "bad_service_record"),
			Entry("no such item", truck.ErrNoServiceItem, http.StatusNotFound, "no_service_item"),
		)

		It("turns down a body that won't decode", func() {
			recorder := sendJSON(http.MethodPost, "/api/truck/service/items/4/done", `{"date": 9}`)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorIn(recorder)).To(Equal("bad_service_record"))
		})
	})

	Describe("forgetting a service", func() {
		It("passes the record's ID on", func() {
			recorder := ask(http.MethodDelete, "/api/truck/service/records/31", "", "", true)

			Expect(recorder.Code).To(Equal(http.StatusNoContent))
			Expect(ramTruck.service.forgotten).To(Equal([]int64{31}))
		})

		It("turns down an ID that isn't a whole number", func() {
			recorder := ask(http.MethodDelete, "/api/truck/service/records/abc", "", "", true)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorIn(recorder)).To(Equal("bad_service_record"))
		})

		It("says when there's no such record", func() {
			ramTruck.service.forgetError = truck.ErrNoServiceRecord

			recorder := ask(http.MethodDelete, "/api/truck/service/records/31", "", "", true)

			Expect(recorder.Code).To(Equal(http.StatusNotFound))
			Expect(errorIn(recorder)).To(Equal("no_service_record"))
		})

		It("needs the device cookie", func() {
			Expect(ask(http.MethodDelete, "/api/truck/service/records/31", "", "", false).Code).To(Equal(http.StatusUnauthorized))
			Expect(ramTruck.service.forgotten).To(BeEmpty())
		})
	})
})
