package truck_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/store"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

type fuelClock struct{ now time.Time }

func (c fuelClock) Now() time.Time { return c.now }

// failingFuelStore is the memory store, failing whichever call it's told
// to.
type failingFuelStore struct {
	*store.Memory
	saveReadingError  error
	readingsError     error
	fillUpsError      error
	saveFillUpError   error
	settingsError     error
	saveSettingsError error
	readingSaves      int
}

func (f *failingFuelStore) SaveFuelReading(ctx context.Context, vin string, reading store.FuelReading) error {
	f.readingSaves++
	if f.saveReadingError != nil {
		return f.saveReadingError
	}
	return f.Memory.SaveFuelReading(ctx, vin, reading)
}

func (f *failingFuelStore) FuelReadingsSince(ctx context.Context, vin string, since time.Time) ([]store.FuelReading, error) {
	if f.readingsError != nil {
		return nil, f.readingsError
	}
	return f.Memory.FuelReadingsSince(ctx, vin, since)
}

func (f *failingFuelStore) FillUpsSince(ctx context.Context, vin string, since time.Time) ([]store.FillUp, error) {
	if f.fillUpsError != nil {
		return nil, f.fillUpsError
	}
	return f.Memory.FillUpsSince(ctx, vin, since)
}

func (f *failingFuelStore) SaveFillUp(ctx context.Context, vin string, fillUp store.FillUp) error {
	if f.saveFillUpError != nil {
		return f.saveFillUpError
	}
	return f.Memory.SaveFillUp(ctx, vin, fillUp)
}

func (f *failingFuelStore) FuelSettings(ctx context.Context, vin string) (store.FuelSettings, error) {
	if f.settingsError != nil {
		return store.FuelSettings{}, f.settingsError
	}
	return f.Memory.FuelSettings(ctx, vin)
}

func (f *failingFuelStore) SaveFuelSettings(ctx context.Context, vin string, settings store.FuelSettings) error {
	if f.saveSettingsError != nil {
		return f.saveSettingsError
	}
	return f.Memory.SaveFuelSettings(ctx, vin, settings)
}

func amount(value float64) *float64 { return &value }

var errFuelTrouble = errors.New("the database is unavailable")

