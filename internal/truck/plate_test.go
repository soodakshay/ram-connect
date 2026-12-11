package truck_test

import (
	"context"
	"errors"
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/store"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

// failingPlateStore turns down every save and read with failure.
type failingPlateStore struct{ failure error }

func (f failingPlateStore) SavePlate(context.Context, string, store.Plate) error { return f.failure }
func (f failingPlateStore) Plate(context.Context, string) (store.Plate, error) {
	return store.Plate{}, f.failure
}

var _ = Describe("The truck's licence plate", func() {
	const vin = "FAKEVIN0000000001"
	var (
		keeper   *fakeKeeper
		ramAPI   *fakeRamAPI
		plates   *store.Memory
		ramTruck *truck.Truck
		ctx      context.Context
	)

	// platePart and setPlate keep the specs about the characters short.
	platePart := func(plate store.Plate, err error) string {
		Expect(err).NotTo(HaveOccurred())
		return plate.Plate
	}
	setPlate := func(typed string) (store.Plate, error) {
		return ramTruck.SetPlate(ctx, store.Plate{Plate: typed})
	}

	BeforeEach(func() {
		keeper = &fakeKeeper{access: uconnect.Access{UID: "fake-uid", PIN: "1234"}}
		ramAPI = &fakeRamAPI{vehicles: []uconnect.Vehicle{{VIN: vin}}}
		plates = store.NewMemory()
		ramTruck = truck.New(keeper, ramAPI, store.NewMemory(), &fakeMapMaker{})
		ramTruck.KeepPlates(plates)
		ctx = context.Background()
	})

	It("has none until one is set", func() {
		Expect(ramTruck.Plate(ctx)).To(Equal(store.Plate{}))
	})

	It("keeps the plate with the truck's VIN", func() {
		Expect(platePart(setPlate("FAKE 01"))).To(Equal("FAKE 01"))

		Expect(platePart(ramTruck.Plate(ctx))).To(Equal("FAKE 01"))
		Expect(platePart(plates.Plate(ctx, vin))).To(Equal("FAKE 01"))
	})

	It("forgets the plate when it's set to nothing", func() {
		Expect(platePart(setPlate("FAKE 01"))).To(Equal("FAKE 01"))
		Expect(platePart(setPlate("   "))).To(Equal(""))

		Expect(ramTruck.Plate(ctx)).To(Equal(store.Plate{}))
	})

	DescribeTable("writes a plate the way it's stamped",
		func(typed, kept string) {
			Expect(platePart(setPlate(typed))).To(Equal(kept))
		},
		Entry("in capitals", "fake 01", "FAKE 01"),
		Entry("without spaces around it", "  TEST 99 ", "TEST 99"),
		Entry("with one space between the groups", "FAKE    01", "FAKE 01"),
		Entry("with no space at all", "ABCD1234", "ABCD1234"),
		Entry("as short as two characters", "A1", "A1"),
	)

	DescribeTable("turns down what a province wouldn't issue",
		func(typed string) {
			_, err := setPlate(typed)

			Expect(err).To(MatchError(truck.ErrBadPlate))
			Expect(plates.Plate(ctx, vin)).To(Equal(store.Plate{}))
		},
		Entry("a single character", "A"),
		Entry("more than eight characters", "ABCDE 12345"),
		Entry("three groups", "AB CD 12"),
		Entry("punctuation", "FAKE-01"),
		Entry("letters from outside A to Z", "FÄKE 01"),
	)

	Context("placed on the truck's picture", func() {
		placed := store.PlateMount{X: 0.18, Y: 0.72, Width: 0.11, Turn: 32, Tilt: -2.5}

		It("keeps where it sits along with the plate", func() {
			kept, err := ramTruck.SetPlate(ctx, store.Plate{Plate: "fake 01", Mount: &placed})

			Expect(err).NotTo(HaveOccurred())
			Expect(kept).To(Equal(store.Plate{Plate: "FAKE 01", Mount: &placed}))
			Expect(ramTruck.Plate(ctx)).To(Equal(store.Plate{Plate: "FAKE 01", Mount: &placed}))
		})

		It("lets go of the place when the plate is taken off", func() {
			kept, err := ramTruck.SetPlate(ctx, store.Plate{Plate: "", Mount: &placed})

			Expect(err).NotTo(HaveOccurred())
			Expect(kept).To(Equal(store.Plate{}))
		})

		It("takes the very edges of what's allowed", func() {
			edges := store.PlateMount{X: 0, Y: 1, Width: 0.5, Turn: -70, Tilt: 30}

			_, err := ramTruck.SetPlate(ctx, store.Plate{Plate: "FAKE 01", Mount: &edges})

			Expect(err).NotTo(HaveOccurred())
		})

		DescribeTable("turns down a place that can't look mounted",
			func(change func(mount *store.PlateMount)) {
				mount := placed
				change(&mount)

				_, err := ramTruck.SetPlate(ctx, store.Plate{Plate: "FAKE 01", Mount: &mount})

				Expect(err).To(MatchError(truck.ErrBadPlateMount))
				Expect(plates.Plate(ctx, vin)).To(Equal(store.Plate{}))
			},
			Entry("left of the picture", func(mount *store.PlateMount) { mount.X = -0.01 }),
			Entry("right of the picture", func(mount *store.PlateMount) { mount.X = 1.01 }),
			Entry("above the picture", func(mount *store.PlateMount) { mount.Y = -0.2 }),
			Entry("below the picture", func(mount *store.PlateMount) { mount.Y = 1.5 }),
			Entry("too small to see", func(mount *store.PlateMount) { mount.Width = 0.01 }),
			Entry("bigger than half the picture", func(mount *store.PlateMount) { mount.Width = 0.6 }),
			Entry("turned nearly edge on", func(mount *store.PlateMount) { mount.Turn = 80 }),
			Entry("turned nearly edge on the other way", func(mount *store.PlateMount) { mount.Turn = -71 }),
			Entry("tilted too far", func(mount *store.PlateMount) { mount.Tilt = 45 }),
			Entry("tilted too far the other way", func(mount *store.PlateMount) { mount.Tilt = -31 }),
			Entry("not a number", func(mount *store.PlateMount) { mount.X = math.NaN() }),
		)

		It("checks the plate before the place", func() {
			bad := store.PlateMount{Width: 2}

			_, err := ramTruck.SetPlate(ctx, store.Plate{Plate: "AB CD 12", Mount: &bad})

			Expect(err).To(MatchError(truck.ErrBadPlate))
		})
	})

	It("says so when nothing was set up to keep plates", func() {
		bare := truck.New(keeper, ramAPI, store.NewMemory(), &fakeMapMaker{})

		Expect(bare.Plate(ctx)).To(Equal(store.Plate{}))
		_, err := bare.SetPlate(ctx, store.Plate{Plate: "FAKE 01"})
		Expect(err).To(MatchError(truck.ErrPlatesNotKept))
	})

	Context("when the Ram session can't be used", func() {
		BeforeEach(func() {
			keeper.accessError = uconnect.ErrSessionExpired
		})

		It("passes the trouble on, reading or saving", func() {
			_, readErr := ramTruck.Plate(ctx)
			_, saveErr := setPlate("FAKE 01")

			Expect(readErr).To(MatchError(uconnect.ErrSessionExpired))
			Expect(saveErr).To(MatchError(uconnect.ErrSessionExpired))
		})
	})

	Context("when the store has trouble", func() {
		failure := errors.New("fake database trouble")

		BeforeEach(func() {
			ramTruck.KeepPlates(failingPlateStore{failure: failure})
		})

		It("says what it was doing when saving", func() {
			_, err := setPlate("FAKE 01")

			Expect(err).To(MatchError(failure))
			Expect(err).To(MatchError(ContainSubstring("keeping the plate")))
		})

		It("passes reading trouble on", func() {
			_, err := ramTruck.Plate(ctx)

			Expect(err).To(MatchError(failure))
		})
	})
})
