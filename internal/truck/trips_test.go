package truck_test

import (
	"context"
	"errors"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/store"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

// fakeTripStore is the memory store, failing when told.
type fakeTripStore struct {
	*store.Memory
	readError    error
	saveError    error
	listError    error
	numbersError error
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

func (f *fakeTripStore) SavedTripsBelow(ctx context.Context, vin string, below, count int) ([]uconnect.Trip, error) {
	if f.listError != nil {
		return nil, f.listError
	}
	return f.Memory.SavedTripsBelow(ctx, vin, below, count)
}

func (f *fakeTripStore) SavedTripNumbers(ctx context.Context, vin string) ([]int, error) {
	if f.numbersError != nil {
		return nil, f.numbersError
	}
	return f.Memory.SavedTripNumbers(ctx, vin)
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

func tripIDsOf(trips []uconnect.Trip) []string {
	ids := []string{}
	for _, trip := range trips {
		ids = append(ids, trip.ID)
	}
	return ids
}

var _ = Describe("Truck.SavedTrips", func() {
	const vin = "FAKEVIN0000000001"
	var (
		keeper   *fakeKeeper
		trips    *fakeTripStore
		ramAPI   *fakeRamAPI
		ramTruck *truck.Truck
		ctx      context.Context
	)

	BeforeEach(func() {
		keeper = &fakeKeeper{access: uconnect.Access{UID: "fake-uid"}}
		ramAPI = &fakeRamAPI{vehicles: []uconnect.Vehicle{{VIN: vin}}}
		trips = &fakeTripStore{Memory: store.NewMemory()}
		ramTruck = truck.New(keeper, ramAPI, trips, &fakeMapMaker{})
		ctx = context.Background()
	})

	saveTrips := func(from, to int) {
		for number := from; number <= to; number++ {
			Expect(trips.SaveTrip(ctx, vin, number, fakeTrip(number))).To(Succeed())
		}
	}

	It("gives the newest twenty saved trips without asking Ram about trips", func() {
		saveTrips(171, 200)

		page, err := ramTruck.SavedTrips(ctx, 0)

		Expect(err).NotTo(HaveOccurred())
		Expect(page.Trips).To(HaveLen(20))
		Expect(page.Trips[0].ID).To(Equal("200"))
		Expect(page.Next).To(Equal(181))
		Expect(page.Sync).To(BeNil())
		Expect(ramAPI.tripVINs).To(BeEmpty())
		Expect(ramAPI.askedTrips).To(BeEmpty())
	})

	It("gives the page below the number it's given, and ends on a page that isn't full", func() {
		saveTrips(171, 200)

		page, err := ramTruck.SavedTrips(ctx, 181)

		Expect(err).NotTo(HaveOccurred())
		Expect(tripIDsOf(page.Trips)).To(Equal([]string{"180", "179", "178", "177", "176", "175", "174", "173", "172", "171"}))
		Expect(page.Next).To(BeZero())
	})

	It("gives an empty page before any trip is saved", func() {
		page, err := ramTruck.SavedTrips(ctx, 0)

		Expect(err).NotTo(HaveOccurred())
		Expect(page.Trips).To(BeEmpty())
		Expect(page.Next).To(BeZero())
	})

	It("passes on the store's trouble", func() {
		trips.listError = errors.New("database is down")

		_, err := ramTruck.SavedTrips(ctx, 0)

		Expect(err).To(MatchError("database is down"))
	})

	It("passes on why there's no access", func() {
		keeper.accessError = uconnect.ErrSessionExpired

		_, err := ramTruck.SavedTrips(ctx, 0)

		Expect(err).To(MatchError(uconnect.ErrSessionExpired))
	})
})
