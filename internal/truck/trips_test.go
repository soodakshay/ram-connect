package truck_test

import (
	"context"
	"errors"
	"strconv"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-remote/internal/store"
	"ram-remote/internal/truck"
	"ram-remote/internal/uconnect"
)

// fakeTripStore is the memory store, failing when told.
type fakeTripStore struct {
	*store.Memory
	readError error
	saveError error
	listError error
}

func (f *fakeTripStore) SavedTrip(ctx context.Context, vin string, number int) (uconnect.Trip, bool, error) {
	if f.readError != nil {
		return uconnect.Trip{}, false, f.readError
	}
	return f.Memory.SavedTrip(ctx, vin, number)
}

func (f *fakeTripStore) SaveTrip(ctx context.Context, vin string, number int, trip uconnect.Trip) error {
	if f.saveError != nil {
		return f.saveError
	}
	return f.Memory.SaveTrip(ctx, vin, number, trip)
}

func (f *fakeTripStore) NewestSavedTrips(ctx context.Context, vin string, count int) ([]uconnect.Trip, error) {
	if f.listError != nil {
		return nil, f.listError
	}
	return f.Memory.NewestSavedTrips(ctx, vin, count)
}

func fakeTrip(number int) uconnect.Trip {
	return uconnect.Trip{ID: strconv.Itoa(number), Distance: &uconnect.Measurement{Value: float64(number) / 10, Unit: "km"}}
}

func tripsNumbered(from, to int) map[int]uconnect.Trip {
	trips := map[int]uconnect.Trip{}
	for number := from; number <= to; number++ {
		trips[number] = fakeTrip(number)
	}
	return trips
}

func idsOf(page truck.TripPage) []string {
	ids := []string{}
	for _, trip := range page.Trips {
		ids = append(ids, trip.ID)
	}
	return ids
}

