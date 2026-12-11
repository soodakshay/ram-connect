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
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

type setTripTag struct {
	number int
	tag    store.TripTag
}

type mileageAsked struct {
	from, to time.Time
	onlyWork bool
}

func (f *fakeTruck) TripTags(context.Context) (map[int]store.TripTag, error) {
	return f.tripTags, f.tripTagsError
}

func (f *fakeTruck) SetTripTag(_ context.Context, number int, tag store.TripTag) (store.TripTag, error) {
	f.tagsSet = append(f.tagsSet, setTripTag{number: number, tag: tag})
	return tag, f.setTripTagError
}

func (f *fakeTruck) MileageLog(_ context.Context, from, to time.Time, onlyWork bool) (truck.MileageLog, error) {
	f.mileageLogsAsked = append(f.mileageLogsAsked, mileageAsked{from: from, to: to, onlyWork: onlyWork})
	return f.mileageLog, f.mileageLogError
}

var _ = Describe("The mileage log", func() {
	var (
		ramTruck     *fakeTruck
		handler      http.Handler
		deviceCookie *http.Cookie
		logs         *bytes.Buffer
	)

	BeforeEach(func() {
		ramTruck = &fakeTruck{}
		devices := &fakeDeviceStore{Memory: store.NewMemory()}
		webFiles := fstest.MapFS{"index.html": {Data: []byte("<h1>ram-connect</h1>")}}
		logs = &bytes.Buffer{}
		logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		handler = server.New(&fakeRamSession{}, ramTruck, devices, nil, webFiles, logger)

		signIn := httptest.NewRequest(http.MethodPost, "/api/session", strings.NewReader(goodSignIn))
		signIn.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, signIn)
		Expect(recorder.Result().Cookies()).NotTo(BeEmpty())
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
	tagTrip := func(path, body string) *httptest.ResponseRecorder {
		return ask(http.MethodPut, path, "application/json", body, true)
	}
	errorIn := func(recorder *httptest.ResponseRecorder) string {
		var answer struct{ Error string }
		Expect(json.Unmarshal(recorder.Body.Bytes(), &answer)).To(Succeed())
		return answer.Error
	}

	Describe("reading the tags", func() {
		It("answers them by trip number", func() {
			ramTruck.tripTags = map[int]store.TripTag{200: {Purpose: "work", Note: "Fake client visit"}}

			recorder := ask(http.MethodGet, "/api/truck/trips/tags", "", "", true)

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(MatchJSON(`{"tags": {"200": {"purpose": "work", "note": "Fake client visit"}}}`))
		})

		It("reports trouble like any Ram call", func() {
			ramTruck.tripTagsError = uconnect.ErrSessionExpired

			Expect(ask(http.MethodGet, "/api/truck/trips/tags", "", "", true).Code).To(Equal(http.StatusUnauthorized))
		})
	})

	Describe("tagging a trip", func() {
		It("passes the trip number and tag on, and answers the tag as kept", func() {
			recorder := tagTrip("/api/truck/trips/200/tag", `{"purpose": "work", "note": "Fake client visit"}`)

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(MatchJSON(`{"purpose": "work", "note": "Fake client visit"}`))
			Expect(ramTruck.tagsSet).To(Equal([]setTripTag{{number: 200, tag: store.TripTag{Purpose: "work", Note: "Fake client visit"}}}))
		})

		It("never logs the note", func() {
			ramTruck.setTripTagError = errors.New("fake database trouble")

			tagTrip("/api/truck/trips/200/tag", `{"purpose": "work", "note": "Fake secret client"}`)

			Expect(logs.String()).NotTo(ContainSubstring("Fake secret client"))
		})

		It("needs JSON, so other sites can't tag trips", func() {
			recorder := ask(http.MethodPut, "/api/truck/trips/200/tag", "text/plain", `{"purpose": "work"}`, true)

			Expect(recorder.Code).To(Equal(http.StatusUnsupportedMediaType))
			Expect(errorIn(recorder)).To(Equal("json_required"))
			Expect(ramTruck.tagsSet).To(BeEmpty())
		})

		DescribeTable("turns down a trip number that isn't a whole one",
			func(path string) {
				recorder := tagTrip(path, `{"purpose": "work"}`)

				Expect(recorder.Code).To(Equal(http.StatusBadRequest))
				Expect(errorIn(recorder)).To(Equal("bad_trip_number"))
				Expect(ramTruck.tagsSet).To(BeEmpty())
			},
			Entry("zero", "/api/truck/trips/0/tag"),
			Entry("a negative number", "/api/truck/trips/-3/tag"),
			Entry("words", "/api/truck/trips/last/tag"),
		)

		DescribeTable("answers bad_tag for a body that isn't a tag",
			func(body string) {
				recorder := tagTrip("/api/truck/trips/200/tag", body)

				Expect(recorder.Code).To(Equal(http.StatusBadRequest))
				Expect(errorIn(recorder)).To(Equal("bad_tag"))
			},
			Entry("not JSON", `work`),
			Entry("a purpose that isn't text", `{"purpose": 7}`),
			Entry("a body too big to be a tag", `{"note": "`+strings.Repeat("a", 2000)+`"}`),
		)

		It("answers bad_tag when the truck turns the tag down", func() {
			ramTruck.setTripTagError = truck.ErrBadTag

			recorder := tagTrip("/api/truck/trips/200/tag", `{"purpose": "holiday"}`)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorIn(recorder)).To(Equal("bad_tag"))
		})

		It("says storage is unavailable when tags aren't kept", func() {
			ramTruck.setTripTagError = truck.ErrTagsNotKept

			recorder := tagTrip("/api/truck/trips/200/tag", `{"purpose": "work"}`)

			Expect(recorder.Code).To(Equal(http.StatusServiceUnavailable))
			Expect(errorIn(recorder)).To(Equal("storage_unavailable"))
		})

		It("reports other trouble like any Ram call", func() {
			ramTruck.setTripTagError = uconnect.ErrSessionExpired

			Expect(tagTrip("/api/truck/trips/200/tag", `{"purpose": "work"}`).Code).To(Equal(http.StatusUnauthorized))
		})
	})

	Describe("the spreadsheet", func() {
		var eastern *time.Location

		BeforeEach(func() {
			var err error
			eastern, err = time.LoadLocation("America/New_York")
			Expect(err).NotTo(HaveOccurred())
			distance := 12.34
			ramTruck.mileageLog = truck.MileageLog{
				DistanceUnit: "km",
				Entries: []truck.MileageEntry{
					{
						Number: 200, StartedAt: time.Date(2026, 12, 2, 14, 5, 0, 0, time.UTC),
						EndedAt: time.Date(2026, 12, 2, 14, 40, 0, 0, time.UTC),
						From:    "Fake Home · 1 Pretend St, Faketown", To: "=HYPERLINK(\"fake\")",
						Purpose: truck.PurposeWork, TaggedBy: truck.TaggedByYou, Note: "Fake client, \"big\" one",
						Distance: &distance,
					},
					{
						Number: 201, StartedAt: time.Date(2026, 12, 3, 1, 0, 0, 0, time.UTC),
						EndedAt: time.Date(2026, 12, 3, 1, 30, 0, 0, time.UTC),
						To:      "@fake", Purpose: truck.PurposeWork, TaggedBy: truck.TaggedByRam,
						Note: "-pretend", From: "+1 Fake Rd",
					},
					{
						Number: 202, StartedAt: time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC),
						EndedAt: time.Date(2026, 12, 4, 15, 10, 0, 0, time.UTC),
						From:    "\tFake tab", To: "\rFake return",
					},
				},
				WorkDistance: 12.34, Personal: 5, Untagged: 0.05,
			}
		})

		download := func(query string) *httptest.ResponseRecorder {
			return ask(http.MethodGet, "/api/truck/mileage.csv?"+query, "", "", true)
		}

		It("is a CSV of each trip and the totals, in the app's time zone", func() {
			recorder := download("from=2026-12-01&to=2026-12-31&zone=America/New_York&only=all")

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Header().Get("Content-Type")).To(Equal("text/csv; charset=utf-8"))
			Expect(recorder.Body.String()).To(Equal("\xef\xbb\xbf" +
				"Date,Set off,Arrived,From,To,Purpose,Marked by,Note,Distance (km)\r\n" +
				"2026-12-02,09:05,09:40,\"Fake Home · 1 Pretend St, Faketown\",\"'=HYPERLINK(\"\"fake\"\")\",Work,You,\"Fake client, \"\"big\"\" one\",12.3\r\n" +
				"2026-12-02,20:00,20:30,'+1 Fake Rd,'@fake,Work,Ram's trip report,'-pretend,\r\n" +
				"2026-12-04,10:00,10:10,'\tFake tab,\"'Fake return\",,,,\r\n" +
				"\r\n" +
				"Work total,,,,,,,,12.3\r\n" +
				"Personal total,,,,,,,,5.0\r\n" +
				"Not marked total,,,,,,,,0.1\r\n" +
				"All driving,,,,,,,,17.4\r\n"))
		})

		It("asks the truck for the days from midnight to midnight in the app's zone", func() {
			download("from=2026-12-01&to=2026-12-31&zone=America/New_York&only=work")

			Expect(ramTruck.mileageLogsAsked).To(Equal([]mileageAsked{{
				from:     time.Date(2026, 12, 1, 0, 0, 0, 0, eastern),
				to:       time.Date(2027, 1, 1, 0, 0, 0, 0, eastern),
				onlyWork: true,
			}}))
		})

		It("lists every trip when only isn't given", func() {
			download("from=2026-12-01&to=2026-12-01&zone=America/New_York")

			Expect(ramTruck.mileageLogsAsked[0].onlyWork).To(BeFalse())
		})

		It("is never kept by the browser, and comes as a download", func() {
			recorder := download("from=2026-12-01&to=2026-12-31&zone=America/New_York")

			Expect(recorder.Header().Get("Cache-Control")).To(Equal("no-store"))
			Expect(recorder.Header().Get("Content-Disposition")).To(Equal(`attachment; filename="mileage-2026-12.csv"`))
		})

		DescribeTable("names the file for the month or the days it covers",
			func(query, name string) {
				recorder := download(query + "&zone=America/New_York")

				Expect(recorder.Header().Get("Content-Disposition")).To(Equal(`attachment; filename="` + name + `"`))
			},
			Entry("a whole month", "from=2026-02-01&to=2026-02-28", "mileage-2026-02.csv"),
			Entry("part of a month", "from=2026-12-01&to=2026-12-15", "mileage-2026-12-01-to-2026-12-15.csv"),
			Entry("across two months", "from=2026-11-01&to=2026-12-31", "mileage-2026-11-01-to-2026-12-31.csv"),
			Entry("across a new year", "from=2026-12-01&to=2027-01-31", "mileage-2026-12-01-to-2027-01-31.csv"),
		)

		It("never logs a trip's places or notes, even when the truck fails", func() {
			download("from=2026-12-01&to=2026-12-31&zone=America/New_York")
			ramTruck.mileageLogError = errors.New("fake database trouble")
			download("from=2026-12-01&to=2026-12-31&zone=America/New_York")

			Expect(logs.String()).NotTo(ContainSubstring("Pretend St"))
			Expect(logs.String()).NotTo(ContainSubstring("Fake client"))
		})

		It("answers bad_zone for a zone it doesn't know", func() {
			recorder := download("from=2026-12-01&to=2026-12-31&zone=Fake/Nowhere")

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorIn(recorder)).To(Equal("bad_zone"))
		})

		DescribeTable("answers bad_range for days or a filter it can't use",
			func(query string) {
				recorder := download(query + "&zone=America/New_York")

				Expect(recorder.Code).To(Equal(http.StatusBadRequest))
				Expect(errorIn(recorder)).To(Equal("bad_range"))
				Expect(ramTruck.mileageLogsAsked).To(BeEmpty())
			},
			Entry("no days", ""),
			Entry("no last day", "from=2026-12-01"),
			Entry("a day that isn't a date", "from=2026-12-01&to=soon"),
			Entry("a last day before the first", "from=2026-12-02&to=2026-12-01"),
			Entry("more than 366 days", "from=2026-01-01&to=2027-01-02"),
			Entry("another filter", "from=2026-12-01&to=2026-12-31&only=fun"),
		)

		It("takes a whole leap year", func() {
			Expect(download("from=2028-01-01&to=2028-12-31&zone=America/New_York").Code).To(Equal(http.StatusOK))
		})

		It("reports trouble like any Ram call", func() {
			ramTruck.mileageLogError = uconnect.ErrSessionExpired

			Expect(download("from=2026-12-01&to=2026-12-31").Code).To(Equal(http.StatusUnauthorized))
		})

		It("needs the device cookie, like every endpoint", func() {
			recorder := ask(http.MethodGet, "/api/truck/mileage.csv?from=2026-12-01&to=2026-12-31", "", "", false)

			Expect(recorder.Code).To(Equal(http.StatusUnauthorized))
			Expect(ramTruck.mileageLogsAsked).To(BeEmpty())
		})
	})

	Describe("the JSON log", func() {
		var eastern *time.Location

		BeforeEach(func() {
			var err error
			eastern, err = time.LoadLocation("America/New_York")
			Expect(err).NotTo(HaveOccurred())
			distance := 12.5
			share := 0.6
			cost := 100.0
			workCost := 60.0
			ramTruck.mileageLog = truck.MileageLog{
				DistanceUnit: "km",
				Entries: []truck.MileageEntry{{
					Number: 200, StartedAt: time.Date(2026, 12, 2, 14, 5, 0, 0, time.UTC),
					EndedAt: time.Date(2026, 12, 2, 14, 40, 0, 0, time.UTC),
					From:    "Fake Home", To: "Fake Client",
					Note: "Fake visit", Distance: &distance, SuggestedPurpose: truck.PurposeWork,
				}},
				WorkDistance: 30, Personal: 10, Untagged: 10,
				WorkUse: &truck.WorkUse{Distance: 50, WorkDistance: 30, WorkShare: share,
					FuelCost: &cost, WorkFuelCost: &workCost},
			}
		})

		get := func(query string) *httptest.ResponseRecorder {
			request := httptest.NewRequest(http.MethodGet, "/api/truck/mileage?"+query, nil)
			recorder := httptest.NewRecorder()
			handler := server.MileageLogHandler(ramTruck, slog.New(slog.NewTextHandler(logs, nil)))
			handler.ServeHTTP(recorder, request)
			return recorder
		}

		It("answers the log, work use and suggestions as JSON, never kept", func() {
			recorder := get("from=2026-12-01&to=2026-12-31&zone=America/New_York&only=all")

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Header().Get("Content-Type")).To(Equal("application/json"))
			Expect(recorder.Header().Get("Cache-Control")).To(Equal("no-store"))
			Expect(recorder.Body.String()).To(MatchJSON(`{
				"distanceUnit": "km",
				"entries": [{"number": 200, "startedAt": "2026-12-02T14:05:00Z", "endedAt": "2026-12-02T14:40:00Z",
					"from": "Fake Home", "to": "Fake Client", "purpose": "", "taggedBy": "",
					"note": "Fake visit", "distance": 12.5, "suggestedPurpose": "work"}],
				"workDistance": 30, "personal": 10, "untagged": 10,
				"workUse": {"distance": 50, "workDistance": 30, "workShare": 0.6,
					"fuelCost": 100, "workFuelCost": 60}
			}`))
			Expect(ramTruck.mileageLogsAsked).To(Equal([]mileageAsked{{
				from:     time.Date(2026, 12, 1, 0, 0, 0, 0, eastern),
				to:       time.Date(2027, 1, 1, 0, 0, 0, 0, eastern),
				onlyWork: false,
			}}))
		})

		It("asks for only work trips when told", func() {
			get("from=2026-12-01&to=2026-12-31&zone=America/New_York&only=work")

			Expect(ramTruck.mileageLogsAsked[0].onlyWork).To(BeTrue())
		})

		It("answers bad_zone for a zone it doesn't know", func() {
			recorder := get("from=2026-12-01&to=2026-12-31&zone=Fake/Nowhere")

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorIn(recorder)).To(Equal("bad_zone"))
			Expect(ramTruck.mileageLogsAsked).To(BeEmpty())
		})

		DescribeTable("answers bad_range for days or a filter it can't use",
			func(query string) {
				recorder := get(query + "&zone=America/New_York")

				Expect(recorder.Code).To(Equal(http.StatusBadRequest))
				Expect(errorIn(recorder)).To(Equal("bad_range"))
				Expect(ramTruck.mileageLogsAsked).To(BeEmpty())
			},
			Entry("no days", ""),
			Entry("no last day", "from=2026-12-01"),
			Entry("a day that isn't a date", "from=2026-12-01&to=soon"),
			Entry("a last day before the first", "from=2026-12-02&to=2026-12-01"),
			Entry("more than 366 days", "from=2026-01-01&to=2027-01-02"),
			Entry("another filter", "from=2026-12-01&to=2026-12-31&only=fun"),
		)

		It("reports trouble like any Ram call", func() {
			ramTruck.mileageLogError = uconnect.ErrSessionExpired

			Expect(get("from=2026-12-01&to=2026-12-31&zone=America/New_York").Code).To(Equal(http.StatusUnauthorized))
		})
	})
})
