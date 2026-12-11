package warmup_test

import (
	"context"
	"errors"
	"log/slog"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gbytes"

	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
	"ram-connect/internal/warmup"
	"ram-connect/internal/warmup/schedule"
)

// Tuesday, December 8, 2026. the app's zone is on EST, five hours behind UTC, so
// the 7:30 warm-up is due at 12:30 UTC.
var (
	tuesdayBeforeDawn = time.Date(2026, 12, 8, 11, 0, 0, 0, time.UTC)
	tuesdayAtSeven30  = time.Date(2026, 12, 8, 12, 30, 1, 0, time.UTC)
)

var _ = Describe("The warm-up scheduler", func() {
	var (
		ramTruck    *fakeTruck
		plans       *fakeStore
		clock       *fakeClock
		thermometer warmup.Thermometer
		sends       bool
		logs        *gbytes.Buffer
		stopRunning context.CancelFunc
		stopped     chan struct{}
	)

	startScheduler := func() {
		scheduler := warmup.New(warmup.Parts{
			Truck: ramTruck, Store: plans, Clock: clock, Thermometer: thermometer, Sends: sends,
			Logger: slog.New(slog.NewTextHandler(logs, nil)),
		})
		var ctx context.Context
		ctx, stopRunning = context.WithCancel(context.Background())
		stopped = make(chan struct{})
		go func() {
			scheduler.Run(ctx)
			close(stopped)
		}()
		Eventually(clock.waits).Should(Receive())
	}

	BeforeEach(func() {
		ramTruck = readyTruck()
		plans = storeWith(weekdayMornings())
		clock = newFakeClock(tuesdayBeforeDawn)
		thermometer = fakeThermometer{celsius: -12, known: true}
		sends = true
		logs = gbytes.NewBuffer()
	})

	AfterEach(func() {
		stopRunning()
		Eventually(stopped).Should(BeClosed())
	})

	Describe("waking up", func() {
		It("waits until a second past the next minute", func() {
			clock = newFakeClock(time.Date(2026, 12, 8, 12, 29, 30, 0, time.UTC))
			scheduler := warmup.New(warmup.Parts{Truck: ramTruck, Store: plans, Clock: clock, Logger: slog.New(slog.NewTextHandler(logs, nil))})
			var ctx context.Context
			ctx, stopRunning = context.WithCancel(context.Background())
			stopped = make(chan struct{})
			go func() {
				scheduler.Run(ctx)
				close(stopped)
			}()

			Eventually(clock.waits).Should(Receive(Equal(31 * time.Second)))
		})

		It("waits a whole minute again after each check", func() {
			startScheduler()
			clock.mutex.Lock()
			timer := clock.timer
			clock.now = tuesdayAtSeven30
			clock.mutex.Unlock()
			timer <- tuesdayAtSeven30

			Eventually(clock.waits).Should(Receive(Equal(time.Minute)))
		})

		It("stops when told to", func() {
			startScheduler()
			stopRunning()

			Eventually(stopped).Should(BeClosed())
		})
	})

	Context("at the planned minute, when every limit allows", func() {
		It("starts the truck, as the schedule", func() {
			startScheduler()
			clock.wakeAt(tuesdayAtSeven30)

			Expect(ramTruck.actionsSent()).To(Equal([]truck.Action{truck.Start}))
			Expect(ramTruck.senders).To(Equal([]string{truck.SenderSchedule}))
			Expect(logs).To(gbytes.Say("Warm-up started the truck"))
		})

		It("remembers that it did, with the readings it went by", func() {
			startScheduler()
			clock.wakeAt(tuesdayAtSeven30)

			saved := plans.current()
			Expect(saved.LastRunDay).To(Equal("2026-12-08"))
			Expect(saved.LastOutcome).To(Equal(&schedule.Outcome{
				At: tuesdayAtSeven30, Result: schedule.ResultSent, OutsideCelsius: pointer(-12.0), BatteryCharge: pointer(80.0),
			}))
		})

		It("only practises while the server's switch is off", func() {
			sends = false
			startScheduler()
			clock.wakeAt(tuesdayAtSeven30)

			Expect(ramTruck.actionsSent()).To(BeEmpty())
			Expect(plans.current().LastOutcome.Result).To(Equal(schedule.ResultPractice))
			Expect(logs).To(gbytes.Say("Warm-up would start the truck now, but RAM_CONNECT_WARMUP_SENDS is off"))
		})

		It("goes ahead with the battery at exactly 60%", func() {
			ramTruck.overview.Status.Health.BatteryCharge = pointer(60.0)
			startScheduler()
			clock.wakeAt(tuesdayAtSeven30)

			Expect(ramTruck.actionsSent()).To(Equal([]truck.Action{truck.Start}))
		})
	})

	Describe("leaving the truck alone", func() {
		DescribeTable("outside the plan",
			func(change func(*schedule.Plan), at time.Time) {
				plan := weekdayMornings()
				change(&plan)
				plans = storeWith(plan)
				startScheduler()
				clock.wakeAt(at)

				Expect(ramTruck.timesAsked()).To(BeZero())
				Expect(plans.current().LastRunDay).To(BeEmpty())
			},
			Entry("a minute early", func(*schedule.Plan) {}, time.Date(2026, 12, 8, 12, 29, 1, 0, time.UTC)),
			Entry("a minute late", func(*schedule.Plan) {}, time.Date(2026, 12, 8, 12, 31, 1, 0, time.UTC)),
			Entry("on a Saturday", func(*schedule.Plan) {}, time.Date(2026, 12, 12, 12, 30, 1, 0, time.UTC)),
			Entry("while the plan is off", func(p *schedule.Plan) { p.Enabled = false }, tuesdayAtSeven30),
			Entry("when the plan no longer checks out", func(p *schedule.Plan) { p.Zone = "Gone/Away" }, tuesdayAtSeven30),
		)

		It("when no plan was ever saved", func() {
			plans = &fakeStore{}
			startScheduler()
			clock.wakeAt(tuesdayAtSeven30)

			Expect(ramTruck.timesAsked()).To(BeZero())
		})

		DescribeTable("when a limit says no, saying which",
			func(change func(*fakeTruck), noThermometer bool, reason string) {
				change(ramTruck)
				if noThermometer {
					thermometer = nil
				}
				startScheduler()
				clock.wakeAt(tuesdayAtSeven30)

				Expect(ramTruck.actionsSent()).To(BeEmpty())
				Expect(plans.current().LastOutcome.Result).To(Equal(schedule.ResultSkipped))
				Expect(plans.current().LastOutcome.Reason).To(Equal(reason))
				Expect(logs).To(gbytes.Say("Warm-up skipped.*reason=" + reason))
			},
			Entry("nothing tells the outside temperature", func(*fakeTruck) {}, true, schedule.ReasonNoOutsideTemperature),
			Entry("the battery charge isn't reported", func(t *fakeTruck) { t.overview.Status.Health = nil }, false, schedule.ReasonBatteryUnknown),
			Entry("the battery is under 60%", func(t *fakeTruck) { t.overview.Status.Health.BatteryCharge = pointer(59.0) }, false, schedule.ReasonBatteryLow),
			Entry("the engine isn't reported", func(t *fakeTruck) { t.overview.Status.EngineOn = nil }, false, schedule.ReasonEngineUnknown),
			Entry("the engine is already running", func(t *fakeTruck) { t.overview.Status.EngineOn = pointer(true) }, false, schedule.ReasonEngineRunning),
			Entry("no doors are reported", func(t *fakeTruck) { t.overview.Status.Doors = nil }, false, schedule.ReasonDoorsUnknown),
			Entry("a door is unlocked", func(t *fakeTruck) { t.overview.Status.Doors[1].Locked = false }, false, schedule.ReasonDoorsUnlocked),
		)

		It("when the thermometer can't tell", func() {
			thermometer = fakeThermometer{known: false}
			startScheduler()
			clock.wakeAt(tuesdayAtSeven30)

			Expect(ramTruck.actionsSent()).To(BeEmpty())
			Expect(plans.current().LastOutcome.Reason).To(Equal(schedule.ReasonNoOutsideTemperature))
		})

		It("when it's no colder than the plan's temperature, noting how cold it was", func() {
			thermometer = fakeThermometer{celsius: -5, known: true}
			ramTruck.overview.Status.Health.BatteryCharge = pointer(58.0)
			startScheduler()
			clock.wakeAt(tuesdayAtSeven30)

			Expect(ramTruck.actionsSent()).To(BeEmpty())
			Expect(plans.current().LastOutcome).To(Equal(&schedule.Outcome{
				At: tuesdayAtSeven30, Result: schedule.ResultSkipped, Reason: schedule.ReasonWarmEnough,
				OutsideCelsius: pointer(-5.0), BatteryCharge: pointer(58.0),
			}))
		})

		DescribeTable("when the truck can't be read",
			func(trouble error, reason string) {
				ramTruck.overviewErr = trouble
				startScheduler()
				clock.wakeAt(tuesdayAtSeven30)

				Expect(ramTruck.actionsSent()).To(BeEmpty())
				Expect(plans.current().LastOutcome).To(Equal(&schedule.Outcome{
					At: tuesdayAtSeven30, Result: schedule.ResultSkipped, Reason: reason,
				}))
				Expect(logs).To(gbytes.Say("Warm-up skipped: couldn't read the truck"))
			},
			Entry("signed out", uconnect.ErrSignedOut, schedule.ReasonSignedOut),
			Entry("the session ran out", uconnect.ErrSessionExpired, schedule.ReasonSignedOut),
			Entry("the PIN was turned down", uconnect.ErrPINRejected, schedule.ReasonSignedOut),
			Entry("the sign-in was turned down", uconnect.ErrSignInRejected, schedule.ReasonSignedOut),
			Entry("Ram had trouble", errors.New("reading the status: HTTP 502"), schedule.ReasonNoStatus),
		)
	})

	DescribeTable("saying why Ram didn't take the start",
		func(trouble error, reason string) {
			ramTruck.sendErr = trouble
			startScheduler()
			clock.wakeAt(tuesdayAtSeven30)

			Expect(plans.current().LastOutcome.Result).To(Equal(schedule.ResultFailed))
			Expect(plans.current().LastOutcome.Reason).To(Equal(reason))
			Expect(logs).To(gbytes.Say("Warm-up couldn't start the truck.*reason=" + reason))
		},
		Entry("the PIN", uconnect.ErrPINRejected, schedule.ReasonPINRejected),
		Entry("anything else", uconnect.ErrCommandRefused, schedule.ReasonNotTaken),
	)

	Describe("acting on a day only once", func() {
		It("doesn't start the truck again later the same minute after a restart", func() {
			startScheduler()
			clock.wakeAt(tuesdayAtSeven30)
			stopRunning()
			Eventually(stopped).Should(BeClosed())

			startScheduler()
			clock.wakeAt(tuesdayAtSeven30.Add(30 * time.Second))

			Expect(ramTruck.actionsSent()).To(HaveLen(1))
		})

		It("notes the day before asking the truck, so a restart midway can't start it twice", func() {
			var dayWhenAsked string
			ramTruck.onOverview = func() { dayWhenAsked = plans.current().LastRunDay }
			startScheduler()
			clock.wakeAt(tuesdayAtSeven30)

			Expect(dayWhenAsked).To(Equal("2026-12-08"))
		})

		It("doesn't try again the same day after the truck couldn't be read", func() {
			ramTruck.overviewErr = errors.New("reading the status: HTTP 502")
			startScheduler()
			clock.wakeAt(tuesdayAtSeven30)
			clock.wakeAt(tuesdayAtSeven30.Add(time.Minute))

			Expect(ramTruck.timesAsked()).To(Equal(1))
		})

		It("acts again the next planned day", func() {
			startScheduler()
			clock.wakeAt(tuesdayAtSeven30)
			clock.wakeAt(tuesdayAtSeven30.AddDate(0, 0, 1))

			Expect(ramTruck.actionsSent()).To(HaveLen(2))
			Expect(plans.current().LastRunDay).To(Equal("2026-12-09"))
		})
	})

	Describe("time zones", func() {
		It("goes by the phone's zone, and its date", func() {
			plan := weekdayMornings()
			plan.Zone = "Asia/Tokyo"
			plans = storeWith(plan)
			startScheduler()
			// 22:30 UTC on Tuesday is 7:30 on Wednesday in Tokyo.
			clock.wakeAt(time.Date(2026, 12, 8, 22, 30, 1, 0, time.UTC))

			Expect(ramTruck.actionsSent()).To(HaveLen(1))
			Expect(plans.current().LastRunDay).To(Equal("2026-12-09"))
		})

		It("skips the day when the clocks spring forward past the planned time", func() {
			plan := weekdayMornings()
			plan.Time = "02:30"
			plan.Days = []string{"sun"}
			plans = storeWith(plan)
			clock = newFakeClock(time.Date(2027, 3, 14, 5, 0, 0, 0, time.UTC))
			startScheduler()
			// On March 14, 2027, the app's zone's clocks go from 2:00 straight to
			// 3:00 (7:00 UTC). These are 1:59 and 3:30.
			clock.wakeAt(time.Date(2027, 3, 14, 6, 59, 1, 0, time.UTC))
			clock.wakeAt(time.Date(2027, 3, 14, 7, 30, 1, 0, time.UTC))

			Expect(ramTruck.timesAsked()).To(BeZero())
		})

		It("starts once when the clocks fall back and the planned time comes twice", func() {
			plan := weekdayMornings()
			plan.Time = "01:30"
			plan.Days = []string{"sun"}
			plans = storeWith(plan)
			clock = newFakeClock(time.Date(2026, 11, 1, 4, 0, 0, 0, time.UTC))
			startScheduler()
			// On November 1, 2026, 1:30 comes at 5:30 UTC (EDT) and again
			// at 6:30 UTC (EST).
			clock.wakeAt(time.Date(2026, 11, 1, 5, 30, 1, 0, time.UTC))
			clock.wakeAt(time.Date(2026, 11, 1, 6, 30, 1, 0, time.UTC))

			Expect(ramTruck.actionsSent()).To(HaveLen(1))
		})
	})

	Describe("when the store lets it down", func() {
		It("does nothing if the plan can't be read", func() {
			plans.readErr = errors.New("the database is unavailable")
			startScheduler()
			clock.wakeAt(tuesdayAtSeven30)

			Expect(ramTruck.timesAsked()).To(BeZero())
			Expect(logs).To(gbytes.Say("Couldn't read the warm-up plan"))
		})

		It("does nothing if the day can't be noted", func() {
			plans.claimErr = errors.New("the database is unavailable")
			startScheduler()
			clock.wakeAt(tuesdayAtSeven30)

			Expect(ramTruck.timesAsked()).To(BeZero())
			Expect(logs).To(gbytes.Say("Couldn't note today's warm-up, so it's skipped"))
		})

		It("still starts the truck, and says so, if how it went can't be saved", func() {
			plans.outcomeErr = errors.New("the database is unavailable")
			startScheduler()
			clock.wakeAt(tuesdayAtSeven30)

			Expect(ramTruck.actionsSent()).To(HaveLen(1))
			Expect(logs).To(gbytes.Say("Couldn't save how the warm-up went.*result=sent"))
		})
	})

	It("never logs the VIN", func() {
		startScheduler()
		clock.wakeAt(tuesdayAtSeven30)

		Expect(string(logs.Contents())).NotTo(ContainSubstring("FAKEVIN"))
	})
})

var _ = Describe("The system clock", func() {
	It("tells the time", func() {
		Expect(warmup.SystemClock{}.Now()).To(BeTemporally("~", time.Now(), time.Second))
	})

	It("waits", func() {
		Eventually(warmup.SystemClock{}.After(time.Millisecond)).Should(Receive())
	})
})
