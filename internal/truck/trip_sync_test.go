package truck_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/store"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

// syncWaiter answers every wait at once and notes how long each was.
type syncWaiter struct {
	mutex  sync.Mutex
	waits  []time.Duration
	onWait func(wait time.Duration)
}

func (w *syncWaiter) After(wait time.Duration) <-chan time.Time {
	w.mutex.Lock()
	w.waits = append(w.waits, wait)
	onWait := w.onWait
	w.mutex.Unlock()
	if onWait != nil {
		onWait(wait)
	}
	answered := make(chan time.Time, 1)
	answered <- time.Time{}
	return answered
}

func (w *syncWaiter) pauses() []time.Duration {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	return slices.Clone(w.waits)
}

var _ = Describe("The trip sync", func() {
	const vin = "FAKEVIN0000000001"
	var (
		keeper   *fakeKeeper
		ramAPI   *fakeRamAPI
		trips    *fakeTripStore
		ramTruck *truck.Truck
		waiter   *syncWaiter
		clock    *activityClock
		logs     *bytes.Buffer
		ctx      context.Context
	)

	BeforeEach(func() {
		keeper = &fakeKeeper{access: uconnect.Access{UID: "fake-uid"}}
		ramAPI = &fakeRamAPI{
			vehicles:      []uconnect.Vehicle{{VIN: vin}},
			tripsByNumber: map[int]uconnect.Trip{},
			tripErrors:    map[int]error{},
		}
		trips = &fakeTripStore{Memory: store.NewMemory()}
		ramTruck = truck.New(keeper, ramAPI, trips, &fakeMapMaker{})
		waiter = &syncWaiter{}
		clock = &activityClock{now: time.Date(2026, 12, 11, 2, 0, 0, 0, time.UTC)}
		logs = &bytes.Buffer{}
		ramTruck.SyncTrips(waiter, clock, slog.New(slog.NewTextHandler(logs, nil)))
		ctx = context.Background()
	})

	// runRounds runs the sync for this many rounds, moving the clock on a
	// quarter hour after each, as if the app were opened that often.
	runRounds := func(rounds int) {
		for range rounds {
			ramTruck.SyncTripsOnce(ctx)
			clock.now = clock.now.Add(15 * time.Minute)
		}
	}

	ramHas := func(from, to int) {
		for number, trip := range tripsNumbered(from, to) {
			ramAPI.tripsByNumber[number] = trip
		}
	}

	lastTripIs := func(number int) {
		ramAPI.lastTrip = fakeTrip(number)
		ramHas(number, number)
	}

	save := func(numbers ...int) {
		for _, number := range numbers {
			Expect(trips.SaveTrip(ctx, vin, number, fakeTrip(number))).To(Succeed())
		}
	}

	savedNumbers := func() []int {
		numbers, err := trips.SavedTripNumbers(ctx, vin)
		Expect(err).NotTo(HaveOccurred())
		return numbers
	}

	progress := func() truck.TripSyncProgress {
		page, err := ramTruck.SavedTrips(ctx, 1)
		Expect(err).NotTo(HaveOccurred())
		return *page.Sync
	}

	Describe("the first round", func() {
		It("walks back from the last trip one at a time, five seconds apart, until Ram's history runs out", func() {
			lastTripIs(205)
			ramHas(196, 204)

			runRounds(1)

			Expect(savedNumbers()).To(Equal([]int{205, 204, 203, 202, 201, 200, 199, 198, 197, 196}))
			Expect(ramAPI.mostTripsInFlight).To(Equal(1))
			Expect(ramAPI.askedTrips).To(HaveLen(9 + 25))
			Expect(waiter.pauses()).To(HaveEach(5 * time.Second))
			Expect(progress()).To(Equal(truck.TripSyncProgress{LastRoundAt: clock.now.Add(-15 * time.Minute), ReachedOldest: true}))
			Expect(logs.String()).To(ContainSubstring(`msg="Synced trips with Ram" found=10 no_trip=25 refused=0 calls=35`))
		})

		It("stops at trip 1", func() {
			lastTripIs(3)
			ramHas(1, 2)

			runRounds(1)

			Expect(savedNumbers()).To(Equal([]int{3, 2, 1}))
			Expect(progress().ReachedOldest).To(BeTrue())
		})

		It("asks Ram at most sixty times a round, and carries on where it stopped next round", func() {
			lastTripIs(300)
			ramHas(1, 299)

			runRounds(1)

			Expect(ramAPI.askedTrips).To(HaveLen(59))
			Expect(savedNumbers()[len(savedNumbers())-1]).To(Equal(241))
			Expect(progress().ReachedOldest).To(BeFalse())
			save(230) // as the map does for a trip it's shown

			runRounds(1)

			Expect(savedNumbers()[len(savedNumbers())-1]).To(Equal(181))
			Expect(ramAPI.askedTrips).NotTo(ContainElement(300))
			Expect(countOf(ramAPI.askedTrips, 230)).To(BeZero())
		})

		It("does nothing more when Ram has no trip at all", func() {
			ramAPI.lastTripError = uconnect.ErrNoTrip

			runRounds(1)

			Expect(savedNumbers()).To(BeEmpty())
			Expect(ramAPI.askedTrips).To(BeEmpty())
			Expect(progress().ReachedOldest).To(BeFalse())
		})
	})

	Describe("later rounds", func() {
		It("reads the trips since the newest saved one", func() {
			save(200, 201, 202)
			lastTripIs(206)
			ramHas(203, 205)

			runRounds(1)

			Expect(savedNumbers()[:4]).To(Equal([]int{206, 205, 204, 203}))
			Expect(ramAPI.askedTrips[:3]).To(Equal([]int{205, 204, 203}))
		})

		It("isn't misled by an odd high number saved before", func() {
			save(4490001229, 234)
			lastTripIs(236)
			ramHas(235, 235)

			runRounds(1)

			Expect(savedNumbers()[:4]).To(Equal([]int{4490001229, 236, 235, 234}))
		})

		It("doesn't walk the gap when the newest number jumps far past the saved ones, and says so once", func() {
			save(230, 231, 232, 233, 234)
			lastTripIs(4490001229)

			runRounds(2)

			Expect(savedNumbers()[0]).To(Equal(4490001229))
			Expect(ramAPI.askedTrips).NotTo(ContainElement(4490001228))
			Expect(strings.Count(logs.String(), "far past the saved ones")).To(Equal(1))
			Expect(logs.String()).To(ContainSubstring("newest=4490001229 highest_saved=234"))
		})

		It("fills the holes between saved trips below an odd high number", func() {
			save(4490001229, 234, 232, 229)
			lastTripIs(4490001229)
			ramHas(200, 233)

			runRounds(1)

			Expect(ramAPI.askedTrips[:4]).To(Equal([]int{233, 231, 230, 228}))
			Expect(savedNumbers()).To(ContainElements(233, 231, 230, 228))
		})

		It("starts the older walk at the top even when older saved trips have a gap", func() {
			save(301, 300, 5)
			ramAPI.lastTripError = errRamThrottled
			ramHas(290, 299)

			runRounds(1)

			Expect(ramAPI.askedTrips[0]).To(Equal(299))
		})

		It("still walks back through older trips when the last trip can't be read", func() {
			save(200)
			ramAPI.lastTripError = errRamThrottled
			ramHas(199, 199)

			runRounds(1)

			Expect(savedNumbers()).To(ContainElement(199))
			Expect(logs.String()).To(ContainSubstring("Ram didn't give the last trip"))
		})

		It("looks for no new trips when the last trip's ID isn't a number", func() {
			save(200)
			ramAPI.lastTrip = uconnect.Trip{ID: "not-a-number"}

			runRounds(1)

			Expect(logs.String()).To(ContainSubstring("isn't a trip number"))
		})
	})

	Describe("when Ram refuses", func() {
		It("slows down after a refusal, asks again next round, and keeps the trip once Ram gives it", func() {
			lastTripIs(205)
			ramHas(196, 204)
			ramAPI.tripFailuresLeft = map[int]int{203: 1}

			runRounds(1)

			Expect(savedNumbers()).NotTo(ContainElement(203))
			Expect(progress().Waiting).To(Equal(1))
			Expect(waiter.pauses()[:4]).To(Equal([]time.Duration{5 * time.Second, 5 * time.Second, 10 * time.Second, 5 * time.Second}))
			Expect(logs.String()).To(ContainSubstring(`msg="Ram didn't give a trip; it's asked again later" trip=203 rounds=1`))

			runRounds(1)

			Expect(savedNumbers()).To(ContainElement(203))
			Expect(progress().Waiting).To(BeZero())
		})

		It("gives up on a trip Ram refuses four rounds running, and doesn't ask twice in a round", func() {
			save(200)
			lastTripIs(205)
			ramHas(201, 203)
			ramAPI.tripErrors[204] = errRamThrottled

			runRounds(5)

			Expect(countOf(ramAPI.askedTrips, 204)).To(Equal(4))
			Expect(progress().Waiting).To(BeZero())
		})

		It("doesn't ask again in the same round for a trip it just found refused", func() {
			save(200)
			lastTripIs(205)
			ramHas(201, 203)
			ramAPI.tripErrors[204] = errRamThrottled

			runRounds(1)

			Expect(countOf(ramAPI.askedTrips, 204)).To(Equal(1))
			Expect(progress().Waiting).To(Equal(1))
		})

		It("ends the round after three refusals in a row", func() {
			lastTripIs(205)
			ramHas(196, 201)
			for _, number := range []int{204, 203, 202} {
				ramAPI.tripErrors[number] = errRamThrottled
			}

			runRounds(1)

			Expect(ramAPI.askedTrips).To(Equal([]int{204, 203, 202}))
			Expect(waiter.pauses()).To(Equal([]time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second}))
			Expect(logs.String()).To(ContainSubstring("refused trips three times in a row"))
			Expect(progress().ReachedOldest).To(BeFalse())
		})

		It("waits at most two minutes between calls however often Ram refuses", func() {
			lastTripIs(205)
			ramHas(1, 204)
			ramAPI.tripFailuresLeft = map[int]int{}
			for number := 150; number <= 204; number += 3 {
				ramAPI.tripFailuresLeft[number] = 1
				ramAPI.tripFailuresLeft[number-1] = 1
			}

			runRounds(1)

			Expect(waiter.pauses()).To(HaveEach(BeNumerically("<=", 2*time.Minute)))
		})

		It("settles a refused trip that got saved some other way", func() {
			lastTripIs(205)
			ramHas(196, 204)
			ramAPI.tripFailuresLeft = map[int]int{203: 1}
			runRounds(1)
			save(203)
			asked := len(ramAPI.askedTrips)

			runRounds(1)

			Expect(ramAPI.askedTrips[asked:]).NotTo(ContainElement(203))
			Expect(progress().Waiting).To(BeZero())
		})

		It("stops asking again when the session runs out part way", func() {
			lastTripIs(205)
			ramHas(196, 204)
			ramAPI.tripFailuresLeft = map[int]int{203: 1, 201: 1}
			runRounds(1)
			ramAPI.tripErrors[203] = uconnect.ErrSessionExpired
			asked := len(ramAPI.askedTrips)

			runRounds(1)

			Expect(ramAPI.askedTrips[asked:]).To(Equal([]int{203}))
		})

		It("stops the round when the session has run out", func() {
			lastTripIs(205)
			ramHas(196, 204)
			ramAPI.tripErrors[204] = uconnect.ErrSessionExpired

			runRounds(1)

			Expect(ramAPI.askedTrips).To(Equal([]int{204}))
		})
	})

	Describe("when something else is wrong", func() {
		It("skips the round without a session", func() {
			keeper.accessError = uconnect.ErrSignedOut

			runRounds(1)

			Expect(logs.String()).To(ContainSubstring("The trip sync didn't run this time"))
		})

		It("skips the round when the saved trips can't be read", func() {
			trips.numbersError = errors.New("reading the saved trip numbers: the database is unavailable")

			runRounds(1)

			Expect(ramAPI.tripVINs).To(BeEmpty())
			Expect(logs.String()).To(ContainSubstring("database is unavailable"))
		})

		It("ends the round when a trip can't be saved", func() {
			lastTripIs(205)
			ramHas(196, 204)
			save(205)
			trips.saveError = errors.New("saving a trip: the database is unavailable")

			runRounds(1)

			Expect(ramAPI.askedTrips).To(Equal([]int{204}))
			Expect(logs.String()).To(ContainSubstring("Couldn't save a trip"))
		})

		It("doesn't go on when the last trip can't be saved", func() {
			lastTripIs(205)
			trips.saveError = errors.New("saving a trip: the database is unavailable")

			runRounds(1)

			Expect(ramAPI.askedTrips).To(BeEmpty())
		})

		It("stops at once when it's told to stop mid-round", func() {
			lastTripIs(205)
			ramHas(196, 204)
			roundCtx, cancel := context.WithCancel(ctx)
			waiter.onWait = func(wait time.Duration) {
				if wait == 5*time.Second {
					cancel()
				}
			}

			ramTruck.SyncTripsOnce(roundCtx)

			Expect(ramAPI.askedTrips).To(BeEmpty())
		})
	})

	Describe("running only when the app is opened", func() {
		BeforeEach(func() {
			lastTripIs(205)
			ramHas(196, 204)
		})

		lastRoundAt := func() time.Time {
			return progress().LastRoundAt
		}

		It("asks Ram nothing until the app is opened", func() {
			roundCtx, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			go func() {
				ramTruck.RunTripSync(roundCtx)
				close(done)
			}()

			Consistently(lastRoundAt, 100*time.Millisecond).Should(BeZero())
			cancel()
			Eventually(done).Should(BeClosed())
			Expect(ramAPI.tripVINs).To(BeEmpty())
		})

		It("runs one round when the newest page is opened, however often it's opened", func() {
			_, err := ramTruck.SavedTrips(ctx, 0)
			Expect(err).NotTo(HaveOccurred())
			_, err = ramTruck.SavedTrips(ctx, 0)
			Expect(err).NotTo(HaveOccurred())
			roundCtx, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			go func() {
				ramTruck.RunTripSync(roundCtx)
				close(done)
			}()

			Eventually(lastRoundAt).ShouldNot(BeZero())
			cancel()
			Eventually(done).Should(BeClosed())
			Expect(ramAPI.tripVINs).To(HaveLen(1))
			Expect(ramTruck.TripSyncNudged()).To(BeFalse())
		})

		It("is asked for when home reads the last trip", func() {
			_, err := ramTruck.LastTrip(ctx)
			Expect(err).NotTo(HaveOccurred())

			Expect(ramTruck.TripSyncNudged()).To(BeTrue())
		})

		It("isn't asked for by an older page", func() {
			_, err := ramTruck.SavedTrips(ctx, 100)
			Expect(err).NotTo(HaveOccurred())

			Expect(ramTruck.TripSyncNudged()).To(BeFalse())
		})

		It("isn't asked for while a round runs, or within two minutes of one", func() {
			waiter.onWait = func(wait time.Duration) {
				if wait == 5*time.Second && len(ramAPI.askedTrips) == 0 {
					page, err := ramTruck.SavedTrips(ctx, 0)
					Expect(err).NotTo(HaveOccurred())
					Expect(page.Sync.Running).To(BeTrue())
				}
			}
			ramTruck.SyncTripsOnce(ctx)
			Expect(ramTruck.TripSyncNudged()).To(BeFalse())

			clock.now = clock.now.Add(time.Minute)
			_, err := ramTruck.SavedTrips(ctx, 0)
			Expect(err).NotTo(HaveOccurred())
			Expect(ramTruck.TripSyncNudged()).To(BeFalse())

			clock.now = clock.now.Add(2 * time.Minute)
			_, err = ramTruck.SavedTrips(ctx, 0)
			Expect(err).NotTo(HaveOccurred())
			Expect(ramTruck.TripSyncNudged()).To(BeTrue())
		})
	})

	It("does nothing on a truck that doesn't sync trips", func() {
		unsynced := truck.New(keeper, ramAPI, trips, &fakeMapMaker{})

		unsynced.RunTripSync(ctx)

		Expect(ramAPI.tripVINs).To(BeEmpty())
	})

	It("waits for real with the real waiter", func() {
		Eventually(truck.RealWaiter{}.After(time.Millisecond)).Should(Receive())
	})
})

func countOf(numbers []int, wanted int) int {
	count := 0
	for _, number := range numbers {
		if number == wanted {
			count++
		}
	}
	return count
}
