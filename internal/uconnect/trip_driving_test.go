package uconnect_test

import (
	"context"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/uconnect"
)

var _ = Describe("How a trip went", func() {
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

	drivingOf := func(fields string) *uconnect.TripDriving {
		body := `{"Data": {"tripId": "204", "startTime": 1000, "endTime": 2000`
		if fields != "" {
			body += ", " + fields
		}
		cloud.Answer(lastTripPath, answerWith(body+`}}`))
		trip, err := api.LastTrip(ctx, access, fakeVIN)
		Expect(err).NotTo(HaveOccurred())
		return trip.Driving
	}

	count := func(n int) *int { return &n }
	number := func(n float64) *float64 { return &n }

	It("reads idle time, hard brakes, launches and corners, day and night, and styles", func() {
		driving := drivingOf(`"idleTime": 147000, "numHardBraking": 2, "numHardAcceleration": 1,
			"numHardCornering": 0, "dayDrive": 79.26, "nightDrive": 20.74,
			"driveStyles": [{"style": "Normal", "duration": 600000}]`)

		Expect(driving).To(Equal(&uconnect.TripDriving{
			IdleSeconds:      number(147),
			HardBraking:      count(2),
			HardAcceleration: count(1),
			HardCornering:    count(0),
			DayPercent:       number(79.26),
			NightPercent:     number(20.74),
			Styles:           []uconnect.DriveStyle{{Style: "Normal", Seconds: 600}},
		}))
	})

	It("has nothing to say when the report scored nothing", func() {
		Expect(drivingOf("")).To(BeNil())
	})

	It("reads a trip by number the same way", func() {
		cloud.Answer("/api/v2/accounts/fake-uid/vehicles/"+fakeVIN+"/tripreport/trips/199/",
			answerWith(`{"trips": [{"tripId": "199", "startTime": 1000, "endTime": 2000, "numHardBraking": 3}]}`))
		trip, err := api.Trip(ctx, access, fakeVIN, 199)
		Expect(err).NotTo(HaveOccurred())
		Expect(trip.Driving).To(Equal(&uconnect.TripDriving{HardBraking: count(3)}))
	})

	DescribeTable("leaves out a figure the report doesn't really have",
		func(fields string) {
			Expect(drivingOf(fields)).To(BeNil())
		},
		Entry("an idle time of -1", `"idleTime": -1`),
		Entry("a negative count", `"numHardBraking": -1`),
		Entry("a count that isn't whole", `"numHardAcceleration": 1.5`),
		Entry("a count that isn't a number", `"numHardCornering": "lots"`),
		Entry("a night share of -1", `"nightDrive": -1`),
		Entry("a day share over 100", `"dayDrive": 140`),
		Entry("styles that aren't a list", `"driveStyles": "Normal"`),
		Entry("a style with no name", `"driveStyles": [{"style": "", "duration": 1000}]`),
		Entry("a style with no time", `"driveStyles": [{"style": "Normal", "duration": -1}]`),
		Entry("a null style", `"driveStyles": [{"style": null, "duration": 1000}]`),
	)

	Describe("whether the trip report calls it a work trip", func() {
		businessOf := func(fields string) *bool {
			body := `{"Data": {"tripId": "204", "startTime": 1000, "endTime": 2000`
			if fields != "" {
				body += ", " + fields
			}
			cloud.Answer(lastTripPath, answerWith(body+`}}`))
			trip, err := api.LastTrip(ctx, access, fakeVIN)
			Expect(err).NotTo(HaveOccurred())
			return trip.BusinessByRam
		}

		It("keeps a yes", func() {
			Expect(businessOf(`"isBusinessTrip": true`)).To(HaveValue(BeTrue()))
		})

		It("keeps a no apart from not saying", func() {
			Expect(businessOf(`"isBusinessTrip": false`)).To(HaveValue(BeFalse()))
			Expect(businessOf(``)).To(BeNil())
		})

		It("treats anything else as not saying", func() {
			Expect(businessOf(`"isBusinessTrip": "maybe"`)).To(BeNil())
		})
	})

	It("keeps the figures it has when others are missing", func() {
		Expect(drivingOf(`"numHardBraking": 0, "nightDrive": -1`)).To(Equal(&uconnect.TripDriving{HardBraking: count(0)}))
	})
})
