package uconnect_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/uconnect"
)

const lastTripPath = "/api/v2/accounts/fake-uid/vehicles/" + fakeVIN + "/tripreport/trips/last/"

// A trip shaped like a real answer, with made-up
// places.
const fakeLastTrip = `{
	"userVin": "FAKEVIN0000000001", "EventID": "TripReport", "Version": "1.0", "Timestamp": 1700000841256,
	"Data": {
		"tripId": "42", "travelDate": 1700000086298,
		"startTime": 1700000086298, "endTime": 1700000614632,
		"localStartTime": "2023-11-14T17:14:46.298-05:00[America/New_York]",
		"distance": 5.5, "duration": 600000, "topSpeed": 64, "averageSpeed": 33,
		"fuelEfficiency": 11, "totalFuelConsumption": 0.5, "energyEfficiency": -1,
		"startLocation": {"latitude": 1.5, "longitude": 2.5, "locationName": "Fake Place", "timezone": "Fake/Zone",
			"address": {"country": "Fakeland", "countryCode": "FK", "freeformAddress": "12 Fake St, Faketown FK 00000",
				"municipality": "Faketown", "postalCode": "00000", "streetName": "Fake St", "streetNumber": "12"}},
		"endLocation": {"latitude": 3.5, "longitude": 4.5, "locationName": null,
			"address": {"freeformAddress": "34 Pretend Ave, Faketown", "municipality": "Faketown",
				"streetName": "Pretend Ave", "streetNumber": 34}},
		"fullLocation": [
			{"latitude": 1.5, "longitude": 2.5, "timestamp": 1700000086298},
			{"latitude": 2.5, "longitude": 3.5, "timestamp": 1700000300000},
			{"latitude": 3.5, "longitude": 4.5, "timestamp": 1700000614632}
		],
		"encodedMapData": "fake-route"
	}
}`

var _ = Describe("VehicleAPI.LastTrip", func() {
	var (
		cloud  *fakeRamCloud
		api    *uconnect.VehicleAPI
		access uconnect.Access
		ctx    context.Context
	)

	BeforeEach(func() {
		cloud = newFakeRamCloud()
		DeferCleanup(cloud.Close)
		api = uconnect.NewVehicleAPI(cloud.Brand(), &http.Client{}, &fakeClock{now: time.Now()})
		access = uconnect.Access{UID: "fake-uid", Credentials: uconnect.Credentials{AccessKeyID: "FAKEACCESSKEY"}}
		ctx = context.Background()
	})

	It("gives the trip's times, distance, speeds, fuel, places and route", func() {
		cloud.Answer(lastTripPath, answerWith(fakeLastTrip))

		trip, err := api.LastTrip(ctx, access, fakeVIN)

		Expect(err).NotTo(HaveOccurred())
		Expect(trip).To(Equal(uconnect.Trip{
			ID:           "42",
			StartedAt:    time.UnixMilli(1700000086298).UTC(),
			EndedAt:      time.UnixMilli(1700000614632).UTC(),
			Distance:     &uconnect.Measurement{Value: 5.5, Unit: "km"},
			AverageSpeed: &uconnect.Measurement{Value: 33, Unit: "km/h"},
			TopSpeed:     &uconnect.Measurement{Value: 64, Unit: "km/h"},
			FuelUsed:     &uconnect.Measurement{Value: 0.5, Unit: "L"},
			Start:        &uconnect.TripPlace{Latitude: 1.5, Longitude: 2.5, Name: "Fake Place", Address: "12 Fake St, Faketown"},
			End:          &uconnect.TripPlace{Latitude: 3.5, Longitude: 4.5, Address: "34 Pretend Ave, Faketown"},
			Route:        []uconnect.RoutePoint{{Latitude: 1.5, Longitude: 2.5}, {Latitude: 2.5, Longitude: 3.5}, {Latitude: 3.5, Longitude: 4.5}},
		}))
	})

	It("asks with a signed GET", func() {
		cloud.Answer(lastTripPath, answerWith(fakeLastTrip))

		_, err := api.LastTrip(ctx, access, fakeVIN)

		Expect(err).NotTo(HaveOccurred())
		request, found := cloud.Request(lastTripPath)
		Expect(found).To(BeTrue())
		Expect(request.Method).To(Equal(http.MethodGet))
		Expect(request.Header.Get("Authorization")).To(HavePrefix("AWS4-HMAC-SHA256 Credential=FAKEACCESSKEY/"))
	})

	It("reads a trip ID sent as a number", func() {
		cloud.Answer(lastTripPath, answerWith(`{"Data": {"tripId": 201, "startTime": 1000, "endTime": 2000}}`))

		trip, err := api.LastTrip(ctx, access, fakeVIN)

		Expect(err).NotTo(HaveOccurred())
		Expect(trip.ID).To(Equal("201"))
	})

	It("leaves out figures the trip report doesn't have", func() {
		cloud.Answer(lastTripPath, answerWith(`{"Data": {"tripId": "202", "startTime": 1000, "endTime": 2000,
			"distance": -1, "averageSpeed": "NA", "topSpeed": null}}`))

		trip, err := api.LastTrip(ctx, access, fakeVIN)

		Expect(err).NotTo(HaveOccurred())
		Expect(trip.Distance).To(BeNil())
		Expect(trip.AverageSpeed).To(BeNil())
		Expect(trip.TopSpeed).To(BeNil())
		Expect(trip.FuelUsed).To(BeNil())
		encoded, _ := json.Marshal(trip)
		Expect(string(encoded)).To(MatchJSON(`{"id": "202",
			"startedAt": "1970-01-01T00:00:01Z", "endedAt": "1970-01-01T00:00:02Z"}`))
	})

	DescribeTable("says there's no trip when the answer can't be shown",
		func(answer string) {
			cloud.Answer(lastTripPath, answerWith(answer))

			_, err := api.LastTrip(ctx, access, fakeVIN)

			Expect(err).To(MatchError(uconnect.ErrNoTrip))
		},
		Entry("an empty answer", `{}`),
		Entry("no trip ID", `{"Data": {"tripId": null, "startTime": 1000, "endTime": 2000}}`),
		Entry("no start time", `{"Data": {"tripId": "203", "endTime": 2000}}`),
		Entry("no end time", `{"Data": {"tripId": "203", "startTime": 1000}}`),
	)

	It("says there's no trip when Ram has none on record", func() {
		cloud.Answer(lastTripPath, answerWithStatus(http.StatusNotFound))

		_, err := api.LastTrip(ctx, access, fakeVIN)

		Expect(err).To(MatchError(uconnect.ErrNoTrip))
	})

	It("fails when Ram can't be asked, without naming the VIN", func() {
		cloud.Answer(lastTripPath, answerWithStatus(http.StatusInternalServerError))

		_, err := api.LastTrip(ctx, access, fakeVIN)

		Expect(err).To(MatchError("reading the last trip: HTTP 500"))
	})
})

