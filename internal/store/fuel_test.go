package store

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// fuelStore is what both stores do with fuel, so the same specs run on each.
type fuelStore interface {
	SaveFuelReading(ctx context.Context, vin string, reading FuelReading) error
	FuelReadingsSince(ctx context.Context, vin string, since time.Time) ([]FuelReading, error)
	SaveFillUp(ctx context.Context, vin string, fillUp FillUp) error
	FillUpsSince(ctx context.Context, vin string, since time.Time) ([]FillUp, error)
	FuelSettings(ctx context.Context, vin string) (FuelSettings, error)
	SaveFuelSettings(ctx context.Context, vin string, settings FuelSettings) error
}

func fakeFuelReading(reportedAt time.Time, percent, odometer float64) FuelReading {
	return FuelReading{ReportedAt: reportedAt, Percent: &percent, Odometer: &odometer}
}

func number(value float64) *float64 {
	return &value
}

func describeFuel(name string, open func(ctx context.Context) fuelStore) bool {
	return Describe(name+" fuel", func() {
		const (
			firstVIN  = "FAKEVIN0000000001"
			secondVIN = "FAKEVIN0000000002"
		)
		var (
			fuel fuelStore
			ctx  context.Context
			noon time.Time
		)

		BeforeEach(func() {
			ctx = context.Background()
			noon = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
			fuel = open(ctx)
		})

		Describe("readings", func() {
			It("has none before the first is saved", func() {
				Expect(fuel.FuelReadingsSince(ctx, firstVIN, noon.Add(-time.Hour))).To(BeEmpty())
			})

			It("gives back the readings since a time, oldest first, once per report", func() {
				Expect(fuel.SaveFuelReading(ctx, firstVIN, fakeFuelReading(noon, 80, 1200))).To(Succeed())
				Expect(fuel.SaveFuelReading(ctx, firstVIN, fakeFuelReading(noon, 10, 9999))).To(Succeed())
				Expect(fuel.SaveFuelReading(ctx, firstVIN, fakeFuelReading(noon.Add(-2*time.Hour), 30, 1190))).To(Succeed())
				Expect(fuel.SaveFuelReading(ctx, firstVIN, fakeFuelReading(noon.Add(-4*time.Hour), 35, 1150))).To(Succeed())

				Expect(fuel.FuelReadingsSince(ctx, firstVIN, noon.Add(-2*time.Hour))).To(Equal([]FuelReading{
					fakeFuelReading(noon.Add(-2*time.Hour), 30, 1190),
					fakeFuelReading(noon, 80, 1200),
				}))
			})

			It("keeps a value the truck didn't send missing", func() {
				litresOnly := FuelReading{ReportedAt: noon, Litres: number(41.5)}

				Expect(fuel.SaveFuelReading(ctx, firstVIN, litresOnly)).To(Succeed())

				Expect(fuel.FuelReadingsSince(ctx, firstVIN, noon)).To(Equal([]FuelReading{litresOnly}))
			})

			It("keeps each truck's readings apart and lets go of ones a year older than the newest", func() {
				longAgo := noon.Add(-365*24*time.Hour - time.Minute)
				justKept := noon.Add(-365 * 24 * time.Hour)
				Expect(fuel.SaveFuelReading(ctx, firstVIN, fakeFuelReading(longAgo, 50, 100))).To(Succeed())
				Expect(fuel.SaveFuelReading(ctx, firstVIN, fakeFuelReading(justKept, 60, 110))).To(Succeed())
				Expect(fuel.SaveFuelReading(ctx, secondVIN, fakeFuelReading(longAgo, 70, 500))).To(Succeed())

				Expect(fuel.SaveFuelReading(ctx, firstVIN, fakeFuelReading(noon, 80, 1200))).To(Succeed())

				Expect(fuel.FuelReadingsSince(ctx, firstVIN, longAgo)).To(Equal([]FuelReading{
					fakeFuelReading(justKept, 60, 110),
					fakeFuelReading(noon, 80, 1200),
				}))
				Expect(fuel.FuelReadingsSince(ctx, secondVIN, longAgo)).To(HaveLen(1))
			})
		})

		Describe("fill-ups", func() {
			It("gives back the fill-ups since a time, oldest first", func() {
				priced := FillUp{At: noon, PricePerLitre: number(1.55)}
				added := FillUp{At: noon.Add(-48 * time.Hour), Manual: true, Litres: number(60), Odometer: number(900),
					TotalPaid: number(93)}
				Expect(fuel.SaveFillUp(ctx, firstVIN, priced)).To(Succeed())
				Expect(fuel.SaveFillUp(ctx, firstVIN, added)).To(Succeed())
				Expect(fuel.SaveFillUp(ctx, secondVIN, FillUp{At: noon, Dismissed: true})).To(Succeed())

				Expect(fuel.FillUpsSince(ctx, firstVIN, noon.Add(-72*time.Hour))).To(Equal([]FillUp{added, priced}))
				Expect(fuel.FillUpsSince(ctx, firstVIN, noon.Add(-time.Hour))).To(Equal([]FillUp{priced}))
			})

			It("replaces the fill-up at the same time", func() {
				Expect(fuel.SaveFillUp(ctx, firstVIN, FillUp{At: noon, PricePerLitre: number(1.55)})).To(Succeed())
				Expect(fuel.SaveFillUp(ctx, firstVIN, FillUp{At: noon, Dismissed: true})).To(Succeed())

				Expect(fuel.FillUpsSince(ctx, firstVIN, noon)).To(Equal([]FillUp{{At: noon, Dismissed: true}}))
			})

			It("has none for a truck with none", func() {
				Expect(fuel.FillUpsSince(ctx, secondVIN, noon)).To(BeEmpty())
			})
		})

		Describe("settings", func() {
			It("start in Canadian dollars with no tank size", func() {
				Expect(fuel.FuelSettings(ctx, firstVIN)).To(Equal(FuelSettings{Currency: "CAD"}))
			})

			It("keep what was last saved, for each truck", func() {
				Expect(fuel.SaveFuelSettings(ctx, firstVIN, FuelSettings{TankLitres: number(98), Currency: "USD"})).To(Succeed())
				Expect(fuel.SaveFuelSettings(ctx, firstVIN, FuelSettings{TankLitres: number(124), Currency: "CAD"})).To(Succeed())

				Expect(fuel.FuelSettings(ctx, firstVIN)).To(Equal(FuelSettings{TankLitres: number(124), Currency: "CAD"}))
				Expect(fuel.FuelSettings(ctx, secondVIN)).To(Equal(FuelSettings{Currency: "CAD"}))
			})
		})
	})
}

