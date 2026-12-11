package truck_test

import (
	"context"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/store"
	"ram-connect/internal/streetmap"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

func fakeTripWithRoute(number int) uconnect.Trip {
	trip := fakeTrip(number)
	trip.Route = []uconnect.RoutePoint{{Latitude: 1.5, Longitude: 2.5}, {Latitude: 3.5, Longitude: 4.5}}
	return trip
}

var _ = Describe("Truck.TripMap", func() {
	const vin = "FAKEVIN0000000001"

	var (
		keeper     *fakeKeeper
		ramAPI     *fakeRamAPI
		trips      *fakeTripStore
		mapMaker   *fakeMapMaker
		ramTruck   *truck.Truck
		ctx        context.Context
		errRamDown = errors.New("connection refused")
		fakeRoute  = []streetmap.Point{{Latitude: 1.5, Longitude: 2.5}, {Latitude: 3.5, Longitude: 4.5}}
	)

	BeforeEach(func() {
		keeper = &fakeKeeper{access: uconnect.Access{UID: "fake-uid"}}
		ramAPI = &fakeRamAPI{
			vehicles:      []uconnect.Vehicle{{VIN: vin}},
			tripsByNumber: map[int]uconnect.Trip{199: fakeTripWithRoute(199), 198: fakeTrip(198)},
		}
		trips = &fakeTripStore{Memory: store.NewMemory()}
		mapMaker = &fakeMapMaker{routePicture: []byte("fake route picture")}
		ramTruck = truck.New(keeper, ramAPI, trips, mapMaker)
		ctx = context.Background()
	})

	It("draws a saved trip's route at full size, without asking Ram", func() {
		Expect(trips.SaveTrip(ctx, vin, 200, fakeTripWithRoute(200))).To(Succeed())

		picture, err := ramTruck.TripMap(ctx, 200, truck.TripMapFull)

		Expect(err).NotTo(HaveOccurred())
		Expect(picture).To(Equal([]byte("fake route picture")))
		Expect(mapMaker.routesAsked).To(Equal([]routeAsked{{route: fakeRoute, width: 720, height: 420}}))
		Expect(ramAPI.askedTrips).To(BeEmpty())
	})

	It("draws a thumbnail for a trip's tile", func() {
		_, err := ramTruck.TripMap(ctx, 199, truck.TripMapThumbnail)

		Expect(err).NotTo(HaveOccurred())
		Expect(mapMaker.routesAsked).To(Equal([]routeAsked{{route: fakeRoute, width: 660, height: 300}}))
	})

	It("reads a trip that isn't saved from Ram, and saves it", func() {
		_, err := ramTruck.TripMap(ctx, 199, truck.TripMapFull)

		Expect(err).NotTo(HaveOccurred())
		Expect(ramAPI.askedTrips).To(Equal([]int{199}))
		_, saved, _ := trips.SavedTrip(ctx, vin, 199)
		Expect(saved).To(BeTrue())
	})

	It("says there's no route when the trip has none", func() {
		_, err := ramTruck.TripMap(ctx, 198, truck.TripMapFull)

		Expect(err).To(MatchError(truck.ErrNoRoute))
		Expect(mapMaker.routesAsked).To(BeEmpty())
	})

	It("refuses a size it doesn't know, without asking anyone", func() {
		_, err := ramTruck.TripMap(ctx, 199, truck.TripMapSize("huge"))

		Expect(err).To(MatchError(truck.ErrUnknownMapSize))
		Expect(ramAPI.vehicleLists).To(BeZero())
	})

	DescribeTable("passes on why it can't have the trip",
		func(breakIt func(), wanted error) {
			breakIt()

			_, err := ramTruck.TripMap(ctx, 199, truck.TripMapFull)

			Expect(err).To(MatchError(wanted))
			Expect(mapMaker.routesAsked).To(BeEmpty())
		},
		Entry("no access", func() { keeper.accessError = uconnect.ErrSessionExpired }, uconnect.ErrSessionExpired),
		Entry("no such trip", func() { delete(ramAPI.tripsByNumber, 199) }, uconnect.ErrNoTrip),
		Entry("Ram is down", func() { ramAPI.tripErrors = map[int]error{199: errRamDown} }, errRamDown),
		Entry("the store is down", func() { trips.readError = store.ErrUnavailable }, store.ErrUnavailable),
	)

	It("passes on the map's trouble", func() {
		mapMaker.routeErr = streetmap.ErrUnavailable

		_, err := ramTruck.TripMap(ctx, 199, truck.TripMapFull)

		Expect(err).To(MatchError(streetmap.ErrUnavailable))
	})
})