var _ = Describe("VehicleAPI.Trip", func() {
	const tripPath = "/api/v2/accounts/fake-uid/vehicles/" + fakeVIN + "/tripreport/trips/199/"

	var (
		cloud  *fakeRamCloud
		api    *uconnect.VehicleAPI
		access uconnect.Access
		ctx    context.Context
	)

	BeforeEach(func() {
		cloud = newFakeRamCloud()
		DeferCleanup(cloud.Close)
		api = uconnect.NewVehicleAPI(cloud.Brand(), &http.Client{}, &fakeClock{now: time.Now()})
		access = uconnect.Access{UID: "fake-uid", Credentials: uconnect.Credentials{AccessKeyID: "FAKEACCESSKEY"}}
		ctx = context.Background()
	})

	It("reads the trip with that number", func() {
		// Shaped like a real trip, with made-up places.
		cloud.Answer(tripPath, answerWith(`{"detailType": "fulltripdata", "trips": [{
			"tripId": "199", "startTime": 1796733676558, "endTime": 1796734277535,
			"distance": 2.88, "averageSpeed": 17.28, "topSpeed": 55.5, "totalFuelConsumption": 0.83,
			"startLocation": {"latitude": 1.5, "locationName": "Fake Place"}, "encodedMapData": "fake-route"}]}`))

		trip, err := api.Trip(ctx, access, fakeVIN, 199)

		Expect(err).NotTo(HaveOccurred())
		Expect(trip).To(Equal(uconnect.Trip{
			ID:           "199",
			StartedAt:    time.UnixMilli(1796733676558).UTC(),
			EndedAt:      time.UnixMilli(1796734277535).UTC(),
			Distance:     &uconnect.Measurement{Value: 2.88, Unit: "km"},
			AverageSpeed: &uconnect.Measurement{Value: 17.28, Unit: "km/h"},
			TopSpeed:     &uconnect.Measurement{Value: 55.5, Unit: "km/h"},
			FuelUsed:     &uconnect.Measurement{Value: 0.83, Unit: "L"},
		}))
		request, _ := cloud.Request(tripPath)
		Expect(request.Method).To(Equal(http.MethodGet))
	})

	DescribeTable("says there's no such trip",
		func(handler http.HandlerFunc) {
			cloud.Answer(tripPath, handler)

			_, err := api.Trip(ctx, access, fakeVIN, 199)

			Expect(err).To(MatchError(uconnect.ErrNoTrip))
		},
		Entry("when Ram answers 404", answerWithStatus(http.StatusNotFound)),
		Entry("when the list is empty", answerWith(`{"detailType": "fulltripdata", "trips": []}`)),
		Entry("when the trip has no times", answerWith(`{"trips": [{"tripId": "199"}]}`)),
	)

	It("fails when Ram can't be asked, without naming the VIN", func() {
		cloud.Answer(tripPath, answerWithStatus(http.StatusBadGateway))

		_, err := api.Trip(ctx, access, fakeVIN, 199)

		Expect(err).To(MatchError("reading a trip: HTTP 502"))
	})
})