var _ = describeFuel("Memory", func(context.Context) fuelStore {
	return NewMemory()
})

var _ = describeFuel("Postgres", func(ctx context.Context) fuelStore {
	postgres := openEmptyPostgres(ctx)
	_, err := postgres.pool.Exec(ctx, `TRUNCATE fuel_readings, fill_ups, fuel_settings`)
	Expect(err).NotTo(HaveOccurred())
	return postgres
})

var _ = Describe("Postgres fuel when the database has gone away", func() {
	It("says what it was doing", func() {
		ctx := context.Background()
		postgres := openEmptyPostgres(ctx)
		postgres.Close()
		const vin = "FAKEVIN0000000001"

		_, readingsErr := postgres.FuelReadingsSince(ctx, vin, time.Now())
		_, fillUpsErr := postgres.FillUpsSince(ctx, vin, time.Now())
		_, settingsErr := postgres.FuelSettings(ctx, vin)

		Expect(postgres.SaveFuelReading(ctx, vin, fakeFuelReading(time.Now(), 50, 100))).
			To(MatchError(ContainSubstring("saving a fuel reading")))
		Expect(postgres.SaveFillUp(ctx, vin, FillUp{At: time.Now()})).To(MatchError(ContainSubstring("saving a fill-up")))
		Expect(postgres.SaveFuelSettings(ctx, vin, FuelSettings{Currency: "CAD"})).
			To(MatchError(ContainSubstring("saving the fuel settings")))
		Expect(readingsErr).To(MatchError(ContainSubstring("reading the fuel readings")))
		Expect(fillUpsErr).To(MatchError(ContainSubstring("reading the fill-ups")))
		Expect(settingsErr).To(MatchError(ContainSubstring("reading the fuel settings")))
		Expect(settingsErr).To(MatchError(ErrUnavailable))
	})
})
