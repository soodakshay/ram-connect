package store

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/warmup/schedule"
)

// warmupStore is what both stores do with the warm-up plan, so the same
// specs run on each.
type warmupStore interface {
	WarmupSchedule(ctx context.Context) (schedule.Saved, bool, error)
	SaveWarmupPlan(ctx context.Context, plan schedule.Plan) error
	ClaimWarmupDay(ctx context.Context, day string) (bool, error)
	SaveWarmupOutcome(ctx context.Context, outcome schedule.Outcome) error
}

func fakeWarmupPlan() schedule.Plan {
	return schedule.Plan{
		Enabled: true, Time: "07:30", Days: []string{"mon", "wed", "fri"}, Zone: "America/New_York", BelowCelsius: -5,
	}
}

func describeWarmupSchedule(name string, open func(ctx context.Context) warmupStore) bool {
	return Describe(name+" warm-up plan", func() {
		var (
			plans warmupStore
			ctx   context.Context
		)

		BeforeEach(func() {
			ctx = context.Background()
			plans = open(ctx)
		})

		It("has none before one is saved", func() {
			_, found, err := plans.WarmupSchedule(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(found).To(BeFalse())
		})

		It("gives back the plan it kept", func() {
			Expect(plans.SaveWarmupPlan(ctx, fakeWarmupPlan())).To(Succeed())

			saved, found, err := plans.WarmupSchedule(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(found).To(BeTrue())
			Expect(saved).To(Equal(schedule.Saved{Plan: fakeWarmupPlan()}))
		})

		It("keeps only the newest plan", func() {
			changed := fakeWarmupPlan()
			changed.Enabled = false
			changed.Time = "06:45"
			changed.Days = []string{"sat"}
			changed.Zone = "Asia/Tokyo"
			changed.BelowCelsius = -12.5
			Expect(plans.SaveWarmupPlan(ctx, fakeWarmupPlan())).To(Succeed())
			Expect(plans.SaveWarmupPlan(ctx, changed)).To(Succeed())

			saved, _, err := plans.WarmupSchedule(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(saved.Plan).To(Equal(changed))
		})

		It("lets each day be claimed once", func() {
			Expect(plans.SaveWarmupPlan(ctx, fakeWarmupPlan())).To(Succeed())

			Expect(plans.ClaimWarmupDay(ctx, "2026-12-08")).To(BeTrue())
			Expect(plans.ClaimWarmupDay(ctx, "2026-12-08")).To(BeFalse())
			Expect(plans.ClaimWarmupDay(ctx, "2026-12-09")).To(BeTrue())

			saved, _, err := plans.WarmupSchedule(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(saved.LastRunDay).To(Equal("2026-12-09"))
		})

		It("has no day to claim before a plan is saved", func() {
			Expect(plans.ClaimWarmupDay(ctx, "2026-12-08")).To(BeFalse())
		})

		It("remembers the claimed day and how it went when the plan changes", func() {
			outcome := schedule.Outcome{
				At:     time.Date(2026, 12, 8, 12, 30, 1, 0, time.UTC),
				Result: schedule.ResultSkipped, Reason: schedule.ReasonBatteryLow,
				OutsideCelsius: pointerTo(-12.0), BatteryCharge: pointerTo(58.0),
			}
			Expect(plans.SaveWarmupPlan(ctx, fakeWarmupPlan())).To(Succeed())
			Expect(plans.ClaimWarmupDay(ctx, "2026-12-08")).To(BeTrue())
			Expect(plans.SaveWarmupOutcome(ctx, outcome)).To(Succeed())
			Expect(plans.SaveWarmupPlan(ctx, fakeWarmupPlan())).To(Succeed())

			saved, _, err := plans.WarmupSchedule(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(saved.LastRunDay).To(Equal("2026-12-08"))
			Expect(saved.LastOutcome).NotTo(BeNil())
			Expect(saved.LastOutcome.At).To(BeTemporally("==", outcome.At))
			saved.LastOutcome.At = outcome.At
			Expect(saved.LastOutcome).To(Equal(&outcome))
		})
	})
}

func pointerTo[T any](value T) *T {
	return &value
}

var _ = describeWarmupSchedule("Memory", func(context.Context) warmupStore {
	return NewMemory()
})

var _ = describeWarmupSchedule("Postgres", func(ctx context.Context) warmupStore {
	postgres := openEmptyPostgres(ctx)
	_, err := postgres.pool.Exec(ctx, `TRUNCATE warmup_schedule`)
	Expect(err).NotTo(HaveOccurred())
	return postgres
})

var _ = Describe("Postgres warm-up plan when the database has gone away", func() {
	It("says what it was doing", func() {
		ctx := context.Background()
		postgres := openEmptyPostgres(ctx)
		postgres.Close()

		_, _, readErr := postgres.WarmupSchedule(ctx)
		_, claimErr := postgres.ClaimWarmupDay(ctx, "2026-12-08")
		saveErr := postgres.SaveWarmupPlan(ctx, fakeWarmupPlan())
		outcomeErr := postgres.SaveWarmupOutcome(ctx, schedule.Outcome{Result: schedule.ResultSent})

		Expect(readErr).To(MatchError(ContainSubstring("reading the warm-up plan")))
		Expect(claimErr).To(MatchError(ContainSubstring("noting the warm-up day")))
		Expect(saveErr).To(MatchError(ContainSubstring("saving the warm-up plan")))
		Expect(outcomeErr).To(MatchError(ContainSubstring("saving how the warm-up went")))
		for _, err := range []error{readErr, claimErr, saveErr, outcomeErr} {
			Expect(err).To(MatchError(ErrUnavailable))
		}
	})
})
