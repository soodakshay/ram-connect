package truck_test

import (
	"context"
	"io"
	"log/slog"
	"strconv"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"

	"ram-connect/internal/store"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

// failingStatsStore is the memory store, failing to list trips for stats
// when told.
type failingStatsStore struct {
	*store.Memory
	sinceError error
}

func (f *failingStatsStore) SavedTripsSince(ctx context.Context, vin string, since time.Time) ([]uconnect.Trip, error) {
	if f.sinceError != nil {
		return nil, f.sinceError
	}
	return f.Memory.SavedTripsSince(ctx, vin, since)
}

var _ = Describe("Truck.Stats", func() {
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
		// A Tuesday, so this week started yesterday.
		now = time.Date(2026, 12, 8, 15, 0, 0, 0, eastern)
		number = 0
	})

	at := func(month time.Month, day, hour, minute int) time.Time {
		return time.Date(2026, month, day, hour, minute, 0, 0, eastern)
	}

	saveDrive := func(startedAt time.Time, kilometres, litres float64, minutes int) uconnect.Trip {
		number++
		trip := uconnect.Trip{
			ID:        strconv.Itoa(number),
			StartedAt: startedAt.UTC(),
			EndedAt:   startedAt.Add(time.Duration(minutes) * time.Minute).UTC(),
			Distance:  &uconnect.Measurement{Value: kilometres, Unit: "km"},
			FuelUsed:  &uconnect.Measurement{Value: litres, Unit: "L"},
		}
		Expect(trips.SaveTrip(ctx, vin, number, trip)).To(Succeed())
		return trip
	}

	statsNow := func() truck.Stats {
		stats, err := ramTruck.Stats(ctx, now)
		Expect(err).NotTo(HaveOccurred())
		return stats
	}

	Context("with no saved trips", func() {
		It("has empty totals, twelve empty weeks and months, and no drives", func() {
			stats := statsNow()

			Expect(stats.Trips).To(BeZero())
			Expect(stats.OldestTrip).To(BeNil())
			Expect(stats.DistanceUnit).To(Equal("km"))
			Expect(stats.FuelUnit).To(Equal("L"))
			Expect(stats.Week).To(Equal(truck.Totals{}))
			Expect(stats.Year).To(Equal(truck.Totals{}))
			Expect(stats.Weeks).To(HaveLen(12))
			Expect(stats.Months).To(HaveLen(12))
			Expect(stats.Drives).To(BeEmpty())
			Expect(stats.Drives).NotTo(BeNil())
			Expect(stats.Best).To(BeNil())
			Expect(stats.Worst).To(BeNil())
		})
	})

	Context("with one drive this week", func() {
		var drive uconnect.Trip

		BeforeEach(func() {
			drive = saveDrive(at(time.December, 7, 8, 0), 10, 1.2, 15)
		})

		It("counts it in the week, the month and the year", func() {
			stats := statsNow()

			oneDrive := truck.Totals{Trips: 1, Distance: 10, Seconds: 15 * 60, Fuel: 1.2, Economy: economyOf(12.0)}
			Expect(stats.Week).To(matchTotals(oneDrive))
			Expect(stats.Month).To(matchTotals(oneDrive))
			Expect(stats.Year).To(matchTotals(oneDrive))
			Expect(stats.Weeks[11].Totals).To(matchTotals(oneDrive))
			Expect(stats.Months[11].Totals).To(matchTotals(oneDrive))
			Expect(stats.Weeks[10].Trips).To(BeZero())
		})

		It("says what the numbers are based on", func() {
			stats := statsNow()

			Expect(stats.Trips).To(Equal(1))
			Expect(*stats.OldestTrip).To(BeTemporally("==", drive.StartedAt))
		})

		It("is both the best and the worst drive", func() {
			stats := statsNow()

			Expect(stats.Drives).To(HaveLen(1))
			Expect(stats.Drives[0].ID).To(Equal(drive.ID))
			Expect(stats.Drives[0].Economy).To(BeNumerically("~", 12, 0.001))
			Expect(stats.Best.ID).To(Equal(drive.ID))
			Expect(stats.Worst.ID).To(Equal(drive.ID))
		})
	})

	It("starts weeks on Monday and months on the 1st, in the app's time zone", func() {
		stats := statsNow()

		Expect(stats.Weeks[11].Start).To(BeTemporally("==", at(time.December, 7, 0, 0)))
		Expect(stats.Weeks[0].Start).To(BeTemporally("==", at(time.September, 21, 0, 0)))
		Expect(stats.Months[11].Start).To(BeTemporally("==", at(time.December, 1, 0, 0)))
		Expect(stats.Months[0].Start).To(BeTemporally("==", at(time.January, 1, 0, 0)))
	})

	It("puts a late Sunday drive in last week, even when it was Monday in UTC", func() {
		saveDrive(at(time.December, 6, 23, 30), 5, 0.6, 10)
		saveDrive(at(time.December, 7, 0, 0), 8, 0.9, 12)

		stats := statsNow()

		Expect(stats.Week.Trips).To(Equal(1))
		Expect(stats.Week.Distance).To(BeNumerically("~", 8, 0.001))
		Expect(stats.Weeks[10].Trips).To(Equal(1))
		Expect(stats.Weeks[10].Distance).To(BeNumerically("~", 5, 0.001))
	})

	It("puts the last minute of November in November", func() {
		saveDrive(at(time.November, 30, 23, 59), 5, 0.6, 10)
		saveDrive(at(time.December, 1, 0, 0), 8, 0.9, 12)

		stats := statsNow()

		Expect(stats.Month.Trips).To(Equal(1))
		Expect(stats.Months[10].Trips).To(Equal(1))
		Expect(stats.Months[11].Trips).To(Equal(1))
		Expect(stats.Year.Trips).To(Equal(2))
	})

	It("leaves out drives from before the oldest period it shows", func() {
		saveDrive(time.Date(2025, time.December, 31, 12, 0, 0, 0, eastern), 50, 6, 40)
		saveDrive(at(time.January, 2, 12, 0), 20, 2.4, 20)

		stats := statsNow()

		Expect(stats.Trips).To(Equal(1))
		Expect(stats.Year.Distance).To(BeNumerically("~", 20, 0.001))
	})

	It("leaves short drives out of the drive-by-drive economy, but not out of the totals", func() {
		saveDrive(at(time.December, 7, 8, 0), 1.5, 0.3, 4)
		saveDrive(at(time.December, 7, 9, 0), 10, 1, 15)

		stats := statsNow()

		Expect(stats.Drives).To(HaveLen(1))
		Expect(stats.Drives[0].Distance).To(BeNumerically("~", 10, 0.001))
		Expect(stats.Best.Distance).To(BeNumerically("~", 10, 0.001))
		Expect(stats.Week.Trips).To(Equal(2))
		Expect(*stats.Week.Economy).To(BeNumerically("~", 1.3/11.5*100, 0.001))
	})

	It("leaves a drive without its fuel out of every economy", func() {
		number++
		noFuel := uconnect.Trip{
			ID:        strconv.Itoa(number),
			StartedAt: at(time.December, 7, 7, 0),
			EndedAt:   at(time.December, 7, 7, 30),
			Distance:  &uconnect.Measurement{Value: 30, Unit: "km"},
		}
		Expect(trips.SaveTrip(ctx, vin, number, noFuel)).To(Succeed())
		saveDrive(at(time.December, 7, 9, 0), 10, 1, 15)

		stats := statsNow()

		Expect(stats.Week.Distance).To(BeNumerically("~", 40, 0.001))
		Expect(*stats.Week.Economy).To(BeNumerically("~", 10, 0.001))
		Expect(stats.Drives).To(HaveLen(1))
	})

	It("lists the twelve newest drives and finds the thriftiest and the thirstiest", func() {
		for day := 1; day <= 14; day++ {
			saveDrive(at(time.November, day, 8, 0), 10, 1+float64(day)/10, 15)
		}

		stats := statsNow()

		Expect(stats.Drives).To(HaveLen(12))
		Expect(stats.Drives[0].StartedAt).To(BeTemporally("==", at(time.November, 14, 8, 0)))
		Expect(stats.Drives[11].StartedAt).To(BeTemporally("==", at(time.November, 3, 8, 0)))
		Expect(stats.Best.StartedAt).To(BeTemporally("==", at(time.November, 1, 8, 0)))
		Expect(stats.Worst.StartedAt).To(BeTemporally("==", at(time.November, 14, 8, 0)))
	})

	It("uses the units the trips come in", func() {
		number++
		Expect(trips.SaveTrip(ctx, vin, number, uconnect.Trip{
			ID: strconv.Itoa(number), StartedAt: at(time.December, 7, 8, 0), EndedAt: at(time.December, 7, 8, 9),
			Distance: &uconnect.Measurement{Value: 3, Unit: "mi"}, FuelUsed: &uconnect.Measurement{Value: 0.2, Unit: "gal"},
		})).To(Succeed())

		stats := statsNow()

		Expect(stats.DistanceUnit).To(Equal("mi"))
		Expect(stats.FuelUnit).To(Equal("gal"))
	})

	It("passes on trouble signing in", func() {
		keeper.accessError = uconnect.ErrSessionExpired

		_, err := ramTruck.Stats(ctx, now)

		Expect(err).To(MatchError(uconnect.ErrSessionExpired))
	})

	It("passes on trouble reading the saved trips", func() {
		trips.sinceError = store.ErrUnavailable

		_, err := ramTruck.Stats(ctx, now)

		Expect(err).To(MatchError(store.ErrUnavailable))
	})
})