var _ = Describe("A trip's places and route", func() {
	var (
		cloud  *fakeRamCloud
		api    *uconnect.VehicleAPI
		access uconnect.Access
		ctx    context.Context
	)

	BeforeEach(func() {
		cloud = newFakeRamCloud()
		DeferCleanup(cloud.Close)
		api = uconnect.NewVehicleAPI(cloud.Brand(), &http.Client{}, &fakeClock{now: time.Now()})
		access = uconnect.Access{UID: "fake-uid", Credentials: uconnect.Credentials{AccessKeyID: "FAKEACCESSKEY"}}
		ctx = context.Background()
	})

	lastTripWith := func(fields string) uconnect.Trip {
		cloud.Answer(lastTripPath, answerWith(`{"Data": {"tripId": "204", "startTime": 1000, "endTime": 2000, `+fields+`}}`))
		trip, err := api.LastTrip(ctx, access, fakeVIN)
		Expect(err).NotTo(HaveOccurred())
		return trip
	}

	DescribeTable("shortens the address to the street and town",
		func(address, wanted string) {
			trip := lastTripWith(`"startLocation": {"latitude": 1, "longitude": 2, "address": ` + address + `}`)

			Expect(trip.Start.Address).To(Equal(wanted))
		},
		Entry("with the whole street", `{"streetNumber": "12", "streetName": "Fake St", "municipality": "Faketown",
			"freeformAddress": "12 Fake St, Faketown FK 00000"}`, "12 Fake St, Faketown"),
		Entry("without a street number", `{"streetName": "Fake St", "municipality": "Faketown"}`, "Fake St, Faketown"),
		Entry("without a town", `{"streetNumber": "12", "streetName": "Fake St"}`, "12 Fake St"),
		Entry("from the one-line address when there's no street", `{"municipality": "Faketown",
			"freeformAddress": "Fake Highway, Faketown"}`, "Fake Highway, Faketown"),
		Entry("as just the town when that's all there is", `{"municipality": "Faketown"}`, "Faketown"),
		Entry("as nothing when there's no address", `null`, ""),
		Entry("as nothing when the address isn't the usual shape", `"somewhere"`, ""),
	)

	DescribeTable("leaves out a place it can't put on a map",
		func(place string) {
			trip := lastTripWith(`"startLocation": ` + place)

			Expect(trip.Start).To(BeNil())
		},
		Entry("no longitude", `{"latitude": 1, "locationName": "Fake Place"}`),
		Entry("no latitude", `{"longitude": 2}`),
		Entry("not the usual shape", `"Fake Place"`),
		Entry("null", `null`),
	)

	It("keeps the route's points that have both coordinates", func() {
		trip := lastTripWith(`"fullLocation": [{"latitude": 1, "longitude": 2}, {"latitude": 3},
			"not a point", {"latitude": "5.5", "longitude": "6.5"}]`)

		Expect(trip.Route).To(Equal([]uconnect.RoutePoint{{Latitude: 1, Longitude: 2}, {Latitude: 5.5, Longitude: 6.5}}))
	})

	It("has no route when Ram doesn't send a list of points", func() {
		trip := lastTripWith(`"fullLocation": "fake-route"`)

		Expect(trip.Route).To(BeNil())
		encoded, _ := json.Marshal(trip)
		Expect(string(encoded)).NotTo(ContainSubstring("route"))
	})

	It("thins a long route to 400 points, keeping where it started and ended", func() {
		points := make([]string, 1000)
		for index := range points {
			points[index] = fmt.Sprintf(`{"latitude": %d, "longitude": 0}`, index)
		}

		trip := lastTripWith(`"fullLocation": [` + strings.Join(points, ",") + `]`)

		Expect(trip.Route).To(HaveLen(400))
		Expect(trip.Route[0].Latitude).To(Equal(0.0))
		Expect(trip.Route[399].Latitude).To(Equal(999.0))
		for index := 1; index < len(trip.Route); index++ {
			Expect(trip.Route[index].Latitude).To(BeNumerically(">", trip.Route[index-1].Latitude))
		}
	})
})
