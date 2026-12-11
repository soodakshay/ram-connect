package truck_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/store"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

type batteryClock struct{ now time.Time }

func (c batteryClock) Now() time.Time { return c.now }

// failingBatteryStore turns down every save with saveError.
type failingBatteryStore struct {
	*store.Memory
	saveError error
	saves     int
}

func (f *failingBatteryStore) SaveBatteryReading(context.Context, string, store.BatteryReading) error {
	f.saves++
	return f.saveError
}

func batteryReading(reportedAt time.Time, charge float64) store.BatteryReading {
	return store.BatteryReading{ReportedAt: reportedAt, Charge: &charge}
}

func statusWithBattery(reportedAt time.Time, charge, volts float64) uconnect.Status {
	return uconnect.Status{Health: &uconnect.Health{BatteryCharge: &charge, BatteryVolts: &volts, ReportedAt: &reportedAt}}
}

var _ = Describe("Battery watch", func() {
	const vin = "FAKEVIN0000000001"
	var (
		keeper   *fakeKeeper
		ramAPI   *fakeRamAPI
		readings *store.Memory
		ramTruck *truck.Truck
		logs     *bytes.Buffer
		ctx      context.Context
		now      time.Time
	)

	BeforeEach(func() {
		keeper = &fakeKeeper{access: uconnect.Access{UID: "fake-uid", PIN: "1234"}}
		ramAPI = &fakeRamAPI{vehicles: []uconnect.Vehicle{{VIN: vin}}}
		readings = store.NewMemory()
		logs = &bytes.Buffer{}
		now = time.Date(2026, 12, 8, 18, 0, 0, 0, time.UTC)
		ramTruck = truck.New(keeper, ramAPI, store.NewMemory(), &fakeMapMaker{})
		ramTruck.WatchBattery(readings, batteryClock{now: now}, slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
		ctx = context.Background()
	})

	savedReadings := func() []store.BatteryReading {
		saved, err := readings.BatteryReadingsSince(ctx, vin, time.Time{})
		Expect(err).NotTo(HaveOccurred())
		return saved
	}

	Describe("saving readings as the status is read", func() {
		It("saves the battery from each new report", func() {
			reportedAt := now.Add(-3 * time.Hour)
			ramAPI.status = statusWithBattery(reportedAt, 62, 14.55)

			_, err := ramTruck.Overview(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(savedReadings()).To(Equal([]store.BatteryReading{{
				ReportedAt: reportedAt, Charge: ramAPI.status.Health.BatteryCharge, Volts: ramAPI.status.Health.BatteryVolts,
			}}))
		})

		It("saves a report once, however often it's read, and skips older ones", func() {
			failing := &failingBatteryStore{Memory: store.NewMemory()}
			ramTruck.WatchBattery(failing, batteryClock{now: now}, slog.New(slog.NewTextHandler(logs, nil)))
			ramAPI.status = statusWithBattery(now.Add(-time.Hour), 62, 12.4)
			_, _ = ramTruck.Overview(ctx)
			_, _ = ramTruck.Overview(ctx)

			ramAPI.status = statusWithBattery(now.Add(-2*time.Hour), 70, 12.6)
			_, _ = ramTruck.Overview(ctx)

			Expect(failing.saves).To(Equal(1))
		})

		It("saves nothing when the report has no battery in it", func() {
			reportedAt := now.Add(-time.Hour)
			noBattery := uconnect.Status{Health: &uconnect.Health{ReportedAt: &reportedAt}}
			for _, status := range []uconnect.Status{{}, {Health: &uconnect.Health{}}, noBattery} {
				ramAPI.status = status
				_, err := ramTruck.Overview(ctx)
				Expect(err).NotTo(HaveOccurred())
			}

			Expect(savedReadings()).To(BeEmpty())
		})

		It("still shows the status when the reading can't be saved, and tries again next time", func() {
			failing := &failingBatteryStore{Memory: store.NewMemory(), saveError: errors.New("saving a battery reading: the database is unavailable")}
			ramTruck.WatchBattery(failing, batteryClock{now: now}, slog.New(slog.NewTextHandler(logs, nil)))
			ramAPI.status = statusWithBattery(now.Add(-time.Hour), 62, 12.4)

			overview, err := ramTruck.Overview(ctx)
			_, _ = ramTruck.Overview(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(overview.Status).To(Equal(ramAPI.status))
			Expect(failing.saves).To(Equal(2))
			Expect(logs.String()).To(ContainSubstring("Couldn't save a battery reading"))
			Expect(logs.String()).NotTo(ContainSubstring(vin))
		})

		It("only notes it quietly when the app stopped waiting", func() {
			failing := &failingBatteryStore{Memory: store.NewMemory(), saveError: context.Canceled}
			ramTruck.WatchBattery(failing, batteryClock{now: now}, slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
			ramAPI.status = statusWithBattery(now.Add(-time.Hour), 62, 12.4)

			_, err := ramTruck.Overview(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(logs.String()).To(ContainSubstring("level=DEBUG"))
			Expect(logs.String()).NotTo(ContainSubstring("level=WARN"))
		})

		It("keeps no readings when nothing is watching", func() {
			unwatched := truck.New(keeper, ramAPI, store.NewMemory(), &fakeMapMaker{})
			ramAPI.status = statusWithBattery(now.Add(-time.Hour), 62, 12.4)

			_, err := unwatched.Overview(ctx)
			Expect(err).NotTo(HaveOccurred())

			report, err := unwatched.Battery(ctx, truck.BatteryView{})
			Expect(err).NotTo(HaveOccurred())
			Expect(report).To(Equal(truck.BatteryReport{Days: 30, Readings: []store.BatteryReading{}, LowChargeBelow: 65}))
		})
	})

	Describe("the report", func() {
		save := func(reportings ...store.BatteryReading) {
			for _, reading := range reportings {
				Expect(readings.SaveBatteryReading(ctx, vin, reading)).To(Succeed())
			}
		}

		It("has nothing to say before the first reading", func() {
			report, err := ramTruck.Battery(ctx, truck.BatteryView{})

			Expect(err).NotTo(HaveOccurred())
			Expect(report).To(Equal(truck.BatteryReport{Days: 30, Readings: []store.BatteryReading{}, LowChargeBelow: 65}))
		})

		It("shows the last 30 days, oldest first, with the newest as the latest", func() {
			tooOld := batteryReading(now.Add(-31*24*time.Hour), 90)
			older := batteryReading(now.Add(-20*24*time.Hour), 85)
			newest := batteryReading(now.Add(-time.Hour), 80)
			save(newest, tooOld, older)

			report, err := ramTruck.Battery(ctx, truck.BatteryView{})

			Expect(err).NotTo(HaveOccurred())
			Expect(report.Readings).To(Equal([]store.BatteryReading{older, newest}))
			Expect(report.Latest).To(Equal(&newest))
			Expect(report.Level).To(Equal(truck.BatteryOK))
			Expect(report.LowChargeBelow).To(Equal(65.0))
		})

		It("gives no trend from too few readings", func() {
			save(batteryReading(now.Add(-48*time.Hour), 80), batteryReading(now.Add(-time.Hour), 70))

			report, err := ramTruck.Battery(ctx, truck.BatteryView{})

			Expect(err).NotTo(HaveOccurred())
			Expect(report.Trend).To(BeEmpty())
			Expect(report.ChargePerDay).To(BeNil())
		})

		It("gives no trend from readings bunched in a few hours", func() {
			save(batteryReading(now.Add(-3*time.Hour), 80), batteryReading(now.Add(-2*time.Hour), 79), batteryReading(now.Add(-time.Hour), 78))

			report, err := ramTruck.Battery(ctx, truck.BatteryView{})

			Expect(err).NotTo(HaveOccurred())
			Expect(report.ChargePerDay).To(BeNil())
		})

		It("only counts the last three days, and readings with a charge, for the trend", func() {
			voltsOnly := 12.6
			save(
				batteryReading(now.Add(-10*24*time.Hour), 20),
				batteryReading(now.Add(-48*time.Hour), 80),
				store.BatteryReading{ReportedAt: now.Add(-36 * time.Hour), Volts: &voltsOnly},
				batteryReading(now.Add(-24*time.Hour), 80),
				batteryReading(now, 80),
			)

			report, err := ramTruck.Battery(ctx, truck.BatteryView{})

			Expect(err).NotTo(HaveOccurred())
			Expect(report.Trend).To(Equal(truck.BatterySteady))
			Expect(*report.ChargePerDay).To(BeNumerically("==", 0))
		})

		It("works out a fall in percent a day, and watches a fast one", func() {
			save(batteryReading(now.Add(-48*time.Hour), 80), batteryReading(now.Add(-24*time.Hour), 76), batteryReading(now, 72))

			report, err := ramTruck.Battery(ctx, truck.BatteryView{})

			Expect(err).NotTo(HaveOccurred())
			Expect(report.Trend).To(Equal(truck.BatteryFalling))
			Expect(*report.ChargePerDay).To(Equal(-4.0))
			Expect(report.Level).To(Equal(truck.BatteryWatch))
		})

		It("calls a slow fall falling without watching it", func() {
			save(batteryReading(now.Add(-48*time.Hour), 80), batteryReading(now.Add(-24*time.Hour), 79), batteryReading(now, 77.6))

			report, err := ramTruck.Battery(ctx, truck.BatteryView{})

			Expect(err).NotTo(HaveOccurred())
			Expect(report.Trend).To(Equal(truck.BatteryFalling))
			Expect(*report.ChargePerDay).To(Equal(-1.2))
			Expect(report.Level).To(Equal(truck.BatteryOK))
		})

		It("sees a drive charging it back up", func() {
			save(batteryReading(now.Add(-24*time.Hour), 66), batteryReading(now.Add(-12*time.Hour), 70), batteryReading(now, 74))

			report, err := ramTruck.Battery(ctx, truck.BatteryView{})

			Expect(err).NotTo(HaveOccurred())
			Expect(report.Trend).To(Equal(truck.BatteryRising))
			Expect(*report.ChargePerDay).To(Equal(8.0))
		})

		DescribeTable("calls the battery low",
			func(charge, volts *float64) {
				save(store.BatteryReading{ReportedAt: now, Charge: charge, Volts: volts})

				report, err := ramTruck.Battery(ctx, truck.BatteryView{})

				Expect(err).NotTo(HaveOccurred())
				Expect(report.Level).To(Equal(truck.BatteryLow))
			},
			Entry("under 65% charge, like a low reading the truck turned vent down at", batteryNumber(55.0), batteryNumber(14.5)),
			Entry("under 12.2 V, even with a charge that looks fine", batteryNumber(80.0), batteryNumber(12.1)),
			Entry("under 12.2 V when the truck sent no charge", nil, batteryNumber(11.9)),
		)

		It("calls a battery at 65% and 12.2 V fine", func() {
			save(store.BatteryReading{ReportedAt: now, Charge: batteryNumber(65.0), Volts: batteryNumber(12.2)})

			report, err := ramTruck.Battery(ctx, truck.BatteryView{})

			Expect(err).NotTo(HaveOccurred())
			Expect(report.Level).To(Equal(truck.BatteryOK))
		})

		It("passes on why there's no access", func() {
			keeper.accessError = uconnect.ErrSessionExpired

			_, err := ramTruck.Battery(ctx, truck.BatteryView{})

			Expect(err).To(MatchError(uconnect.ErrSessionExpired))
		})

		It("passes on why the readings can't be read", func() {
			failing := &failingBatteryReads{readError: errors.New("reading the battery readings: the database is unavailable")}
			ramTruck.WatchBattery(failing, batteryClock{now: now}, slog.New(slog.NewTextHandler(logs, nil)))

			_, err := ramTruck.Battery(ctx, truck.BatteryView{})

			Expect(err).To(MatchError(failing.readError))
		})
	})

	Describe("the voltage health", func() {
		save := func(reportings ...store.BatteryReading) {
			for _, reading := range reportings {
				Expect(readings.SaveBatteryReading(ctx, vin, reading)).To(Succeed())
			}
		}
		health := func() *truck.BatteryHealth {
			report, err := ramTruck.Battery(ctx, truck.BatteryView{})
			Expect(err).NotTo(HaveOccurred())
			return report.Health
		}

		It("has no health from too few voltage readings", func() {
			save(
				forecastVoltReading(now.Add(-20*24*time.Hour), 12.6),
				forecastVoltReading(now.Add(-15*24*time.Hour), 12.5),
				forecastVoltReading(now.Add(-10*24*time.Hour), 12.4),
				forecastVoltReading(now.Add(-5*24*time.Hour), 12.3),
			)

			Expect(health()).To(BeNil())
		})

		It("has no health when the readings span less than two weeks", func() {
			save(
				forecastVoltReading(now.Add(-12*24*time.Hour), 12.6),
				forecastVoltReading(now.Add(-9*24*time.Hour), 12.5),
				forecastVoltReading(now.Add(-6*24*time.Hour), 12.4),
				forecastVoltReading(now.Add(-3*24*time.Hour), 12.3),
				forecastVoltReading(now, 12.2),
			)

			Expect(health()).To(BeNil())
		})

		It("says nothing when the voltage is steady", func() {
			save(
				forecastVoltReading(now.Add(-28*24*time.Hour), 12.6),
				forecastVoltReading(now.Add(-21*24*time.Hour), 12.6),
				forecastVoltReading(now.Add(-14*24*time.Hour), 12.6),
				forecastVoltReading(now.Add(-7*24*time.Hour), 12.6),
				forecastVoltReading(now, 12.6),
			)

			Expect(health()).To(BeNil())
		})

		It("flags a voltage falling over the month", func() {
			save(
				forecastVoltReading(now.Add(-28*24*time.Hour), 12.8),
				forecastVoltReading(now.Add(-21*24*time.Hour), 12.7),
				forecastVoltReading(now.Add(-14*24*time.Hour), 12.6),
				forecastVoltReading(now.Add(-7*24*time.Hour), 12.5),
				forecastVoltReading(now, 12.4),
			)

			warning := health()

			Expect(warning).NotTo(BeNil())
			Expect(warning.State).To(Equal(truck.BatteryWeakening))
			Expect(warning.VoltsPerDay).To(BeNumerically("~", -0.014, 0.001))
			Expect(warning.Drop).To(BeNumerically("~", 0.43, 0.01))
			Expect(warning.Note).To(ContainSubstring("fallen"))
			Expect(warning.Note).To(ContainSubstring("checked before winter"))
		})

		It("flags a low voltage even when it isn't falling", func() {
			save(
				forecastVoltReading(now.Add(-28*24*time.Hour), 12.0),
				forecastVoltReading(now.Add(-21*24*time.Hour), 12.0),
				forecastVoltReading(now.Add(-14*24*time.Hour), 12.0),
				forecastVoltReading(now.Add(-7*24*time.Hour), 12.05),
				forecastVoltReading(now, 12.1),
			)

			warning := health()

			Expect(warning).NotTo(BeNil())
			Expect(warning.State).To(Equal(truck.BatteryWeakening))
			Expect(warning.VoltsPerDay).To(BeNumerically(">", 0))
			Expect(warning.Note).To(ContainSubstring("12.1 V"))
			Expect(warning.Note).To(ContainSubstring("checked before winter"))
		})
	})
})

type failingBatteryReads struct {
	*store.Memory
	readError error
}

func (f *failingBatteryReads) BatteryReadingsSince(context.Context, string, time.Time) ([]store.BatteryReading, error) {
	return nil, f.readError
}

func batteryNumber(value float64) *float64 {
	return &value
}

func forecastVoltReading(reportedAt time.Time, volts float64) store.BatteryReading {
	return store.BatteryReading{ReportedAt: reportedAt, Volts: &volts}
}