var _ = Describe("Truck.Stats recap", func() {
	const vin = "FAKEVIN0000000001"
	var (
		keeper   *fakeKeeper
		ramAPI   *fakeRamAPI
		trips    *failingStatsStore
		fuel     *failingFuelStore
		tags     *failingTagStore
		ramTruck *truck.Truck
		ctx      context.Context
		eastern  *time.Location
		now      time.Time
		number   int
	)

	BeforeEach(func() {
		keeper = &fakeKeeper{access: uconnect.Access{UID: "fake-uid"}}
		ramAPI = &fakeRamAPI{vehicles: []uconnect.Vehicle{{VIN: vin}}}
		trips = &failingStatsStore{Memory: store.NewMemory()}
		fuel = &failingFuelStore{Memory: store.NewMemory()}
		tags = &failingTagStore{Memory: store.NewMemory()}
		eastern = time.FixedZone("Fake Eastern", -5*60*60)
		now = time.Date(2026, 12, 8, 15, 0, 0, 0, eastern)
		ramTruck = truck.New(keeper, ramAPI, trips, &fakeMapMaker{})
		ramTruck.WatchFuel(fuel, fuelClock{now: now}, slog.New(slog.NewTextHandler(io.Discard, nil)))
		ramTruck.KeepTripTags(tags)
		ctx = context.Background()
		number = 0
	})

	recapAt := func(month time.Month, day int) time.Time {
		return time.Date(2026, month, day, 9, 0, 0, 0, eastern)
	}

	recapSaveDrive := func(startedAt time.Time, kilometres, litres float64, business *bool) uconnect.Trip {
		number++
		trip := uconnect.Trip{
			ID:            strconv.Itoa(number),
			StartedAt:     startedAt.UTC(),
			EndedAt:       startedAt.Add(20 * time.Minute).UTC(),
			Distance:      &uconnect.Measurement{Value: kilometres, Unit: "km"},
			FuelUsed:      &uconnect.Measurement{Value: litres, Unit: "L"},
			BusinessByRam: business,
		}
		Expect(trips.SaveTrip(ctx, vin, number, trip)).To(Succeed())
		return trip
	}

	recapTag := func(trip uconnect.Trip, purpose string) {
		tripNumber, err := strconv.Atoi(trip.ID)
		Expect(err).NotTo(HaveOccurred())
		_, err = ramTruck.SetTripTag(ctx, tripNumber, store.TripTag{Purpose: purpose})
		Expect(err).NotTo(HaveOccurred())
	}

	recapSaveFillUp := func(at time.Time, litres, pricePerLitre float64) {
		Expect(fuel.Memory.SaveFillUp(ctx, vin, store.FillUp{
			At: at.UTC(), Litres: amount(litres), PricePerLitre: amount(pricePerLitre),
		})).To(Succeed())
	}

	recapStatsNow := func() truck.Stats {
		stats, err := ramTruck.Stats(ctx, now)
		Expect(err).NotTo(HaveOccurred())
		return stats
	}

	It("sums this month and averages the earlier months that had trips", func() {
		recapSaveDrive(recapAt(time.December, 2), 10, 1.2, nil)
		recapSaveDrive(recapAt(time.December, 5), 20, 2.4, nil)
		recapSaveFillUp(recapAt(time.December, 3), 40, 1.5)

		recapSaveDrive(recapAt(time.November, 10), 30, 3, nil)
		recapSaveFillUp(recapAt(time.November, 12), 10, 2)

		recapSaveDrive(recapAt(time.October, 10), 30, 3, nil)
		recapSaveFillUp(recapAt(time.October, 12), 10, 2)
		_, err := ramTruck.SetFuelSettings(ctx, store.FuelSettings{Currency: "CAD"})
		Expect(err).NotTo(HaveOccurred())

		stats := recapStatsNow()

		Expect(stats.Recap).NotTo(BeNil())
		recap := stats.Recap
		Expect(recap.Month).To(Equal("2026-12"))
		Expect(recap.Currency).To(Equal("CAD"))
		Expect(recap.Now).To(matchTotals(truck.Totals{Trips: 2, Distance: 30, Seconds: 2400, Fuel: 3.6, Economy: economyOf(12)}))
		Expect(recap.FuelCost).To(HaveValue(BeNumerically("~", 60, 0.001)))
		Expect(recap.WorkDistance).To(BeZero())
		Expect(recap.WorkShare).To(BeZero())
		Expect(recap.Months).To(Equal(2))
		Expect(recap.Before).To(matchTotals(truck.Totals{Trips: 1, Distance: 30, Seconds: 1200, Fuel: 3, Economy: economyOf(10)}))
		Expect(recap.BeforeFuelCost).To(HaveValue(BeNumerically("~", 20, 0.001)))
		Expect(recap.BeforeWorkDistance).To(BeZero())
		Expect(recap.BeforeWorkShare).To(BeZero())
	})

	It("counts work by the owner's tag first and then by Ram's flag", func() {
		work := recapSaveDrive(recapAt(time.December, 2), 10, 1, nil)
		recapTag(work, truck.PurposeWork)
		personalButRamWork := recapSaveDrive(recapAt(time.December, 3), 20, 2, recapBool(true))
		recapTag(personalButRamWork, truck.PurposePersonal)
		recapSaveDrive(recapAt(time.December, 4), 30, 3, recapBool(true))
		recapSaveDrive(recapAt(time.December, 5), 40, 4, recapBool(false))

		stats := recapStatsNow()

		Expect(stats.Recap).NotTo(BeNil())
		Expect(stats.Recap.Now.Distance).To(BeNumerically("~", 100, 0.001))
		Expect(stats.Recap.WorkDistance).To(BeNumerically("~", 40, 0.001))
		Expect(stats.Recap.WorkShare).To(BeNumerically("~", 0.4, 0.001))
	})

	It("says no earlier months when there are none", func() {
		recapSaveDrive(recapAt(time.December, 2), 10, 1, nil)

		stats := recapStatsNow()

		Expect(stats.Recap).NotTo(BeNil())
		Expect(stats.Recap.Months).To(BeZero())
		Expect(stats.Recap.Before).To(Equal(truck.Totals{}))
		Expect(stats.Recap.BeforeFuelCost).To(BeNil())
		Expect(stats.Recap.BeforeWorkDistance).To(BeZero())
		Expect(stats.Recap.BeforeWorkShare).To(BeZero())
	})

	It("leaves the costs out when no fill-up has a price", func() {
		recapSaveDrive(recapAt(time.December, 2), 10, 1, nil)
		Expect(fuel.Memory.SaveFillUp(ctx, vin, store.FillUp{
			At: recapAt(time.December, 3).UTC(), Litres: amount(40),
		})).To(Succeed())
		recapSaveDrive(recapAt(time.November, 10), 10, 1, nil)

		stats := recapStatsNow()

		Expect(stats.Recap).NotTo(BeNil())
		Expect(stats.Recap.FuelCost).To(BeNil())
		Expect(stats.Recap.BeforeFuelCost).To(BeNil())
		Expect(stats.Recap.Months).To(Equal(1))
	})

	It("has no recap when this month has no trips", func() {
		recapSaveDrive(recapAt(time.November, 10), 10, 1, nil)

		stats := recapStatsNow()

		Expect(stats.Recap).To(BeNil())
	})

	It("fails when the tags can't be read", func() {
		tags.readError = errFuelTrouble

		_, err := ramTruck.Stats(ctx, now)

		Expect(err).To(HaveOccurred())
	})

	It("fails when the fill-ups can't be read", func() {
		fuel.fillUpsError = errFuelTrouble

		_, err := ramTruck.Stats(ctx, now)

		Expect(err).To(HaveOccurred())
	})
})

func economyOf(litresPer100 float64) *float64 {
	return &litresPer100
}

func recapBool(value bool) *bool { return &value }

// matchTotals compares totals with some room for floating point sums.
func matchTotals(expected truck.Totals) OmegaMatcher {
	economy := BeNil()
	if expected.Economy != nil {
		economy = PointTo(BeNumerically("~", *expected.Economy, 0.001))
	}
	return MatchAllFields(Fields{
		"Trips":    Equal(expected.Trips),
		"Distance": BeNumerically("~", expected.Distance, 0.001),
		"Seconds":  Equal(expected.Seconds),
		"Fuel":     BeNumerically("~", expected.Fuel, 0.001),
		"Economy":  economy,
	})
}
