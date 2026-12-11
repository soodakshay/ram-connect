package truck_test

import (
	"bytes"
	"context"
	"log/slog"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/store"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

var _ = Describe("Battery insights", func() {
	const vin = "FAKEVIN0000000001"
	var (
		readings *store.Memory
		ramTruck *truck.Truck
		ctx      context.Context
		now      time.Time
	)

	BeforeEach(func() {
		keeper := &fakeKeeper{access: uconnect.Access{UID: "fake-uid", PIN: "1234"}}
		ramAPI := &fakeRamAPI{vehicles: []uconnect.Vehicle{{VIN: vin}}}
		readings = store.NewMemory()
		now = time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)
		ramTruck = truck.New(keeper, ramAPI, store.NewMemory(), &fakeMapMaker{})
		ramTruck.WatchBattery(readings, batteryClock{now: now}, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
		ctx = context.Background()
	})

	save := func(saved ...store.BatteryReading) {
		for _, reading := range saved {
			Expect(readings.SaveBatteryReading(ctx, vin, reading)).To(Succeed())
		}
	}

	hoursAgo := func(hours int) time.Time { return now.Add(-time.Duration(hours) * time.Hour) }

	withVolts := func(reading store.BatteryReading, volts float64) store.BatteryReading {
		reading.Volts = &volts
		return reading
	}

	voltsOnly := func(reportedAt time.Time, volts float64) store.BatteryReading {
		return store.BatteryReading{ReportedAt: reportedAt, Volts: &volts}
	}

	insightsFor := func(view truck.BatteryView) *truck.BatteryInsights {
		report, err := ramTruck.Battery(ctx, view)
		Expect(err).NotTo(HaveOccurred())
		return report.Insights
	}

	Describe("the stretch shown", func() {
		It("shows only the days asked for, but judges the trend on the month", func() {
			monthAgo := batteryReading(hoursAgo(20*24), 95)
			save(monthAgo, batteryReading(hoursAgo(60), 80), batteryReading(hoursAgo(36), 75), batteryReading(hoursAgo(12), 70))

			report, err := ramTruck.Battery(ctx, truck.BatteryView{Days: 7})

			Expect(err).NotTo(HaveOccurred())
			Expect(report.Days).To(Equal(7))
			Expect(report.Readings).To(HaveLen(3))
			Expect(report.Readings).NotTo(ContainElement(monthAgo))
			Expect(report.Trend).To(Equal(truck.BatteryFalling))
			Expect(report.Insights.Highest.Charge).To(Equal(80.0))
		})

		It("reaches back half a year when asked", func() {
			save(batteryReading(hoursAgo(100*24), 90), batteryReading(hoursAgo(12), 80))

			report, err := ramTruck.Battery(ctx, truck.BatteryView{Days: 180})

			Expect(err).NotTo(HaveOccurred())
			Expect(report.Readings).To(HaveLen(2))
			Expect(report.Latest.Charge).To(HaveValue(Equal(80.0)))
		})

		It("gives insights on older readings even with nothing in the last month", func() {
			save(batteryReading(hoursAgo(60*24), 90))

			report, err := ramTruck.Battery(ctx, truck.BatteryView{Days: 90})

			Expect(err).NotTo(HaveOccurred())
			Expect(report.Latest).To(BeNil())
			Expect(report.Level).To(BeEmpty())
			Expect(report.Insights.Highest.Charge).To(Equal(90.0))
		})

		It("has no insights when nothing falls in the stretch", func() {
			save(batteryReading(hoursAgo(20*24), 90))

			Expect(insightsFor(truck.BatteryView{Days: 7})).To(BeNil())
		})

		It("only offers the stretches the app shows", func() {
			Expect(truck.BatteryRangeOffered(7)).To(BeTrue())
			Expect(truck.BatteryRangeOffered(30)).To(BeTrue())
			Expect(truck.BatteryRangeOffered(90)).To(BeTrue())
			Expect(truck.BatteryRangeOffered(180)).To(BeTrue())
			Expect(truck.BatteryRangeOffered(14)).To(BeFalse())
		})
	})

	Describe("highs, lows and the average", func() {
		It("finds the lowest and highest, the newest on a tie, and the average", func() {
			save(batteryReading(hoursAgo(72), 80), batteryReading(hoursAgo(48), 62),
				batteryReading(hoursAgo(24), 80), batteryReading(hoursAgo(1), 71))

			insights := insightsFor(truck.BatteryView{})

			Expect(insights.Lowest).To(Equal(&truck.BatteryMark{ReportedAt: hoursAgo(48), Charge: 62}))
			Expect(insights.Highest).To(Equal(&truck.BatteryMark{ReportedAt: hoursAgo(24), Charge: 80}))
			Expect(insights.AverageCharge).To(HaveValue(Equal(73.3)))
		})

		It("gives only the voltage when no reading has a charge", func() {
			save(voltsOnly(hoursAgo(2), 12.5))

			insights := insightsFor(truck.BatteryView{})

			Expect(insights).To(Equal(&truck.BatteryInsights{
				Volts: &truck.BatteryVolts{ReportedAt: hoursAgo(2), Volts: 12.5, State: "good"},
			}))
		})
	})

	Describe("days under the low line", func() {
		It("counts days with a reading, and those that dipped under 65%, in the app's zone", func() {
			toronto, err := time.LoadLocation("America/Toronto")
			Expect(err).NotTo(HaveOccurred())
			// 02:00 UTC on Dec 9 is still Dec 8 in Toronto.
			save(batteryReading(time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC), 70),
				batteryReading(time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC), 60),
				batteryReading(time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC), 66),
				batteryReading(time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC), 64))

			inToronto := insightsFor(truck.BatteryView{Zone: toronto})
			inUTC := insightsFor(truck.BatteryView{})

			Expect(inToronto.DaysRecorded).To(Equal(3))
			Expect(inToronto.DaysBelowLow).To(Equal(2))
			Expect(inUTC.DaysRecorded).To(Equal(3))
			Expect(inUTC.DaysBelowLow).To(Equal(2))
		})
	})

	Describe("the drain while parked", func() {
		It("is the median loss a day between readings hours apart that didn't rise", func() {
			save(batteryReading(hoursAgo(96), 90),
				batteryReading(hoursAgo(72), 88), // 2 a day
				batteryReading(hoursAgo(60), 86), // 4 a day
				batteryReading(hoursAgo(48), 95), // a drive: skipped
				batteryReading(hoursAgo(24), 92), // 3 a day
				batteryReading(hoursAgo(23), 91)) // too close: skipped

			Expect(insightsFor(truck.BatteryView{}).ParkedDrainPerDay).To(HaveValue(Equal(3.0)))
		})

		It("averages the middle two when there's an even number", func() {
			save(batteryReading(hoursAgo(72), 90), batteryReading(hoursAgo(48), 88), batteryReading(hoursAgo(24), 85))

			Expect(insightsFor(truck.BatteryView{}).ParkedDrainPerDay).To(HaveValue(Equal(2.5)))
		})

		It("leaves out gaps so long a drive may hide in them", func() {
			save(batteryReading(hoursAgo(240), 90), batteryReading(hoursAgo(120), 85), batteryReading(hoursAgo(24), 80))

			Expect(insightsFor(truck.BatteryView{}).ParkedDrainPerDay).To(BeNil())
		})

		It("says nothing from a single stretch", func() {
			save(batteryReading(hoursAgo(24), 90), batteryReading(hoursAgo(1), 88))

			Expect(insightsFor(truck.BatteryView{}).ParkedDrainPerDay).To(BeNil())
		})
	})

	Describe("recharges", func() {
		It("counts rises of 5 points or more and names the newest", func() {
			save(batteryReading(hoursAgo(72), 70), batteryReading(hoursAgo(60), 80),
				batteryReading(hoursAgo(48), 78), batteryReading(hoursAgo(36), 82),
				batteryReading(hoursAgo(24), 75), batteryReading(hoursAgo(12), 90))

			insights := insightsFor(truck.BatteryView{})

			Expect(insights.Recharges).To(Equal(2))
			Expect(insights.LastRecharge).To(Equal(&truck.BatteryRecharge{ReportedAt: hoursAgo(12), From: 75, To: 90}))
		})

		It("has none when the charge only wobbles", func() {
			save(batteryReading(hoursAgo(24), 80), batteryReading(hoursAgo(12), 83))

			insights := insightsFor(truck.BatteryView{})

			Expect(insights.Recharges).To(BeZero())
			Expect(insights.LastRecharge).To(BeNil())
		})
	})

	Describe("days until low", func() {
		It("says when a falling charge reaches 65% at the month's pace", func() {
			save(batteryReading(hoursAgo(48), 80), batteryReading(hoursAgo(24), 78), batteryReading(hoursAgo(0), 76))

			Expect(insightsFor(truck.BatteryView{}).DaysToLow).To(HaveValue(Equal(6)))
		})

		It("says nothing when the charge is steady", func() {
			save(batteryReading(hoursAgo(48), 80), batteryReading(hoursAgo(24), 80), batteryReading(hoursAgo(0), 80))

			Expect(insightsFor(truck.BatteryView{}).DaysToLow).To(BeNil())
		})

		It("says nothing when it's already low", func() {
			save(batteryReading(hoursAgo(48), 70), batteryReading(hoursAgo(24), 66), batteryReading(hoursAgo(0), 62))

			Expect(insightsFor(truck.BatteryView{}).DaysToLow).To(BeNil())
		})

		It("says nothing without a trend", func() {
			save(batteryReading(hoursAgo(1), 80))

			Expect(insightsFor(truck.BatteryView{}).DaysToLow).To(BeNil())
		})
	})

	Describe("the voltage", func() {
		DescribeTable("names the band the newest voltage is in",
			func(volts float64, state string) {
				save(withVolts(batteryReading(hoursAgo(3), 80), 12.0), withVolts(batteryReading(hoursAgo(1), 80), volts))

				Expect(insightsFor(truck.BatteryView{}).Volts).To(Equal(&truck.BatteryVolts{
					ReportedAt: hoursAgo(1), Volts: volts, State: state,
				}))
			},
			Entry("held up by the alternator", 14.2, "charging"),
			Entry("full at rest", 12.7, "full"),
			Entry("good", 12.45, "good"),
			Entry("fair", 12.3, "fair"),
			Entry("low", 11.9, "low"),
		)

		It("goes back to the newest reading that had a voltage", func() {
			save(withVolts(batteryReading(hoursAgo(3), 80), 12.6), batteryReading(hoursAgo(1), 79))

			Expect(insightsFor(truck.BatteryView{}).Volts).To(HaveField("ReportedAt", hoursAgo(3)))
		})

		It("says nothing when no reading had a voltage", func() {
			save(batteryReading(hoursAgo(1), 79))

			Expect(insightsFor(truck.BatteryView{}).Volts).To(BeNil())
		})
	})
})