var _ = Describe("Truck.Trips", func() {
	var (
		keeper     *fakeKeeper
		ramAPI     *fakeRamAPI
		trips      *fakeTripStore
		ramTruck   *truck.Truck
		ctx        context.Context
		errRamDown = errors.New("connection refused")
		errDBDown  = errors.New("database is down")
	)

	BeforeEach(func() {
		keeper = &fakeKeeper{access: uconnect.Access{UID: "fake-uid"}}
		ramAPI = &fakeRamAPI{
			vehicles:      []uconnect.Vehicle{{VIN: "FAKEVIN0000000001"}},
			lastTrip:      fakeTrip(200),
			tripsByNumber: tripsNumbered(1, 199),
		}
		trips = &fakeTripStore{Memory: store.NewMemory()}
		ramTruck = truck.New(keeper, ramAPI, trips, &fakeMapMaker{})
		ctx = context.Background()
	})

	It("starts at the last trip and counts back ten trips, newest first", func() {
		page, err := ramTruck.Trips(ctx, 0)

		Expect(err).NotTo(HaveOccurred())
		Expect(idsOf(page)).To(Equal([]string{"200", "199", "198", "197", "196", "195", "194", "193", "192", "191"}))
		Expect(page.Next).To(Equal(190))
		Expect(ramAPI.tripVINs).To(Equal([]string{"FAKEVIN0000000001"}))
		Expect(ramAPI.askedTrips).To(ConsistOf(199, 198, 197, 196, 195, 194, 193, 192, 191))
	})

	It("starts at the number it's given, without reading the last trip", func() {
		page, err := ramTruck.Trips(ctx, 190)

		Expect(err).NotTo(HaveOccurred())
		Expect(idsOf(page)).To(HaveLen(10))
		Expect(page.Trips[0].ID).To(Equal("190"))
		Expect(page.Next).To(Equal(180))
		Expect(ramAPI.tripVINs).To(BeEmpty())
	})

	It("skips numbers Ram has no trip for", func() {
		delete(ramAPI.tripsByNumber, 198)

		page, err := ramTruck.Trips(ctx, 0)

		Expect(err).NotTo(HaveOccurred())
		Expect(idsOf(page)).To(Equal([]string{"200", "199", "197", "196", "195", "194", "193", "192", "191"}))
		Expect(page.Next).To(Equal(190))
	})

	It("stops at trip 1", func() {
		ramAPI.lastTrip = fakeTrip(3)

		page, err := ramTruck.Trips(ctx, 0)

		Expect(err).NotTo(HaveOccurred())
		Expect(idsOf(page)).To(Equal([]string{"3", "2", "1"}))
		Expect(page.Next).To(BeZero())
	})

	It("ends the list when a whole page has no trips, since Ram has likely cleared them", func() {
		ramAPI.tripsByNumber = tripsNumbered(150, 199)

		page, err := ramTruck.Trips(ctx, 140)

		Expect(err).NotTo(HaveOccurred())
		Expect(page.Trips).To(BeEmpty())
		Expect(page.Trips).NotTo(BeNil())
		Expect(page.Next).To(BeZero())
	})

	It("asks Ram about each finished trip only once", func() {
		_, err := ramTruck.Trips(ctx, 0)
		Expect(err).NotTo(HaveOccurred())

		page, err := ramTruck.Trips(ctx, 0)

		Expect(err).NotTo(HaveOccurred())
		Expect(idsOf(page)).To(HaveLen(10))
		Expect(ramAPI.askedTrips).To(HaveLen(9))
	})

	It("saves every trip it reads, the last one too", func() {
		_, err := ramTruck.Trips(ctx, 0)
		Expect(err).NotTo(HaveOccurred())

		saved, err := trips.NewestSavedTrips(ctx, "FAKEVIN0000000001", 20)

		Expect(err).NotTo(HaveOccurred())
		Expect(tripIDsOf(saved)).To(Equal([]string{"200", "199", "198", "197", "196", "195", "194", "193", "192", "191"}))
	})

	It("takes trips saved before, after a restart, without asking Ram", func() {
		for number := 191; number <= 199; number++ {
			Expect(trips.SaveTrip(ctx, "FAKEVIN0000000001", number, fakeTrip(number))).To(Succeed())
		}

		page, err := ramTruck.Trips(ctx, 0)

		Expect(err).NotTo(HaveOccurred())
		Expect(idsOf(page)).To(HaveLen(10))
		Expect(ramAPI.askedTrips).To(BeEmpty())
	})

	DescribeTable("fails the page when the store has trouble",
		func(breakIt func()) {
			breakIt()

			_, err := ramTruck.Trips(ctx, 0)

			Expect(err).To(MatchError(errDBDown))
		},
		Entry("reading a trip", func() { trips.readError = errDBDown }),
		Entry("saving a trip", func() { trips.saveError = errDBDown }),
	)

	It("gives an empty page when there's no trip yet", func() {
		ramAPI.lastTripError = uconnect.ErrNoTrip

		page, err := ramTruck.Trips(ctx, 0)

		Expect(err).NotTo(HaveOccurred())
		Expect(page.Trips).To(BeEmpty())
		Expect(page.Trips).NotTo(BeNil())
		Expect(page.Next).To(BeZero())
	})

	DescribeTable("fails when the last trip's ID isn't a trip number",
		func(id string) {
			ramAPI.lastTrip = uconnect.Trip{ID: id}

			_, err := ramTruck.Trips(ctx, 0)

			Expect(err).To(MatchError(`listing trips: the last trip's ID "` + id + `" isn't a trip number`))
		},
		Entry("letters", "abc"),
		Entry("zero", "0"),
	)

	It("says where the page starts and whether it asked Ram", func() {
		page, err := ramTruck.Trips(ctx, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(page.From).To(Equal(200))
		Expect(page.AskedRam).To(BeTrue())

		page, err = ramTruck.Trips(ctx, 200)
		Expect(err).NotTo(HaveOccurred())
		Expect(page.From).To(Equal(200))
		Expect(page.AskedRam).To(BeFalse())
	})

	It("never asks Ram about more than two trips at once", func() {
		ramAPI.tripDelay = 10 * time.Millisecond

		page, err := ramTruck.Trips(ctx, 150)

		Expect(err).NotTo(HaveOccurred())
		Expect(page.Trips).To(HaveLen(10))
		Expect(ramAPI.mostTripsInFlight).To(Equal(2))
	})

	It("asks Ram once more for a trip it turned down, and keeps it", func() {
		ramAPI.tripFailuresLeft = map[int]int{195: 1}

		page, err := ramTruck.Trips(ctx, 0)

		Expect(err).NotTo(HaveOccurred())
		Expect(idsOf(page)).To(ContainElement("195"))
		Expect(page.Missing).To(BeZero())
		Expect(ramAPI.askedTrips).To(HaveLen(10))
		Expect(ramAPI.askedTrips[len(ramAPI.askedTrips)-1]).To(Equal(195))
	})

	It("shows the trips that came back when Ram keeps one back, and asks for it next time", func() {
		ramAPI.tripErrors = map[int]error{195: errRamThrottled}

		page, err := ramTruck.Trips(ctx, 0)

		Expect(err).NotTo(HaveOccurred())
		Expect(idsOf(page)).To(Equal([]string{"200", "199", "198", "197", "196", "194", "193", "192", "191"}))
		Expect(page.Missing).To(Equal(1))
		Expect(page.MissingBecause).To(MatchError(errRamThrottled))
		Expect(page.Next).To(Equal(190))

		ramAPI.tripErrors = nil
		ramAPI.askedTrips = nil
		page, err = ramTruck.Trips(ctx, 0)

		Expect(err).NotTo(HaveOccurred())
		Expect(idsOf(page)).To(HaveLen(10))
		Expect(page.Missing).To(BeZero())
		Expect(ramAPI.askedTrips).To(Equal([]int{195}))
	})

	It("fails the page when Ram gives none of its trips", func() {
		ramAPI.tripErrors = map[int]error{}
		for number := 141; number <= 150; number++ {
			ramAPI.tripErrors[number] = errRamDown
		}

		_, err := ramTruck.Trips(ctx, 150)

		Expect(err).To(MatchError(errRamDown))
	})

	It("still ends the list on a page where Ram has no trips at all", func() {
		ramAPI.tripsByNumber = tripsNumbered(150, 199)
		ramAPI.tripErrors = map[int]error{145: errRamThrottled}

		page, err := ramTruck.Trips(ctx, 150)

		Expect(err).NotTo(HaveOccurred())
		Expect(idsOf(page)).To(Equal([]string{"150"}))
		Expect(page.Missing).To(Equal(1))
		Expect(page.Next).To(Equal(140))
	})

	It("passes on Ram's trouble reading the last trip", func() {
		ramAPI.lastTripError = errRamDown

		_, err := ramTruck.Trips(ctx, 0)

		Expect(err).To(MatchError(errRamDown))
	})

	It("passes on why there's no access", func() {
		keeper.accessError = uconnect.ErrSessionExpired

		_, err := ramTruck.Trips(ctx, 0)

		Expect(err).To(MatchError(uconnect.ErrSessionExpired))
		Expect(ramAPI.askedTrips).To(BeEmpty())
	})
})

var _ = Describe("Truck.SavedTrips", func() {
	var (
		keeper   *fakeKeeper
		trips    *fakeTripStore
		ramAPI   *fakeRamAPI
		ramTruck *truck.Truck
		ctx      context.Context
	)

	BeforeEach(func() {
		keeper = &fakeKeeper{access: uconnect.Access{UID: "fake-uid"}}
		ramAPI = &fakeRamAPI{vehicles: []uconnect.Vehicle{{VIN: "FAKEVIN0000000001"}}}
		trips = &fakeTripStore{Memory: store.NewMemory()}
		ramTruck = truck.New(keeper, ramAPI, trips, &fakeMapMaker{})
		ctx = context.Background()
	})

	It("gives the newest saved trips without asking Ram about trips", func() {
		for number := 180; number <= 200; number++ {
			Expect(trips.SaveTrip(ctx, "FAKEVIN0000000001", number, fakeTrip(number))).To(Succeed())
		}

		page, err := ramTruck.SavedTrips(ctx)

		Expect(err).NotTo(HaveOccurred())
		Expect(idsOf(page)).To(Equal([]string{"200", "199", "198", "197", "196", "195", "194", "193", "192", "191"}))
		Expect(page.Next).To(Equal(190))
		Expect(ramAPI.tripVINs).To(BeEmpty())
		Expect(ramAPI.askedTrips).To(BeEmpty())
	})

	It("ends at trip 1", func() {
		Expect(trips.SaveTrip(ctx, "FAKEVIN0000000001", 1, fakeTrip(1))).To(Succeed())

		page, err := ramTruck.SavedTrips(ctx)

		Expect(err).NotTo(HaveOccurred())
		Expect(page.Next).To(BeZero())
	})

	It("gives an empty page before any trip is saved", func() {
		page, err := ramTruck.SavedTrips(ctx)

		Expect(err).NotTo(HaveOccurred())
		Expect(page.Trips).To(BeEmpty())
		Expect(page.Next).To(BeZero())
	})

	It("passes on the store's trouble", func() {
		trips.listError = errors.New("database is down")

		_, err := ramTruck.SavedTrips(ctx)

		Expect(err).To(MatchError("database is down"))
	})

	It("passes on why there's no access", func() {
		keeper.accessError = uconnect.ErrSessionExpired

		_, err := ramTruck.SavedTrips(ctx)

		Expect(err).To(MatchError(uconnect.ErrSessionExpired))
	})
})

func tripIDsOf(trips []uconnect.Trip) []string {
	return idsOf(truck.TripPage{Trips: trips})
}
