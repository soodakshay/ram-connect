package warmup_test

import (
	"context"
	"errors"
	"log/slog"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gbytes"

	"ram-connect/internal/warmup"
	"ram-connect/internal/warmup/schedule"
)

var _ = Describe("What the app sees of the warm-up", func() {
	var (
		plans       *fakeStore
		clock       *fakeClock
		thermometer warmup.Thermometer
		sends       bool
		logs        *gbytes.Buffer
		ctx         context.Context
	)

	scheduler := func() *warmup.Scheduler {
		return warmup.New(warmup.Parts{
			Truck: readyTruck(), Store: plans, Clock: clock, Thermometer: thermometer, Sends: sends,
			Logger: slog.New(slog.NewTextHandler(logs, nil)),
		})
	}

	nextRunAt := func(now time.Time, lastRunDay string) *time.Time {
		clock = newFakeClock(now)
		plans.saved.LastRunDay = lastRunDay
		view, err := scheduler().Warmup(ctx)
		Expect(err).NotTo(HaveOccurred())
		return view.NextRun
	}

	BeforeEach(func() {
		plans = storeWith(weekdayMornings())
		clock = newFakeClock(tuesdayBeforeDawn)
		thermometer = nil
		sends = false
		logs = gbytes.NewBuffer()
		ctx = context.Background()
	})

	It("is the default plan, switched off, when none was saved", func() {
		plans = &fakeStore{}

		view, err := scheduler().Warmup(ctx)

		Expect(err).NotTo(HaveOccurred())
		Expect(view.Plan).To(Equal(schedule.DefaultPlan()))
		Expect(view.NextRun).To(BeNil())
		Expect(view.LastOutcome).To(BeNil())
	})

	It("says when it's practice mode, and when nothing tells the outside temperature", func() {
		view, err := scheduler().Warmup(ctx)

		Expect(err).NotTo(HaveOccurred())
		Expect(view.Sends).To(BeFalse())
		Expect(view.KnowsOutsideTemperature).To(BeFalse())
	})

	It("says when the server may send and something tells the outside temperature", func() {
		sends = true
		thermometer = fakeThermometer{celsius: -12, known: true}

		view, err := scheduler().Warmup(ctx)

		Expect(err).NotTo(HaveOccurred())
		Expect(view.Sends).To(BeTrue())
		Expect(view.KnowsOutsideTemperature).To(BeTrue())
	})

	It("shows how it last went", func() {
		lastTime := schedule.Outcome{At: tuesdayAtSeven30, Result: schedule.ResultSkipped, Reason: schedule.ReasonBatteryLow, BatteryCharge: pointer(58.0)}
		plans.saved.LastOutcome = &lastTime

		view, err := scheduler().Warmup(ctx)

		Expect(err).NotTo(HaveOccurred())
		Expect(view.LastOutcome).To(Equal(&lastTime))
	})

	Describe("the next run", func() {
		It("is later today when today hasn't come to it yet", func() {
			Expect(nextRunAt(tuesdayBeforeDawn, "")).To(HaveValue(BeTemporally("==", time.Date(2026, 12, 8, 12, 30, 0, 0, time.UTC))))
		})

		It("is tomorrow once today was acted on", func() {
			Expect(nextRunAt(time.Date(2026, 12, 8, 12, 30, 20, 0, time.UTC), "2026-12-08")).
				To(HaveValue(BeTemporally("==", time.Date(2026, 12, 9, 12, 30, 0, 0, time.UTC))))
		})

		It("isn't there while the plan is off", func() {
			plans.saved.Plan.Enabled = false

			Expect(nextRunAt(tuesdayBeforeDawn, "")).To(BeNil())
		})
	})

	Describe("saving a plan", func() {
		It("keeps it, its days in week order, and shows it back", func() {
			plans = &fakeStore{}
			plan := weekdayMornings()
			plan.Days = []string{"fri", "sun", "mon"}

			view, err := scheduler().SaveWarmup(ctx, plan)

			Expect(err).NotTo(HaveOccurred())
			Expect(plans.current().Plan.Days).To(Equal([]string{"sun", "mon", "fri"}))
			Expect(view.Plan.Days).To(Equal([]string{"sun", "mon", "fri"}))
			Expect(view.NextRun).To(HaveValue(BeTemporally("==", time.Date(2026, 12, 11, 12, 30, 0, 0, time.UTC))))
			Expect(logs).To(gbytes.Say("Saved the warm-up plan.*enabled=true"))
		})

		It("turns down one that doesn't check out, keeping the old one", func() {
			plan := weekdayMornings()
			plan.Time = "25:00"

			_, err := scheduler().SaveWarmup(ctx, plan)

			Expect(err).To(MatchError(schedule.ErrBadTime))
			Expect(plans.current().Plan).To(Equal(weekdayMornings()))
		})

		It("says so when the plan can't be kept", func() {
			plans.saveErr = errors.New("the database is unavailable")

			_, err := scheduler().SaveWarmup(ctx, weekdayMornings())

			Expect(err).To(MatchError(ContainSubstring("saving the warm-up plan: the database is unavailable")))
		})
	})

	It("says so when the plan can't be read", func() {
		plans.readErr = errors.New("the database is unavailable")

		_, err := scheduler().Warmup(ctx)

		Expect(err).To(MatchError(ContainSubstring("reading the warm-up plan: the database is unavailable")))
	})
})
