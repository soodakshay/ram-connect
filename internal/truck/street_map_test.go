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

type routeAsked struct {
	route         []streetmap.Point
	width, height int
}

type fakeMapMaker struct {
	picture  []byte
	err      error
	askedFor [][2]float64

	routePicture []byte
	routeErr     error
	routesAsked  []routeAsked
}

func (m *fakeMapMaker) Picture(_ context.Context, latitude, longitude float64) ([]byte, error) {
	m.askedFor = append(m.askedFor, [2]float64{latitude, longitude})
	return m.picture, m.err
}

func (m *fakeMapMaker) RoutePicture(_ context.Context, route []streetmap.Point, width, height int) ([]byte, error) {
	m.routesAsked = append(m.routesAsked, routeAsked{route: route, width: width, height: height})
	return m.routePicture, m.routeErr
}

var _ = Describe("Truck.Map", func() {
	var (
		keeper     *fakeKeeper
		ramAPI     *fakeRamAPI
		mapMaker   *fakeMapMaker
		ramTruck   *truck.Truck
		ctx        context.Context
		parkedHere *uconnect.Location
		errRamDown = errors.New("connection refused")
	)

	BeforeEach(func() {
		keeper = &fakeKeeper{access: uconnect.Access{UID: "fake-uid", PIN: "1234"}}
		parkedHere = &uconnect.Location{Latitude: 10.5, Longitude: -20.25}
		ramAPI = &fakeRamAPI{
			vehicles: []uconnect.Vehicle{{VIN: "FAKEVIN0000000001"}},
			status:   uconnect.Status{Location: parkedHere},
		}
		mapMaker = &fakeMapMaker{picture: []byte("fake map picture")}
		ramTruck = truck.New(keeper, ramAPI, store.NewMemory(), mapMaker)
		ctx = context.Background()
	})

	It("draws the map where the last overview saw the truck, without asking Ram again", func() {
		_, err := ramTruck.Overview(ctx)
		Expect(err).NotTo(HaveOccurred())

		picture, err := ramTruck.Map(ctx)

		Expect(err).NotTo(HaveOccurred())
		Expect(picture).To(Equal([]byte("fake map picture")))
		Expect(mapMaker.askedFor).To(Equal([][2]float64{{10.5, -20.25}}))
		Expect(ramAPI.statusVINs).To(HaveLen(1))
	})

	It("asks Ram where the truck is when no overview has been read", func() {
		_, err := ramTruck.Map(ctx)

		Expect(err).NotTo(HaveOccurred())
		Expect(ramAPI.statusVINs).To(Equal([]string{"FAKEVIN0000000001"}))
		Expect(mapMaker.askedFor).To(Equal([][2]float64{{10.5, -20.25}}))
	})

	It("draws each place once, and again once the truck moves", func() {
		_, _ = ramTruck.Map(ctx)
		_, _ = ramTruck.Map(ctx)
		Expect(mapMaker.askedFor).To(HaveLen(1))

		ramAPI.status.Location = &uconnect.Location{Latitude: 11, Longitude: -21}
		_, _ = ramTruck.Overview(ctx)
		_, err := ramTruck.Map(ctx)

		Expect(err).NotTo(HaveOccurred())
		Expect(mapMaker.askedFor).To(Equal([][2]float64{{10.5, -20.25}, {11, -21}}))
	})

	It("never uses a place from another account's truck", func() {
		_, _ = ramTruck.Overview(ctx)

		keeper.access.UID = "another-fake-uid"
		ramAPI.vehicles = []uconnect.Vehicle{{VIN: "FAKEVIN0000000002"}}
		ramAPI.status.Location = &uconnect.Location{Latitude: -33, Longitude: 151}
		_, err := ramTruck.Map(ctx)

		Expect(err).NotTo(HaveOccurred())
		Expect(ramAPI.statusVINs).To(Equal([]string{"FAKEVIN0000000001", "FAKEVIN0000000002"}))
		Expect(mapMaker.askedFor).To(Equal([][2]float64{{-33, 151}}))
	})

	It("says so when the truck hasn't reported where it is", func() {
		ramAPI.status.Location = nil
		_, _ = ramTruck.Overview(ctx)

		_, err := ramTruck.Map(ctx)

		Expect(err).To(MatchError(truck.ErrNoLocation))
		Expect(mapMaker.askedFor).To(BeEmpty())
	})

	It("passes on why there's no access", func() {
		keeper.accessError = uconnect.ErrSessionExpired

		_, err := ramTruck.Map(ctx)

		Expect(err).To(MatchError(uconnect.ErrSessionExpired))
	})

	It("passes on Ram's error when it can't say where the truck is", func() {
		ramAPI.statusError = errRamDown

		_, err := ramTruck.Map(ctx)

		Expect(err).To(MatchError(errRamDown))
		Expect(mapMaker.askedFor).To(BeEmpty())
	})

	It("passes on the map's error and draws it again next time", func() {
		errNoTiles := errors.New("no tiles")
		mapMaker.err = errNoTiles

		_, err := ramTruck.Map(ctx)
		Expect(err).To(MatchError(errNoTiles))

		mapMaker.err = nil
		_, err = ramTruck.Map(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(mapMaker.askedFor).To(HaveLen(2))
	})
})
