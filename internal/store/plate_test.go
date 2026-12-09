package store

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// plateStore is what both stores do with the plate, so the same specs run
// on each.
type plateStore interface {
	SavePlate(ctx context.Context, vin string, plate Plate) error
	Plate(ctx context.Context, vin string) (Plate, error)
}

func describePlates(name string, open func(ctx context.Context) plateStore) bool {
	return Describe(name+" plates", func() {
		const (
			firstVIN  = "FAKEVIN0000000001"
			secondVIN = "FAKEVIN0000000002"
		)
		var (
			plates plateStore
			ctx    context.Context
		)

		BeforeEach(func() {
			ctx = context.Background()
			plates = open(ctx)
		})

		plateOf := func(vin string) string {
			plate, err := plates.Plate(ctx, vin)
			Expect(err).NotTo(HaveOccurred())
			return plate.Plate
		}
		saved := func(plate string) Plate { return Plate{Plate: plate} }
		mount := &PlateMount{X: 0.18, Y: 0.72, Width: 0.11, Turn: 32, Tilt: -2.5}

		It("has no plate before one is saved", func() {
			Expect(plates.Plate(ctx, firstVIN)).To(Equal(Plate{}))
		})

		It("gives back the plate saved for a truck", func() {
			Expect(plates.SavePlate(ctx, firstVIN, saved("FAKE 01"))).To(Succeed())

			Expect(plateOf(firstVIN)).To(Equal("FAKE 01"))
		})

		It("keeps the newest plate", func() {
			Expect(plates.SavePlate(ctx, firstVIN, saved("FAKE 01"))).To(Succeed())
			Expect(plates.SavePlate(ctx, firstVIN, saved("TEST 99"))).To(Succeed())

			Expect(plateOf(firstVIN)).To(Equal("TEST 99"))
		})

		It("forgets the plate when an empty one is saved", func() {
			Expect(plates.SavePlate(ctx, firstVIN, saved("FAKE 01"))).To(Succeed())
			Expect(plates.SavePlate(ctx, firstVIN, saved(""))).To(Succeed())

			Expect(plateOf(firstVIN)).To(BeEmpty())
		})

		It("has no place on the picture until the plate is put somewhere", func() {
			Expect(plates.SavePlate(ctx, firstVIN, saved("FAKE 01"))).To(Succeed())

			Expect(plates.Plate(ctx, firstVIN)).To(Equal(Plate{Plate: "FAKE 01"}))
		})

		It("keeps where the plate sits on the picture", func() {
			Expect(plates.SavePlate(ctx, firstVIN, Plate{Plate: "FAKE 01", Mount: mount})).To(Succeed())

			Expect(plates.Plate(ctx, firstVIN)).To(Equal(Plate{Plate: "FAKE 01", Mount: mount}))
		})

		It("moves the plate back to the app's guess when saved without a place", func() {
			Expect(plates.SavePlate(ctx, firstVIN, Plate{Plate: "FAKE 01", Mount: mount})).To(Succeed())
			Expect(plates.SavePlate(ctx, firstVIN, saved("FAKE 01"))).To(Succeed())

			Expect(plates.Plate(ctx, firstVIN)).To(Equal(Plate{Plate: "FAKE 01"}))
		})

		It("doesn't let a change to the saved place reach back into the store", func() {
			placed := *mount
			Expect(plates.SavePlate(ctx, firstVIN, Plate{Plate: "FAKE 01", Mount: &placed})).To(Succeed())
			placed.X = 0.9
			read, err := plates.Plate(ctx, firstVIN)
			Expect(err).NotTo(HaveOccurred())
			read.Mount.Y = 0.1

			Expect(plates.Plate(ctx, firstVIN)).To(Equal(Plate{Plate: "FAKE 01", Mount: mount}))
		})

		It("forgets the place along with the plate", func() {
			Expect(plates.SavePlate(ctx, firstVIN, Plate{Plate: "FAKE 01", Mount: mount})).To(Succeed())
			Expect(plates.SavePlate(ctx, firstVIN, saved(""))).To(Succeed())
			Expect(plates.SavePlate(ctx, firstVIN, saved("FAKE 01"))).To(Succeed())

			Expect(plates.Plate(ctx, firstVIN)).To(Equal(Plate{Plate: "FAKE 01"}))
		})

		It("keeps each truck's plate apart", func() {
			Expect(plates.SavePlate(ctx, firstVIN, saved("FAKE 01"))).To(Succeed())
			Expect(plates.SavePlate(ctx, secondVIN, saved("TEST 99"))).To(Succeed())

			Expect(plateOf(firstVIN)).To(Equal("FAKE 01"))
			Expect(plateOf(secondVIN)).To(Equal("TEST 99"))
		})
	})
}

var _ = describePlates("Memory", func(context.Context) plateStore {
	return NewMemory()
})

var _ = describePlates("Postgres", func(ctx context.Context) plateStore {
	postgres := openEmptyPostgres(ctx)
	_, err := postgres.pool.Exec(ctx, `TRUNCATE plates`)
	Expect(err).NotTo(HaveOccurred())
	return postgres
})

var _ = Describe("Postgres plates when the database has gone away", func() {
	It("says what it was doing", func() {
		ctx := context.Background()
		postgres := openEmptyPostgres(ctx)
		postgres.Close()

		_, readErr := postgres.Plate(ctx, "FAKEVIN0000000001")
		saveErr := postgres.SavePlate(ctx, "FAKEVIN0000000001", Plate{Plate: "FAKE 01"})
		forgetErr := postgres.SavePlate(ctx, "FAKEVIN0000000001", Plate{})

		Expect(readErr).To(MatchError(ContainSubstring("reading the plate")))
		Expect(saveErr).To(MatchError(ContainSubstring("saving the plate")))
		Expect(forgetErr).To(MatchError(ContainSubstring("saving the plate")))
		Expect(readErr).To(MatchError(ErrUnavailable))
		Expect(saveErr).To(MatchError(ErrUnavailable))
	})
})

var _ = Describe("Postgres plates' places on the picture", func() {
	It("won't keep half a place", func() {
		ctx := context.Background()
		postgres := openEmptyPostgres(ctx)
		_, err := postgres.pool.Exec(ctx, `TRUNCATE plates`)
		Expect(err).NotTo(HaveOccurred())

		_, err = postgres.pool.Exec(ctx, `INSERT INTO plates (vin, plate, mount_x) VALUES ('FAKEVIN0000000001', 'FAKE 01', 0.5)`)

		Expect(err).To(MatchError(ContainSubstring("plates_mount_whole")))
	})
})
