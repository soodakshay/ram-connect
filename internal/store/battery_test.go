package store

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// batteryStore is what both stores do with battery readings, so the same
// specs run on each.
type batteryStore interface {
	SaveBatteryReading(ctx context.Context, vin string, reading BatteryReading) error
	BatteryReadingsSince(ctx context.Context, vin string, since time.Time) ([]BatteryReading, error)
}

func fakeBatteryReading(reportedAt time.Time, charge, volts float64) BatteryReading {
	return BatteryReading{ReportedAt: reportedAt, Charge: &charge, Volts: &volts}
}

func describeBatteryReadings(name string, open func(ctx context.Context) batteryStore) bool {
	return Describe(name+" battery readings", func() {
		const (
			firstVIN  = "FAKEVIN0000000001"
			secondVIN = "FAKEVIN0000000002"
		)
		var (
			readings batteryStore
			ctx      context.Context
			noon     time.Time
		)

		BeforeEach(func() {
			ctx = context.Background()
			noon = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
			readings = open(ctx)
		})

		It("has none before the first is saved", func() {
			Expect(readings.BatteryReadingsSince(ctx, firstVIN, noon.Add(-time.Hour))).To(BeEmpty())
		})

		It("gives back the readings since a time, oldest first", func() {
			Expect(readings.SaveBatteryReading(ctx, firstVIN, fakeBatteryReading(noon, 62, 12.4))).To(Succeed())
			Expect(readings.SaveBatteryReading(ctx, firstVIN, fakeBatteryReading(noon.Add(-2*time.Hour), 64, 12.5))).To(Succeed())
			Expect(readings.SaveBatteryReading(ctx, firstVIN, fakeBatteryReading(noon.Add(-4*time.Hour), 66, 12.6))).To(Succeed())

			Expect(readings.BatteryReadingsSince(ctx, firstVIN, noon.Add(-2*time.Hour))).To(Equal([]BatteryReading{
				fakeBatteryReading(noon.Add(-2*time.Hour), 64, 12.5),
				fakeBatteryReading(noon, 62, 12.4),
			}))
		})

		It("keeps one reading per report, the first one saved", func() {
			Expect(readings.SaveBatteryReading(ctx, firstVIN, fakeBatteryReading(noon, 62, 12.4))).To(Succeed())
			Expect(readings.SaveBatteryReading(ctx, firstVIN, fakeBatteryReading(noon, 99, 14.0))).To(Succeed())

			Expect(readings.BatteryReadingsSince(ctx, firstVIN, noon)).To(Equal([]BatteryReading{
				fakeBatteryReading(noon, 62, 12.4),
			}))
		})

		It("keeps a value the truck didn't send missing", func() {
			voltsOnly := BatteryReading{ReportedAt: noon, Volts: fakeBatteryReading(noon, 0, 12.1).Volts}

			Expect(readings.SaveBatteryReading(ctx, firstVIN, voltsOnly)).To(Succeed())

			saved, err := readings.BatteryReadingsSince(ctx, firstVIN, noon)
			Expect(err).NotTo(HaveOccurred())
			Expect(saved).To(HaveLen(1))
			Expect(saved[0].Charge).To(BeNil())
			Expect(*saved[0].Volts).To(Equal(12.1))
		})

		It("keeps each truck's readings apart", func() {
			Expect(readings.SaveBatteryReading(ctx, firstVIN, fakeBatteryReading(noon, 62, 12.4))).To(Succeed())
			Expect(readings.SaveBatteryReading(ctx, secondVIN, fakeBatteryReading(noon, 80, 12.7))).To(Succeed())

			Expect(readings.BatteryReadingsSince(ctx, secondVIN, noon)).To(Equal([]BatteryReading{
				fakeBatteryReading(noon, 80, 12.7),
			}))
		})

		It("lets go of readings more than 180 days older than the newest", func() {
			longAgo := noon.Add(-180*24*time.Hour - time.Minute)
			justKept := noon.Add(-180 * 24 * time.Hour)
			Expect(readings.SaveBatteryReading(ctx, firstVIN, fakeBatteryReading(longAgo, 90, 12.8))).To(Succeed())
			Expect(readings.SaveBatteryReading(ctx, firstVIN, fakeBatteryReading(justKept, 88, 12.7))).To(Succeed())
			Expect(readings.SaveBatteryReading(ctx, secondVIN, fakeBatteryReading(longAgo, 70, 12.5))).To(Succeed())

			Expect(readings.SaveBatteryReading(ctx, firstVIN, fakeBatteryReading(noon, 62, 12.4))).To(Succeed())

			Expect(readings.BatteryReadingsSince(ctx, firstVIN, longAgo)).To(Equal([]BatteryReading{
				fakeBatteryReading(justKept, 88, 12.7),
				fakeBatteryReading(noon, 62, 12.4),
			}))
			Expect(readings.BatteryReadingsSince(ctx, secondVIN, longAgo)).To(HaveLen(1))
		})
	})
}

var _ = describeBatteryReadings("Memory", func(context.Context) batteryStore {
	return NewMemory()
})

var _ = describeBatteryReadings("Postgres", func(ctx context.Context) batteryStore {
	postgres := openEmptyPostgres(ctx)
	_, err := postgres.pool.Exec(ctx, `TRUNCATE battery_readings`)
	Expect(err).NotTo(HaveOccurred())
	return postgres
})

var _ = Describe("Postgres battery readings when the database has gone away", func() {
	It("says what it was doing", func() {
		ctx := context.Background()
		postgres := openEmptyPostgres(ctx)
		postgres.Close()

		_, readErr := postgres.BatteryReadingsSince(ctx, "FAKEVIN0000000001", time.Now())
		saveErr := postgres.SaveBatteryReading(ctx, "FAKEVIN0000000001", fakeBatteryReading(time.Now(), 62, 12.4))

		Expect(saveErr).To(MatchError(ContainSubstring("saving a battery reading")))
		Expect(readErr).To(MatchError(ContainSubstring("reading the battery readings")))
		Expect(saveErr).To(MatchError(ErrUnavailable))
		Expect(readErr).To(MatchError(ErrUnavailable))
	})
})
