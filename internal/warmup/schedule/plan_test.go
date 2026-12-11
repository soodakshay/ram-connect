package schedule_test

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/warmup/schedule"
)

// weekdayMornings is a plan for 7:30 on weekdays in the app's zone, below −5 °C.
func weekdayMornings() schedule.Plan {
	return schedule.Plan{
		Enabled:      true,
		Time:         "07:30",
		Days:         []string{"mon", "tue", "wed", "thu", "fri"},
		Zone:         "America/New_York",
		BelowCelsius: -5,
	}
}

var _ = Describe("A warm-up plan", func() {
	It("checks out when it's sensible", func() {
		Expect(weekdayMornings().Check()).To(Succeed())
	})

	It("starts off switched off, on weekday mornings below −5 °C", func() {
		plan := schedule.DefaultPlan()

		Expect(plan.Enabled).To(BeFalse())
		Expect(plan.Days).To(Equal([]string{"mon", "tue", "wed", "thu", "fri"}))
		Expect(plan.BelowCelsius).To(Equal(-5.0))
	})

	It("sends no days as an empty list, never null", func() {
		Expect(json.Marshal(schedule.Plan{})).To(MatchJSON(`{"enabled": false, "time": "", "days": [], "zone": "", "belowCelsius": 0}`))
	})

	It("sends the days it has", func() {
		Expect(json.Marshal(weekdayMornings())).To(ContainSubstring(`"days":["mon","tue","wed","thu","fri"]`))
	})

	It("checks out by default once the phone says its time zone", func() {
		plan := schedule.DefaultPlan()
		plan.Zone = "America/New_York"

		Expect(plan.Check()).To(Succeed())
	})

	DescribeTable("takes the coldest and mildest temperatures there are",
		func(celsius float64) {
			plan := weekdayMornings()
			plan.BelowCelsius = celsius

			Expect(plan.Check()).To(Succeed())
		},
		Entry("−40 °C", -40.0),
		Entry("15 °C", 15.0),
	)

	DescribeTable("says what's wrong with one that isn't",
		func(change func(*schedule.Plan), problem error) {
			plan := weekdayMornings()
			change(&plan)

			Expect(plan.Check()).To(MatchError(problem))
		},
		Entry("a time without its leading zero", func(p *schedule.Plan) { p.Time = "7:30" }, schedule.ErrBadTime),
		Entry("an hour past 23", func(p *schedule.Plan) { p.Time = "24:00" }, schedule.ErrBadTime),
		Entry("a minute past 59", func(p *schedule.Plan) { p.Time = "07:60" }, schedule.ErrBadTime),
		Entry("no time", func(p *schedule.Plan) { p.Time = "" }, schedule.ErrBadTime),
		Entry("no days", func(p *schedule.Plan) { p.Days = nil }, schedule.ErrBadDays),
		Entry("a day twice", func(p *schedule.Plan) { p.Days = []string{"mon", "mon"} }, schedule.ErrBadDays),
		Entry("a day spelled out", func(p *schedule.Plan) { p.Days = []string{"monday"} }, schedule.ErrBadDays),
		Entry("no time zone", func(p *schedule.Plan) { p.Zone = "" }, schedule.ErrBadZone),
		Entry("the server's own zone", func(p *schedule.Plan) { p.Zone = "Local" }, schedule.ErrBadZone),
		Entry("a made-up zone", func(p *schedule.Plan) { p.Zone = "Mars/Olympus_Mons" }, schedule.ErrBadZone),
		Entry("colder than −40 °C", func(p *schedule.Plan) { p.BelowCelsius = -41 }, schedule.ErrBadThreshold),
		Entry("milder than 15 °C", func(p *schedule.Plan) { p.BelowCelsius = 16 }, schedule.ErrBadThreshold),
	)
})
