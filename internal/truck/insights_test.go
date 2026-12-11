package truck_test

import (
	"context"
	"strconv"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/store"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

var _ = Describe("Truck.Insights", func() {
	const vin = "FAKEVIN0000000001"
	var (
		keeper   *fakeKeeper
		trips    *failingStatsStore
		ramTruck *truck.Truck
		ctx      context.Context
		eastern  *time.Location
		now      time.Time
		number   int
	)

	BeforeEach(func() {
		keeper = &fakeKeeper{access: uconnect.Access{UID: "fake-uid"}}
		ramAPI := &fakeRamAPI{vehicles: []uconnect.Vehicle{{VIN: vin}}}
		trips = &failingStatsStore{Memory: store.NewMemory()}
		ramTruck = truck.New(keeper, ramAPI, trips, &fakeMapMaker{})
		ctx = context.Background()
		eastern = time.FixedZone("Fake Eastern", -5*60*60)
		// A Tuesday, so this week started yesterday and last week on Nov 30.
		now = time.Date(2026, 12, 8, 15, 0, 0, 0, eastern)
		number = 0
	})

	at := func(day, hour int) time.Time {
		return time.Date(2026, 12, day, hour, 0, 0, 0, eastern)
	}
	count := func(n int) *int { return &n }
	number64 := func(n float64) *float64 { return &n }

	saveDrive := func(startedAt time.Time, kilometres float64, minutes int, driving *uconnect.TripDriving) {
		number++
		trip := uconnect.Trip{
			ID:        strconv.Itoa(number),
			StartedAt: startedAt.UTC(),
			EndedAt:   startedAt.Add(time.Duration(minutes) * time.Minute).UTC(),
			Distance:  &uconnect.Measurement{Value: kilometres, Unit: "km"},
			Driving:   driving,
		}
		Expect(trips.SaveTrip(ctx, vin, number, trip)).To(Succeed())
	}

	insightsNow := func() truck.Insights {
		insights, err := ramTruck.Insights(ctx, now)
		Expect(err).NotTo(HaveOccurred())
		return insights
	}

	It("has empty weeks starting on Mondays when nothing is saved", func() {
		insights := insightsNow()
		Expect(insights.DistanceUnit).To(Equal("km"))
		Expect(insights.ThisWeek).To(Equal(truck.WeekInsights{Start: at(7, 0)}))
		Expect(insights.LastWeek).To(Equal(truck.WeekInsights{Start: at(7, 0).AddDate(0, 0, -7)}))
	})

	It("adds up the hard brakes, launches and corners and scores the week", func() {
		saveDrive(at(7, 9), 30, 30, &uconnect.TripDriving{HardBraking: count(1), HardAcceleration: count(1), HardCornering: count(0)})
		saveDrive(at(8, 9), 20, 30, &uconnect.TripDriving{HardBraking: count(1)})

		week := insightsNow().ThisWeek
		Expect(week.Drives).To(Equal(2))
		Expect(week.Scored).To(Equal(2))
		Expect(week.Distance).To(Equal(50.0))
		Expect(week.HardBraking).To(Equal(2))
		Expect(week.HardAcceleration).To(Equal(1))
		Expect(week.HardCornering).To(Equal(0))
		Expect(*week.HardPer100).To(BeNumerically("~", 6.0))
		Expect(week.Smoothness).To(Equal(count(40)))
	})

	It("gives a perfect week 100", func() {
		saveDrive(at(7, 9), 12, 20, &uconnect.TripDriving{HardBraking: count(0)})
		Expect(insightsNow().ThisWeek.Smoothness).To(Equal(count(100)))
	})

	It("never scores below zero", func() {
		saveDrive(at(7, 9), 10, 20, &uconnect.TripDriving{HardBraking: count(20)})
		Expect(insightsNow().ThisWeek.Smoothness).To(Equal(count(0)))
	})

	It("keeps short drives' hard events in the counts but out of the rate", func() {
		saveDrive(at(7, 9), 1.5, 5, &uconnect.TripDriving{HardBraking: count(2)})
		saveDrive(at(7, 10), 12, 20, &uconnect.TripDriving{HardBraking: count(0)})

		week := insightsNow().ThisWeek
		Expect(week.HardBraking).To(Equal(2))
		Expect(*week.HardPer100).To(BeNumerically("==", 0))
		Expect(week.Smoothness).To(Equal(count(100)))
	})

	It("gives a rate but no score until the week has 10 km of rated driving", func() {
		saveDrive(at(7, 9), 3, 10, &uconnect.TripDriving{HardBraking: count(1)})

		week := insightsNow().ThisWeek
		Expect(*week.HardPer100).To(BeNumerically("~", 33.33, 0.01))
		Expect(week.Smoothness).To(BeNil())
	})

	It("counts drives saved without the report's scoring but scores only the others", func() {
		saveDrive(at(7, 9), 40, 30, nil)
		saveDrive(at(7, 12), 3, 10, &uconnect.TripDriving{HardBraking: count(0)})

		week := insightsNow().ThisWeek
		Expect(week.Drives).To(Equal(2))
		Expect(week.Scored).To(Equal(1))
		Expect(week.Distance).To(Equal(3.0))
		Expect(week.Smoothness).To(BeNil())
	})

	It("works out idling and night driving as shares of driving time", func() {
		saveDrive(at(7, 9), 10, 10, &uconnect.TripDriving{IdleSeconds: number64(120), NightPercent: number64(0)})
		saveDrive(at(7, 18), 10, 30, &uconnect.TripDriving{IdleSeconds: number64(60), NightPercent: number64(100)})
		saveDrive(at(7, 20), 10, 20, &uconnect.TripDriving{HardBraking: count(0)})

		week := insightsNow().ThisWeek
		Expect(*week.IdlePercent).To(BeNumerically("~", 7.5))
		Expect(*week.NightPercent).To(BeNumerically("~", 75))
	})

	It("never counts more idling than the drive lasted", func() {
		saveDrive(at(7, 9), 10, 10, &uconnect.TripDriving{IdleSeconds: number64(9999)})
		Expect(*insightsNow().ThisWeek.IdlePercent).To(BeNumerically("==", 100))
	})

	It("leaves a drive with no length out of the time shares", func() {
		saveDrive(at(7, 9), 10, 0, &uconnect.TripDriving{IdleSeconds: number64(60), NightPercent: number64(50)})

		week := insightsNow().ThisWeek
		Expect(week.IdlePercent).To(BeNil())
		Expect(week.NightPercent).To(BeNil())
	})

	It("splits the weeks at Monday midnight in the app's time zone and leaves out older drives", func() {
		saveDrive(at(6, 23), 12, 20, &uconnect.TripDriving{HardBraking: count(1)})
		saveDrive(at(7, 0), 12, 20, &uconnect.TripDriving{HardBraking: count(0)})
		saveDrive(time.Date(2026, 11, 29, 23, 0, 0, 0, eastern), 12, 20, &uconnect.TripDriving{HardCornering: count(1)})

		insights := insightsNow()
		Expect(insights.ThisWeek.Drives).To(Equal(1))
		Expect(insights.LastWeek.Drives).To(Equal(1))
		Expect(insights.LastWeek.HardBraking).To(Equal(1))
		Expect(insights.LastWeek.HardCornering).To(Equal(0))
	})

	It("passes on trouble signing in", func() {
		keeper.accessError = uconnect.ErrSessionExpired
		_, err := ramTruck.Insights(ctx, now)
		Expect(err).To(MatchError(uconnect.ErrSessionExpired))
	})

	It("passes on trouble reading the saved trips", func() {
		trips.sinceError = store.ErrUnavailable
		_, err := ramTruck.Insights(ctx, now)
		Expect(err).To(MatchError(store.ErrUnavailable))
	})
})
