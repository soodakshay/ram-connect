package schedule_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/warmup/schedule"
)

// Tuesday, December 8, 2026. the app's zone is on EST, five hours behind UTC, so
// 7:30 there is 12:30 UTC.
var tuesdayAtSeven30 = time.Date(2026, 12, 8, 12, 30, 0, 0, time.UTC)

var _ = Describe("When a plan is due", func() {
	It("is due during its minute on one of its days, on that local date", func() {
		day, due := weekdayMornings().DueDay(tuesdayAtSeven30.Add(40 * time.Second))

		Expect(due).To(BeTrue())
		Expect(day).To(Equal("2026-12-08"))
	})

	DescribeTable("isn't due",
		func(change func(*schedule.Plan), at time.Time) {
			plan := weekdayMornings()
			change(&plan)

			_, due := plan.DueDay(at)

			Expect(due).To(BeFalse())
		},
		Entry("a minute early", func(*schedule.Plan) {}, tuesdayAtSeven30.Add(-time.Minute)),
		Entry("a minute late", func(*schedule.Plan) {}, tuesdayAtSeven30.Add(time.Minute)),
		Entry("on a day it leaves out", func(*schedule.Plan) {}, tuesdayAtSeven30.AddDate(0, 0, 4)),
		Entry("while switched off", func(p *schedule.Plan) { p.Enabled = false }, tuesdayAtSeven30),
		Entry("once it doesn't check out", func(p *schedule.Plan) { p.Zone = "Gone/Away" }, tuesdayAtSeven30),
	)

	It("goes by the phone's zone and its date", func() {
		plan := weekdayMornings()
		plan.Zone = "Asia/Tokyo"

		// 22:30 UTC on Tuesday is 7:30 on Wednesday in Tokyo.
		day, due := plan.DueDay(time.Date(2026, 12, 8, 22, 30, 0, 0, time.UTC))

		Expect(due).To(BeTrue())
		Expect(day).To(Equal("2026-12-09"))
	})

	It("is never due on the day the clocks spring forward past it", func() {
		plan := weekdayMornings()
		plan.Time = "02:30"
		plan.Days = []string{"sun"}

		// March 14, 2027: the app's zone goes from 2:00 straight to 3:00 (7:00 UTC).
		for minute := time.Date(2027, 3, 14, 5, 0, 0, 0, time.UTC); minute.Hour() < 9; minute = minute.Add(time.Minute) {
			_, due := plan.DueDay(minute)
			Expect(due).To(BeFalse(), minute.String())
		}
	})

	It("is due twice, on the same date, when the clocks fall back through it", func() {
		plan := weekdayMornings()
		plan.Time = "01:30"
		plan.Days = []string{"sun"}

		// November 1, 2026: 1:30 comes at 5:30 UTC (EDT) and 6:30 UTC (EST).
		firstDay, firstDue := plan.DueDay(time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC))
		secondDay, secondDue := plan.DueDay(time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC))

		Expect(firstDue).To(BeTrue())
		Expect(secondDue).To(BeTrue())
		Expect(firstDay).To(Equal(secondDay))
	})
})

var _ = Describe("A plan's next run", func() {
	nextRun := func(plan schedule.Plan, now time.Time, lastRunDay string) *time.Time {
		next, ok := plan.NextRun(now, lastRunDay)
		if !ok {
			return nil
		}
		return &next
	}

	It("is later today when today hasn't come to it yet", func() {
		Expect(nextRun(weekdayMornings(), time.Date(2026, 12, 8, 11, 0, 0, 0, time.UTC), "")).
			To(HaveValue(BeTemporally("==", tuesdayAtSeven30)))
	})

	It("is still today during the planned minute, until it's been acted on", func() {
		Expect(nextRun(weekdayMornings(), tuesdayAtSeven30.Add(20*time.Second), "")).
			To(HaveValue(BeTemporally("==", tuesdayAtSeven30)))
	})

	It("is tomorrow once today was acted on", func() {
		Expect(nextRun(weekdayMornings(), tuesdayAtSeven30.Add(20*time.Second), "2026-12-08")).
			To(HaveValue(BeTemporally("==", tuesdayAtSeven30.AddDate(0, 0, 1))))
	})

	It("is Monday after Friday's", func() {
		Expect(nextRun(weekdayMornings(), time.Date(2026, 12, 11, 13, 0, 0, 0, time.UTC), "2026-12-11")).
			To(HaveValue(BeTemporally("==", time.Date(2026, 12, 14, 12, 30, 0, 0, time.UTC))))
	})

	It("is a week on when the plan has one day and it was today", func() {
		plan := weekdayMornings()
		plan.Days = []string{"tue"}

		Expect(nextRun(plan, tuesdayAtSeven30, "2026-12-08")).
			To(HaveValue(BeTemporally("==", tuesdayAtSeven30.AddDate(0, 0, 7))))
	})

	It("passes over a day when the clocks spring forward past its time", func() {
		plan := weekdayMornings()
		plan.Time = "02:30"
		plan.Days = []string{"sun"}

		// March 14, 2027 has no 2:30 in the app's zone, so it's the 21st, on EDT.
		Expect(nextRun(plan, time.Date(2027, 3, 13, 12, 0, 0, 0, time.UTC), "")).
			To(HaveValue(BeTemporally("==", time.Date(2027, 3, 21, 6, 30, 0, 0, time.UTC))))
	})

	It("is two weeks on when the skipped day comes right after the one acted on", func() {
		plan := weekdayMornings()
		plan.Time = "02:30"
		plan.Days = []string{"sun"}

		Expect(nextRun(plan, time.Date(2027, 3, 7, 8, 0, 0, 0, time.UTC), "2027-03-07")).
			To(HaveValue(BeTemporally("==", time.Date(2027, 3, 21, 6, 30, 0, 0, time.UTC))))
	})

	It("isn't there while the plan is off", func() {
		plan := weekdayMornings()
		plan.Enabled = false

		Expect(nextRun(plan, tuesdayAtSeven30, "")).To(BeNil())
	})

	It("isn't there once the plan doesn't check out", func() {
		plan := weekdayMornings()
		plan.Zone = "Gone/Away"

		Expect(nextRun(plan, tuesdayAtSeven30, "")).To(BeNil())
	})
})

var _ = Describe("A plan's days", func() {
	It("read Sunday first, without changing the plan they came from", func() {
		plan := weekdayMornings()
		plan.Days = []string{"fri", "sun", "mon"}

		ordered := plan.InWeekOrder()

		Expect(ordered.Days).To(Equal([]string{"sun", "mon", "fri"}))
		Expect(plan.Days).To(Equal([]string{"fri", "sun", "mon"}))
	})
})