var _ = Describe("Fuel", func() {
	const vin = "FAKEVIN0000000001"
	var (
		keeper   *fakeKeeper
		ramAPI   *fakeRamAPI
		trips    *failingStatsStore
		fuel     *failingFuelStore
		tags     *failingTagStore
		ramTruck *truck.Truck
		logs     *bytes.Buffer
		ctx      context.Context
		eastern  *time.Location
		now      time.Time
	)

	BeforeEach(func() {
		keeper = &fakeKeeper{access: uconnect.Access{UID: "fake-uid", PIN: "1234"}}
		ramAPI = &fakeRamAPI{vehicles: []uconnect.Vehicle{{VIN: vin}}}
		trips = &failingStatsStore{Memory: store.NewMemory()}
		fuel = &failingFuelStore{Memory: store.NewMemory()}
		tags = &failingTagStore{Memory: store.NewMemory()}
		logs = &bytes.Buffer{}
		eastern = time.FixedZone("Fake Eastern", -5*60*60)
		now = time.Date(2026, 12, 9, 12, 0, 0, 0, eastern)
		ramTruck = truck.New(keeper, ramAPI, trips, &fakeMapMaker{})
		ramTruck.WatchFuel(fuel, fuelClock{now: now}, slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
		ramTruck.KeepTripTags(tags)
		ctx = context.Background()
	})

	at := func(month time.Month, day, hour int) time.Time {
		return time.Date(2026, month, day, hour, 0, 0, 0, eastern).UTC()
	}
	saveReading := func(reportedAt time.Time, percent float64) {
		Expect(fuel.Memory.SaveFuelReading(ctx, vin, store.FuelReading{ReportedAt: reportedAt, Percent: &percent})).To(Succeed())
	}
	saveLitres := func(reportedAt time.Time, litres float64) {
		Expect(fuel.Memory.SaveFuelReading(ctx, vin, store.FuelReading{ReportedAt: reportedAt, Litres: &litres})).To(Succeed())
	}
	saveTrip := func(number int, startedAt time.Time, kilometres, litres float64) {
		trip := uconnect.Trip{ID: strconv.Itoa(number), StartedAt: startedAt, EndedAt: startedAt.Add(20 * time.Minute),
			Distance: &uconnect.Measurement{Value: kilometres, Unit: "km"}, FuelUsed: &uconnect.Measurement{Value: litres, Unit: "L"}}
		Expect(trips.SaveTrip(ctx, vin, number, trip)).To(Succeed())
	}
	report := func() truck.FuelReport {
		fuelReport, err := ramTruck.Fuel(ctx, now)
		Expect(err).NotTo(HaveOccurred())
		return fuelReport
	}
	fillUpTimes := func() []time.Time {
		times := []time.Time{}
		for _, fillUp := range report().FillUps {
			times = append(times, fillUp.At)
		}
		return times
	}
	price := func(at time.Time, pricePerLitre float64) {
		Expect(ramTruck.SetFillUp(ctx, at.Unix(), truck.FillUpChange{PricePerLitre: &pricePerLitre})).To(Succeed())
	}
	setTank := func(litres float64) {
		_, err := ramTruck.SetFuelSettings(ctx, store.FuelSettings{TankLitres: &litres, Currency: "CAD"})
		Expect(err).NotTo(HaveOccurred())
	}

	Describe("saving readings as the status is read", func() {
		reportedAt := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)
		statusWithFuel := func(reportedAt time.Time, percent float64, amountUnit string) uconnect.Status {
			return uconnect.Status{
				Fuel:     uconnect.Fuel{Percent: &percent, Amount: &uconnect.Measurement{Value: 60, Unit: amountUnit}, ReportedAt: &reportedAt},
				Odometer: &uconnect.Measurement{Value: 12345, Unit: "km"},
			}
		}
		savedReadings := func() []store.FuelReading {
			saved, err := fuel.Memory.FuelReadingsSince(ctx, vin, time.Time{})
			Expect(err).NotTo(HaveOccurred())
			return saved
		}

		It("saves the tank and odometer from each new report", func() {
			ramAPI.status = statusWithFuel(reportedAt, 62, "l")

			_, err := ramTruck.Overview(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(savedReadings()).To(Equal([]store.FuelReading{
				{ReportedAt: reportedAt, Percent: amount(62), Litres: amount(60), Odometer: amount(12345)},
			}))
		})

		It("leaves out an amount that isn't in litres, and an odometer it wasn't sent", func() {
			status := statusWithFuel(reportedAt, 62, "gal")
			status.Odometer = nil
			ramAPI.status = status

			_, _ = ramTruck.Overview(ctx)

			Expect(savedReadings()).To(Equal([]store.FuelReading{{ReportedAt: reportedAt, Percent: amount(62)}}))
		})

		It("saves a report once, however often it's read, and skips older ones", func() {
			ramAPI.status = statusWithFuel(reportedAt, 62, "l")
			_, _ = ramTruck.Overview(ctx)
			_, _ = ramTruck.Overview(ctx)
			ramAPI.status = statusWithFuel(reportedAt.Add(-time.Hour), 70, "l")
			_, _ = ramTruck.Overview(ctx)

			Expect(fuel.readingSaves).To(Equal(1))
		})

		It("saves nothing when the report has no time or no level", func() {
			noTime := statusWithFuel(reportedAt, 62, "l")
			noTime.Fuel.ReportedAt = nil
			noLevel := uconnect.Status{Fuel: uconnect.Fuel{ReportedAt: &reportedAt}}
			for _, status := range []uconnect.Status{{}, noTime, noLevel} {
				ramAPI.status = status
				_, err := ramTruck.Overview(ctx)
				Expect(err).NotTo(HaveOccurred())
			}

			Expect(savedReadings()).To(BeEmpty())
		})

		It("still shows the status when the reading can't be saved, and tries again next time", func() {
			fuel.saveReadingError = errors.New("saving a fuel reading: the database is unavailable")
			ramAPI.status = statusWithFuel(reportedAt, 62, "l")

			overview, err := ramTruck.Overview(ctx)
			_, _ = ramTruck.Overview(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(overview.Status).To(Equal(ramAPI.status))
			Expect(fuel.readingSaves).To(Equal(2))
			Expect(logs.String()).To(ContainSubstring("Couldn't save a fuel reading"))
			Expect(logs.String()).NotTo(ContainSubstring(vin))
		})

		It("only notes it quietly when the app stopped waiting", func() {
			fuel.saveReadingError = context.Canceled
			ramAPI.status = statusWithFuel(reportedAt, 62, "l")

			_, _ = ramTruck.Overview(ctx)

			Expect(logs.String()).To(ContainSubstring("level=DEBUG"))
			Expect(logs.String()).NotTo(ContainSubstring("level=WARN"))
		})

		It("keeps no readings when nothing is watching", func() {
			unwatched := truck.New(keeper, ramAPI, store.NewMemory(), &fakeMapMaker{})
			ramAPI.status = statusWithFuel(reportedAt, 62, "l")

			_, err := unwatched.Overview(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(fuel.readingSaves).To(BeZero())
		})
	})

	Describe("spotting fill-ups", func() {
		It("counts a rise of 15% of the tank as one, at the fuller reading", func() {
			saveReading(at(12, 1, 9), 30)
			saveReading(at(12, 2, 9), 45)

			Expect(fillUpTimes()).To(Equal([]time.Time{at(12, 2, 9)}))
			Expect(report().FillUps[0].PercentAdded).To(HaveValue(Equal(15.0)))
		})

		It("doesn't count a smaller rise", func() {
			saveReading(at(12, 1, 9), 30)
			saveReading(at(12, 2, 9), 44)

			Expect(fillUpTimes()).To(BeEmpty())
		})

		It("doesn't count a blip the next report undoes soon after", func() {
			saveReading(at(12, 1, 9), 40)
			saveReading(at(12, 1, 10), 70)
			saveReading(at(12, 1, 13), 42)

			Expect(fillUpTimes()).To(BeEmpty())
		})

		It("goes by the odometer to tell a blip from driving the fill-up off", func() {
			reading := func(reportedAt time.Time, percent, odometer float64) {
				Expect(fuel.Memory.SaveFuelReading(ctx, vin, store.FuelReading{
					ReportedAt: reportedAt, Percent: &percent, Odometer: &odometer,
				})).To(Succeed())
			}
			reading(at(11, 1, 9), 40, 1000)
			reading(at(11, 1, 10), 70, 1000)
			reading(at(11, 3, 9), 42, 1010)
			reading(at(12, 1, 9), 20, 2000)
			reading(at(12, 1, 10), 90, 2000)
			reading(at(12, 2, 9), 20, 2400)

			Expect(fillUpTimes()).To(Equal([]time.Time{at(12, 1, 10)}))
		})

		It("counts a rise that holds after some driving", func() {
			saveReading(at(12, 1, 9), 20)
			saveReading(at(12, 2, 9), 90)
			saveReading(at(12, 3, 9), 60)

			Expect(fillUpTimes()).To(Equal([]time.Time{at(12, 2, 9)}))
		})

		It("goes by litres when the readings have no percent", func() {
			saveLitres(at(12, 1, 9), 30)
			saveLitres(at(12, 2, 9), 45)
			saveLitres(at(12, 3, 9), 43)
			saveLitres(at(12, 4, 9), 47)

			Expect(fillUpTimes()).To(Equal([]time.Time{at(12, 2, 9)}))
			fillUp := report().FillUps[0]
			Expect(fillUp.Litres).To(HaveValue(Equal(15.0)))
			Expect(fillUp.LitresEstimated).To(BeFalse())
		})

		It("leaves a rise standing when the next report can't be compared", func() {
			saveReading(at(12, 1, 9), 20)
			saveReading(at(12, 2, 9), 90)
			saveLitres(at(12, 3, 9), 50)

			Expect(fillUpTimes()).To(Equal([]time.Time{at(12, 2, 9)}))
		})

		It("works out the litres from the tank size, when the owner has said it", func() {
			saveReading(at(12, 1, 9), 20)
			saveReading(at(12, 2, 9), 70)
			Expect(report().FillUps[0].Litres).To(BeNil())

			setTank(98)

			fillUp := report().FillUps[0]
			Expect(fillUp.Litres).To(HaveValue(Equal(49.0)))
			Expect(fillUp.LitresEstimated).To(BeTrue())
		})
	})

	Describe("the distance between fill-ups", func() {
		It("sums the saved trips that started between each pair", func() {
			saveReading(at(12, 1, 9), 20)
			saveReading(at(12, 2, 9), 70)
			saveReading(at(12, 5, 9), 30)
			saveReading(at(12, 6, 9), 80)
			saveReading(at(12, 8, 9), 30)
			saveReading(at(12, 9, 9), 80)
			saveTrip(1, at(12, 1, 8), 100, 5)
			saveTrip(2, at(12, 3, 9), 30, 2)
			saveTrip(3, at(12, 4, 9), 20, 2)
			saveTrip(4, at(12, 6, 9), 40, 2)
			saveTrip(5, at(12, 7, 9), 50, 2)
			saveTrip(6, at(12, 10, 9), 60, 2)
			Expect(trips.SaveTrip(ctx, vin, 7, uconnect.Trip{ID: "7", StartedAt: at(12, 4, 12)})).To(Succeed())

			fillUps := report().FillUps

			Expect(fillUps).To(HaveLen(3))
			Expect(fillUps[0].At).To(Equal(at(12, 9, 9)))
			Expect(fillUps[0].DistanceSincePrevious).To(HaveValue(Equal(90.0)))
			Expect(fillUps[1].At).To(Equal(at(12, 6, 9)))
			Expect(fillUps[1].DistanceSincePrevious).To(HaveValue(Equal(50.0)))
			Expect(fillUps[2].At).To(Equal(at(12, 2, 9)))
			Expect(fillUps[2].DistanceSincePrevious).To(BeNil())
		})

		It("counts nothing when no trip was saved in between", func() {
			saveReading(at(12, 1, 9), 20)
			saveReading(at(12, 2, 9), 70)
			saveReading(at(12, 5, 9), 30)
			saveReading(at(12, 6, 9), 80)

			fillUps := report().FillUps

			Expect(fillUps[0].DistanceSincePrevious).To(HaveValue(Equal(0.0)))
			Expect(fillUps[1].DistanceSincePrevious).To(BeNil())
		})

		It("counts across a fill-up that wasn't one", func() {
			saveReading(at(12, 1, 9), 20)
			saveReading(at(12, 2, 9), 70)
			saveReading(at(12, 5, 9), 30)
			saveReading(at(12, 6, 9), 80)
			saveReading(at(12, 8, 9), 30)
			saveReading(at(12, 9, 9), 80)
			saveTrip(1, at(12, 3, 9), 30, 2)
			saveTrip(2, at(12, 4, 9), 20, 2)
			saveTrip(3, at(12, 6, 9), 40, 2)
			saveTrip(4, at(12, 7, 9), 50, 2)
			Expect(ramTruck.SetFillUp(ctx, at(12, 6, 9).Unix(), truck.FillUpChange{Dismissed: true})).To(Succeed())

			fillUps := report().FillUps

			Expect(fillUps[0].At).To(Equal(at(12, 9, 9)))
			Expect(fillUps[0].DistanceSincePrevious).To(HaveValue(Equal(140.0)))
			Expect(fillUps[1].At).To(Equal(at(12, 6, 9)))
			Expect(fillUps[1].Dismissed).To(BeTrue())
			Expect(fillUps[1].DistanceSincePrevious).To(BeNil())
			Expect(fillUps[2].DistanceSincePrevious).To(BeNil())
		})
	})

	Describe("pricing fill-ups", func() {
		BeforeEach(func() {
			setTank(100)
			saveReading(at(12, 1, 9), 20)
			saveReading(at(12, 2, 9), 70)
		})

		It("works out the cost from the price per litre", func() {
			price(at(12, 2, 9), 1.5)

			fillUp := report().FillUps[0]
			Expect(fillUp.Cost).To(HaveValue(Equal(75.0)))
			Expect(fillUp.ID).To(Equal(at(12, 2, 9).Unix()))
		})

		It("works out the price per litre from the total paid", func() {
			Expect(ramTruck.SetFillUp(ctx, at(12, 2, 9).Unix(), truck.FillUpChange{TotalPaid: amount(80)})).To(Succeed())

			fillUp := report().FillUps[0]
			Expect(fillUp.Cost).To(HaveValue(Equal(80.0)))
			Expect(fillUp.PricePerLitre).To(HaveValue(Equal(1.6)))
		})

		It("keeps a total without litres as the cost, with no price per litre", func() {
			Expect(fuel.Memory.SaveFuelSettings(ctx, vin, store.FuelSettings{Currency: "CAD"})).To(Succeed())
			Expect(ramTruck.SetFillUp(ctx, at(12, 2, 9).Unix(), truck.FillUpChange{TotalPaid: amount(80)})).To(Succeed())

			fillUp := report().FillUps[0]
			Expect(fillUp.Cost).To(HaveValue(Equal(80.0)))
			Expect(fillUp.PricePerLitre).To(BeNil())
		})

		It("hides one that wasn't a fill-up from the month, but still lists it", func() {
			Expect(ramTruck.SetFillUp(ctx, at(12, 2, 9).Unix(), truck.FillUpChange{Dismissed: true})).To(Succeed())

			fuelReport := report()
			Expect(fuelReport.FillUps[0].Dismissed).To(BeTrue())
			Expect(fuelReport.Months[0].FillUps).To(BeZero())
		})

		It("changes a price already set", func() {
			price(at(12, 2, 9), 1.5)
			price(at(12, 2, 9), 1.4)

			Expect(report().FillUps[0].PricePerLitre).To(HaveValue(Equal(1.4)))
		})

		It("turns down a price that's nothing, too much, or not a number", func() {
			for _, wrong := range []truck.FillUpChange{
				{PricePerLitre: amount(0)}, {PricePerLitre: amount(1001)}, {TotalPaid: amount(-5)}, {TotalPaid: amount(100001)},
			} {
				Expect(ramTruck.SetFillUp(ctx, at(12, 2, 9).Unix(), wrong)).To(MatchError(truck.ErrBadFillUp))
			}
		})

		It("says there's no such fill-up for an ID it doesn't know", func() {
			Expect(ramTruck.SetFillUp(ctx, at(12, 3, 9).Unix(), truck.FillUpChange{})).To(MatchError(truck.ErrNoFillUp))
		})

		It("passes on trouble reading or saving", func() {
			fuel.saveFillUpError = errFuelTrouble
			Expect(ramTruck.SetFillUp(ctx, at(12, 2, 9).Unix(), truck.FillUpChange{})).To(MatchError(errFuelTrouble))

			fuel.fillUpsError = errors.New("reading the fill-ups: gone")
			Expect(ramTruck.SetFillUp(ctx, at(12, 2, 9).Unix(), truck.FillUpChange{})).To(MatchError(fuel.fillUpsError))

			keeper.accessError = uconnect.ErrSessionExpired
			Expect(ramTruck.SetFillUp(ctx, at(12, 2, 9).Unix(), truck.FillUpChange{})).To(MatchError(uconnect.ErrSessionExpired))
		})
	})

	Describe("asking what a fill-up cost", func() {
		It("asks about the newest one of the last two weeks without a price", func() {
			saveReading(at(11, 30, 9), 20)
			saveReading(at(12, 1, 9), 70)
			saveReading(at(12, 6, 9), 30)
			saveReading(at(12, 8, 9), 90)

			Expect(report().AskPrice).To(HaveField("At", at(12, 8, 9)))
		})

		It("skips priced and hidden ones, and stops at two weeks", func() {
			saveReading(at(11, 1, 9), 20)
			saveReading(at(11, 2, 9), 70)
			saveReading(at(12, 6, 9), 30)
			saveReading(at(12, 7, 9), 90)
			saveReading(at(12, 7, 20), 60)
			saveReading(at(12, 8, 9), 95)
			Expect(ramTruck.SetFillUp(ctx, at(12, 8, 9).Unix(), truck.FillUpChange{Dismissed: true})).To(Succeed())
			price(at(12, 7, 9), 1.5)

			Expect(report().AskPrice).To(BeNil())
		})

		It("doesn't ask about one the owner added himself", func() {
			Expect(ramTruck.AddFillUp(ctx, truck.NewFillUp{At: at(12, 8, 9)})).To(Succeed())

			Expect(report().AskPrice).To(BeNil())
		})
	})

	Describe("adding a fill-up the readings missed", func() {
		It("lists it with what it cost", func() {
			Expect(ramTruck.AddFillUp(ctx, truck.NewFillUp{
				At: at(12, 5, 18), Litres: amount(50), Odometer: amount(12000), PricePerLitre: amount(1.5),
			})).To(Succeed())

			fillUp := report().FillUps[0]
			Expect(fillUp.Manual).To(BeTrue())
			Expect(fillUp.At).To(Equal(at(12, 5, 18)))
			Expect(fillUp.Cost).To(HaveValue(Equal(75.0)))
			Expect(fillUp.Odometer).To(HaveValue(Equal(12000.0)))
		})

		It("can be priced and hidden like a spotted one", func() {
			Expect(ramTruck.AddFillUp(ctx, truck.NewFillUp{At: at(12, 5, 18), Litres: amount(50)})).To(Succeed())

			price(at(12, 5, 18), 1.6)

			fillUp := report().FillUps[0]
			Expect(fillUp.Manual).To(BeTrue())
			Expect(fillUp.Cost).To(HaveValue(BeNumerically("~", 80.0, 1e-9)))
		})

		It("turns down a time in the future, over a year ago, or missing, and odd amounts", func() {
			for _, wrong := range []truck.NewFillUp{
				{At: now.Add(time.Hour)},
				{At: now.Add(-366 * 24 * time.Hour)},
				{},
				{At: at(12, 5, 18), Litres: amount(0.5)},
				{At: at(12, 5, 18), Litres: amount(301)},
				{At: at(12, 5, 18), Odometer: amount(-1)},
				{At: at(12, 5, 18), PricePerLitre: amount(0)},
				{At: at(12, 5, 18), TotalPaid: amount(0)},
			} {
				Expect(ramTruck.AddFillUp(ctx, wrong)).To(MatchError(truck.ErrBadFillUp))
			}
		})

		It("turns down a second fill-up at the same moment", func() {
			saveReading(at(12, 1, 9), 20)
			saveReading(at(12, 2, 9), 70)

			Expect(ramTruck.AddFillUp(ctx, truck.NewFillUp{At: at(12, 2, 9)})).To(MatchError(truck.ErrBadFillUp))
		})

		It("passes on trouble", func() {
			fuel.readingsError = errors.New("reading the fuel readings: gone")
			Expect(ramTruck.AddFillUp(ctx, truck.NewFillUp{At: at(12, 5, 18)})).To(MatchError(fuel.readingsError))

			keeper.accessError = uconnect.ErrSessionExpired
			Expect(ramTruck.AddFillUp(ctx, truck.NewFillUp{At: at(12, 5, 18)})).To(MatchError(uconnect.ErrSessionExpired))
		})
	})

	Describe("the cost of driving", func() {
		BeforeEach(func() {
			setTank(100)
			saveReading(at(11, 20, 9), 20)
			saveReading(at(11, 21, 9), 80)
			saveReading(at(12, 3, 9), 20)
			saveReading(at(12, 4, 9), 80)
			price(at(11, 21, 9), 1.5)
			price(at(12, 4, 9), 2)
		})

		It("prices each drive's fuel at the fill-up before it", func() {
			saveTrip(10, at(11, 25, 9), 10, 2)
			saveTrip(11, at(12, 5, 9), 10, 2)

			Expect(report().TripCosts).To(Equal(map[string]float64{"10": 3, "11": 4}))
		})

		It("prices drives before the first priced fill-up at that one's price", func() {
			saveTrip(9, at(11, 10, 9), 10, 2)

			Expect(report().TripCosts).To(HaveKeyWithValue("9", 3.0))
		})

		It("leaves out drives without fuel, and hidden fill-ups' prices", func() {
			Expect(ramTruck.SetFillUp(ctx, at(12, 4, 9).Unix(), truck.FillUpChange{PricePerLitre: amount(2), Dismissed: true})).To(Succeed())
			saveTrip(11, at(12, 5, 9), 10, 2)
			noFuel := uconnect.Trip{ID: "12", StartedAt: at(12, 5, 12)}
			Expect(trips.SaveTrip(ctx, vin, 12, noFuel)).To(Succeed())

			Expect(report().TripCosts).To(Equal(map[string]float64{"11": 3}))
		})

		It("sums each month: fill-ups, litres, spend and cost per 100 km", func() {
			saveTrip(11, at(12, 5, 9), 10, 2)
			saveTrip(12, at(12, 6, 9), 10, 2)
			noDistance := uconnect.Trip{ID: "13", StartedAt: at(12, 6, 12), FuelUsed: &uconnect.Measurement{Value: 1, Unit: "L"}}
			Expect(trips.SaveTrip(ctx, vin, 13, noDistance)).To(Succeed())

			december := report().Months[0]
			Expect(december).To(Equal(truck.FuelMonth{
				Month: "2026-12", FillUps: 1, Litres: 60, Spend: 120,
				Distance: 20, PricedDistance: 20, TripsCost: 8, CostPer100: amount(40),
			}))
		})

		It("counts the drives marked work, and Ram's own work flag", func() {
			saveTrip(11, at(12, 5, 9), 10, 2)
			saveTrip(12, at(12, 6, 9), 10, 2)
			yes := true
			ramWork := uconnect.Trip{ID: "13", StartedAt: at(12, 6, 12), BusinessByRam: &yes,
				Distance: &uconnect.Measurement{Value: 5, Unit: "km"}}
			Expect(trips.SaveTrip(ctx, vin, 13, ramWork)).To(Succeed())
			Expect(tags.SaveTripTag(ctx, vin, 11, store.TripTag{Purpose: truck.PurposeWork})).To(Succeed())

			december := report().Months[0]
			Expect(december.WorkDistance).To(Equal(15.0))
			Expect(december.WorkCost).To(Equal(4.0))
		})

		It("leaves cost per 100 km out until there's 10 km of priced driving", func() {
			saveTrip(11, at(12, 5, 9), 9, 2)

			Expect(report().Months[0].CostPer100).To(BeNil())
		})

		It("lists this month and the months with something in them, newest first", func() {
			now = time.Date(2027, 1, 2, 12, 0, 0, 0, eastern)

			months := []string{}
			for _, month := range report().Months {
				months = append(months, month.Month)
			}
			Expect(months).To(Equal([]string{"2027-01", "2026-12", "2026-11"}))
		})

		It("cuts months in the app's time zone", func() {
			saveReading(at(12, 31, 22), 20)
			saveReading(at(12, 31, 23), 80)
			now = time.Date(2027, 1, 2, 12, 0, 0, 0, eastern)

			Expect(report().Months[1].FillUps).To(Equal(2))
			Expect(report().Months[0].FillUps).To(BeZero())
		})

		It("counts a priced fill-up without litres as priced, with nothing to add", func() {
			Expect(ramTruck.AddFillUp(ctx, truck.NewFillUp{At: at(12, 7, 9), PricePerLitre: amount(1.7)})).To(Succeed())

			december := report().Months[0]
			Expect(december.FillUps).To(Equal(2))
			Expect(december.Unpriced).To(BeZero())
			Expect(december.Spend).To(Equal(120.0))
		})

		It("counts the ones still waiting for a price", func() {
			saveReading(at(12, 7, 9), 20)
			saveReading(at(12, 8, 9), 80)

			Expect(report().Months[0].Unpriced).To(Equal(1))
		})
	})

	Describe("the next fill-up forecast", func() {
		var insightTrip func(number int, startedAt time.Time, kilometres, litres *float64, driving *uconnect.TripDriving)

		BeforeEach(func() {
			insightTrip = func(number int, startedAt time.Time, kilometres, litres *float64, driving *uconnect.TripDriving) {
				trip := uconnect.Trip{ID: strconv.Itoa(number), StartedAt: startedAt,
					EndedAt: startedAt.Add(20 * time.Minute), Driving: driving}
				if kilometres != nil {
					trip.Distance = &uconnect.Measurement{Value: *kilometres, Unit: "km"}
				}
				if litres != nil {
					trip.FuelUsed = &uconnect.Measurement{Value: *litres, Unit: "L"}
				}
				Expect(trips.SaveTrip(ctx, vin, number, trip)).To(Succeed())
			}
		})

		It("guesses the range, days and cost from a month's driving and the newest price", func() {
			setTank(100)
			saveReading(now.Add(-time.Hour), 40)
			insightTrip(1, now.Add(-10*24*time.Hour), amount(140), amount(14), nil)
			Expect(ramTruck.AddFillUp(ctx, truck.NewFillUp{
				At: now.Add(-24 * time.Hour), PricePerLitre: amount(1.5),
			})).To(Succeed())

			forecast := report().NextFillUp

			Expect(forecast).NotTo(BeNil())
			Expect(forecast.LitresLeft).To(Equal(40.0))
			Expect(forecast.PricePerLitre).To(HaveValue(Equal(1.5)))
			Expect(forecast.FullTank).To(BeFalse())
			Expect(forecast.RangeKm).To(HaveValue(BeNumerically("~", 400, 1e-9)))
			Expect(forecast.DaysLeft).To(HaveValue(BeNumerically("~", 40, 1e-9)))
			Expect(forecast.CostToFill).To(HaveValue(BeNumerically("~", 90, 1e-9)))
		})

		It("uses the reading's litres when it has them, over the percent", func() {
			setTank(100)
			percent := 80.0
			litres := 30.0
			Expect(fuel.Memory.SaveFuelReading(ctx, vin, store.FuelReading{
				ReportedAt: now.Add(-time.Hour), Percent: &percent, Litres: &litres,
			})).To(Succeed())
			insightTrip(1, now.Add(-10*24*time.Hour), amount(140), amount(14), nil)
			Expect(ramTruck.AddFillUp(ctx, truck.NewFillUp{
				At: now.Add(-24 * time.Hour), PricePerLitre: amount(1.5),
			})).To(Succeed())

			Expect(report().NextFillUp.LitresLeft).To(Equal(30.0))
		})

		It("leaves it out when the newest reading has neither litres nor percent", func() {
			setTank(100)
			Expect(fuel.Memory.SaveFuelReading(ctx, vin, store.FuelReading{
				ReportedAt: now.Add(-time.Hour),
			})).To(Succeed())
			insightTrip(1, now.Add(-10*24*time.Hour), amount(140), amount(14), nil)
			Expect(ramTruck.AddFillUp(ctx, truck.NewFillUp{
				At: now.Add(-24 * time.Hour), PricePerLitre: amount(1.5),
			})).To(Succeed())

			Expect(report().NextFillUp).To(BeNil())
		})

		It("leaves it out without a tank size", func() {
			saveReading(now.Add(-time.Hour), 40)
			insightTrip(1, now.Add(-10*24*time.Hour), amount(140), amount(14), nil)
			Expect(ramTruck.AddFillUp(ctx, truck.NewFillUp{
				At: now.Add(-24 * time.Hour), PricePerLitre: amount(1.5),
			})).To(Succeed())

			Expect(report().NextFillUp).To(BeNil())
		})

		It("leaves it out without an economy", func() {
			setTank(100)
			saveReading(now.Add(-time.Hour), 40)
			insightTrip(1, now.Add(-5*24*time.Hour), amount(140), nil, nil)
			Expect(ramTruck.AddFillUp(ctx, truck.NewFillUp{
				At: now.Add(-24 * time.Hour), PricePerLitre: amount(1.5),
			})).To(Succeed())

			Expect(report().NextFillUp).To(BeNil())
		})

		It("leaves it out without a price", func() {
			setTank(100)
			saveReading(now.Add(-time.Hour), 40)
			insightTrip(1, now.Add(-10*24*time.Hour), amount(140), amount(14), nil)

			Expect(report().NextFillUp).To(BeNil())
		})

		It("leaves it out without recent driving", func() {
			setTank(100)
			saveReading(now.Add(-time.Hour), 40)
			insightTrip(1, now.Add(-20*24*time.Hour), amount(140), amount(14), nil)
			Expect(ramTruck.AddFillUp(ctx, truck.NewFillUp{
				At: now.Add(-24 * time.Hour), PricePerLitre: amount(1.5),
			})).To(Succeed())

			Expect(report().NextFillUp).To(BeNil())
		})

		It("says the tank is about full and leaves out range, days and cost", func() {
			setTank(100)
			saveReading(now.Add(-time.Hour), 100)
			insightTrip(1, now.Add(-10*24*time.Hour), amount(140), amount(14), nil)
			Expect(ramTruck.AddFillUp(ctx, truck.NewFillUp{
				At: now.Add(-24 * time.Hour), PricePerLitre: amount(1.5),
			})).To(Succeed())

			forecast := report().NextFillUp

			Expect(forecast).NotTo(BeNil())
			Expect(forecast.FullTank).To(BeTrue())
			Expect(forecast.LitresLeft).To(Equal(100.0))
			Expect(forecast.RangeKm).To(BeNil())
			Expect(forecast.DaysLeft).To(BeNil())
			Expect(forecast.CostToFill).To(BeNil())
		})
	})

	Describe("the fuel check", func() {
		var insightTrip func(number int, startedAt time.Time, kilometres, litres *float64, driving *uconnect.TripDriving)

		BeforeEach(func() {
			insightTrip = func(number int, startedAt time.Time, kilometres, litres *float64, driving *uconnect.TripDriving) {
				trip := uconnect.Trip{ID: strconv.Itoa(number), StartedAt: startedAt,
					EndedAt: startedAt.Add(20 * time.Minute), Driving: driving}
				if kilometres != nil {
					trip.Distance = &uconnect.Measurement{Value: *kilometres, Unit: "km"}
				}
				if litres != nil {
					trip.FuelUsed = &uconnect.Measurement{Value: *litres, Unit: "L"}
				}
				Expect(trips.SaveTrip(ctx, vin, number, trip)).To(Succeed())
			}
		})

		It("speaks up when this month's economy is more than 15% worse", func() {
			insightTrip(1, now.Add(-45*24*time.Hour), amount(200), amount(20), nil)
			insightTrip(2, now.Add(-10*24*time.Hour), amount(200), amount(24), nil)

			check := report().FuelCheck

			Expect(check).NotTo(BeNil())
			Expect(check.PercentWorse).To(BeNumerically("~", 20, 1e-9))
			Expect(check.Reasons).To(ContainElement("winter"))
		})

		It("stays quiet when this month is no worse", func() {
			insightTrip(1, now.Add(-45*24*time.Hour), amount(200), amount(20), nil)
			insightTrip(2, now.Add(-10*24*time.Hour), amount(200), amount(19), nil)

			Expect(report().FuelCheck).To(BeNil())
		})

		It("stays quiet without 100 km of driving in each month", func() {
			insightTrip(1, now.Add(-45*24*time.Hour), amount(200), amount(20), nil)
			insightTrip(2, now.Add(-10*24*time.Hour), amount(50), amount(6), nil)

			Expect(report().FuelCheck).To(BeNil())
		})

		It("mentions short trips when enough of the driving is short errands", func() {
			insightTrip(1, now.Add(-45*24*time.Hour), amount(100), amount(10), nil)
			for number := 2; number <= 11; number++ {
				insightTrip(number, now.Add(-10*24*time.Hour), amount(4), amount(1), nil)
			}
			insightTrip(12, now.Add(-9*24*time.Hour), amount(30), amount(2), nil)
			insightTrip(13, now.Add(-8*24*time.Hour), amount(30), amount(2), nil)

			check := report().FuelCheck

			Expect(check).NotTo(BeNil())
			Expect(check.Reasons).To(ContainElement("short_trips"))
			Expect(check.Reasons).NotTo(ContainElement("smoothness"))
		})

		It("mentions a drop in smoothness", func() {
			clean := 0
			rough := 1
			insightTrip(1, now.Add(-45*24*time.Hour), amount(50), amount(5), &uconnect.TripDriving{HardBraking: &clean})
			insightTrip(2, now.Add(-44*24*time.Hour), amount(50), amount(5), &uconnect.TripDriving{HardBraking: &clean})
			insightTrip(3, now.Add(-10*24*time.Hour), amount(50), amount(6), &uconnect.TripDriving{HardBraking: &rough})
			insightTrip(4, now.Add(-9*24*time.Hour), amount(50), amount(6), &uconnect.TripDriving{HardBraking: &rough})

			check := report().FuelCheck

			Expect(check).NotTo(BeNil())
			Expect(check.Reasons).To(ContainElement("smoothness"))
			Expect(check.Reasons).NotTo(ContainElement("short_trips"))
		})

		It("mentions winter only in the cold months", func() {
			now = time.Date(2026, 7, 9, 12, 0, 0, 0, eastern)
			insightTrip(1, now.Add(-45*24*time.Hour), amount(200), amount(20), nil)
			insightTrip(2, now.Add(-10*24*time.Hour), amount(200), amount(24), nil)
			Expect(report().FuelCheck.Reasons).NotTo(ContainElement("winter"))

			now = time.Date(2026, 12, 9, 12, 0, 0, 0, eastern)
			insightTrip(3, now.Add(-45*24*time.Hour), amount(200), amount(20), nil)
			insightTrip(4, now.Add(-10*24*time.Hour), amount(200), amount(24), nil)
			Expect(report().FuelCheck.Reasons).To(ContainElement("winter"))
		})
	})

	Describe("the whole report", func() {
		It("starts empty, in Canadian dollars, with this month", func() {
			Expect(report()).To(Equal(truck.FuelReport{
				Currency: "CAD", Currencies: truck.Currencies, FillUps: []truck.FillUpView{},
				Months: []truck.FuelMonth{{Month: "2026-12"}}, TripCosts: map[string]float64{},
			}))
		})

		It("is empty without anything keeping fuel", func() {
			unwatched := truck.New(keeper, ramAPI, trips, &fakeMapMaker{})

			fuelReport, err := unwatched.Fuel(ctx, now)

			Expect(err).NotTo(HaveOccurred())
			Expect(fuelReport.Currency).To(Equal("CAD"))
			Expect(fuelReport.FillUps).To(BeEmpty())
		})

		It("passes on trouble with any part it reads", func() {
			failures := []func(){
				func() { keeper.accessError = uconnect.ErrSessionExpired },
				func() { fuel.readingsError = errFuelTrouble },
				func() { fuel.fillUpsError = errFuelTrouble },
				func() { fuel.settingsError = errFuelTrouble },
				func() { trips.sinceError = errFuelTrouble },
				func() { tags.readError = errFuelTrouble },
			}
			for _, fail := range failures {
				keeper.accessError, fuel.readingsError, fuel.fillUpsError, fuel.settingsError = nil, nil, nil, nil
				trips.sinceError, tags.readError = nil, nil
				fail()

				_, err := ramTruck.Fuel(ctx, now)

				Expect(err).To(HaveOccurred())
			}
		})
	})

	Describe("fuel settings", func() {
		It("keeps the tank size and currency", func() {
			settings, err := ramTruck.SetFuelSettings(ctx, store.FuelSettings{TankLitres: amount(98), Currency: "USD"})

			Expect(err).NotTo(HaveOccurred())
			Expect(settings).To(Equal(store.FuelSettings{TankLitres: amount(98), Currency: "USD"}))
			Expect(report().Currency).To(Equal("USD"))
			Expect(report().TankLitres).To(HaveValue(Equal(98.0)))
		})

		It("lets the tank size be unknown", func() {
			Expect(ramTruck.SetFuelSettings(ctx, store.FuelSettings{Currency: "CAD"})).To(HaveField("TankLitres", BeNil()))
		})

		It("turns down a tank size or currency it can't use", func() {
			for _, wrong := range []store.FuelSettings{
				{TankLitres: amount(19), Currency: "CAD"}, {TankLitres: amount(201), Currency: "CAD"}, {Currency: "XYZ"}, {},
			} {
				_, err := ramTruck.SetFuelSettings(ctx, wrong)
				Expect(err).To(MatchError(truck.ErrBadFuelSettings))
			}
		})

		It("passes on trouble", func() {
			fuel.saveSettingsError = errFuelTrouble
			_, err := ramTruck.SetFuelSettings(ctx, store.FuelSettings{Currency: "CAD"})
			Expect(err).To(MatchError(errFuelTrouble))

			keeper.accessError = uconnect.ErrSessionExpired
			_, err = ramTruck.SetFuelSettings(ctx, store.FuelSettings{Currency: "CAD"})
			Expect(err).To(MatchError(uconnect.ErrSessionExpired))
		})
	})

	Describe("without anything keeping fuel", func() {
		var unwatched *truck.Truck

		BeforeEach(func() {
			unwatched = truck.New(keeper, ramAPI, trips, &fakeMapMaker{})
		})

		It("can't price, add or set anything", func() {
			Expect(unwatched.SetFillUp(ctx, 1, truck.FillUpChange{})).To(MatchError(truck.ErrFuelNotKept))
			Expect(unwatched.AddFillUp(ctx, truck.NewFillUp{At: at(12, 5, 18)})).To(MatchError(truck.ErrFuelNotKept))
			_, err := unwatched.SetFuelSettings(ctx, store.FuelSettings{Currency: "CAD"})
			Expect(err).To(MatchError(truck.ErrFuelNotKept))
		})
	})
})
