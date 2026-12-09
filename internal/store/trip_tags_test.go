package store

import (
	"bytes"
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// tripTagStore is what both stores do with trip tags, so the same specs
// run on each.
type tripTagStore interface {
	SaveTripTag(ctx context.Context, vin string, number int, tag TripTag) error
	TripTags(ctx context.Context, vin string) (map[int]TripTag, error)
}

func describeTripTags(name string, open func(ctx context.Context) tripTagStore) bool {
	return Describe(name+" trip tags", func() {
		const (
			firstVIN  = "FAKEVIN0000000001"
			secondVIN = "FAKEVIN0000000002"
		)
		var (
			tags tripTagStore
			ctx  context.Context
		)

		BeforeEach(func() {
			ctx = context.Background()
			tags = open(ctx)
		})

		tagsOf := func(vin string) map[int]TripTag {
			saved, err := tags.TripTags(ctx, vin)
			Expect(err).NotTo(HaveOccurred())
			return saved
		}

		It("has no tags before any trip is tagged", func() {
			Expect(tagsOf(firstVIN)).To(BeEmpty())
		})

		It("gives back each trip's tag and note by trip number", func() {
			Expect(tags.SaveTripTag(ctx, firstVIN, 200, TripTag{Purpose: "work", Note: "Fake client visit"})).To(Succeed())
			Expect(tags.SaveTripTag(ctx, firstVIN, 201, TripTag{Purpose: "personal"})).To(Succeed())

			Expect(tagsOf(firstVIN)).To(Equal(map[int]TripTag{
				200: {Purpose: "work", Note: "Fake client visit"},
				201: {Purpose: "personal"},
			}))
		})

		It("keeps a note on a trip whose purpose isn't said", func() {
			Expect(tags.SaveTripTag(ctx, firstVIN, 200, TripTag{Note: "Pretend errand"})).To(Succeed())

			Expect(tagsOf(firstVIN)).To(Equal(map[int]TripTag{200: {Note: "Pretend errand"}}))
		})

		It("keeps the newest tag on a trip", func() {
			Expect(tags.SaveTripTag(ctx, firstVIN, 200, TripTag{Purpose: "work", Note: "Fake client visit"})).To(Succeed())
			Expect(tags.SaveTripTag(ctx, firstVIN, 200, TripTag{Purpose: "personal"})).To(Succeed())

			Expect(tagsOf(firstVIN)).To(Equal(map[int]TripTag{200: {Purpose: "personal"}}))
		})

		It("forgets a trip's tag when an empty one is saved", func() {
			Expect(tags.SaveTripTag(ctx, firstVIN, 200, TripTag{Purpose: "work"})).To(Succeed())
			Expect(tags.SaveTripTag(ctx, firstVIN, 200, TripTag{})).To(Succeed())

			Expect(tagsOf(firstVIN)).To(BeEmpty())
		})

		It("forgets nothing when an untagged trip is cleared", func() {
			Expect(tags.SaveTripTag(ctx, firstVIN, 200, TripTag{})).To(Succeed())

			Expect(tagsOf(firstVIN)).To(BeEmpty())
		})

		It("keeps each truck's tags apart", func() {
			Expect(tags.SaveTripTag(ctx, firstVIN, 200, TripTag{Purpose: "work"})).To(Succeed())
			Expect(tags.SaveTripTag(ctx, secondVIN, 200, TripTag{Purpose: "personal"})).To(Succeed())

			Expect(tagsOf(firstVIN)).To(Equal(map[int]TripTag{200: {Purpose: "work"}}))
			Expect(tagsOf(secondVIN)).To(Equal(map[int]TripTag{200: {Purpose: "personal"}}))
		})

		It("keeps a tag on a trip number past what a 32-bit integer holds", func() {
			const bigNumber = 4_490_001_229
			Expect(tags.SaveTripTag(ctx, firstVIN, bigNumber, TripTag{Purpose: "work"})).To(Succeed())

			Expect(tagsOf(firstVIN)).To(Equal(map[int]TripTag{bigNumber: {Purpose: "work"}}))
		})

		It("doesn't let a change to the tags read reach back into the store", func() {
			Expect(tags.SaveTripTag(ctx, firstVIN, 200, TripTag{Purpose: "work"})).To(Succeed())
			tagsOf(firstVIN)[200] = TripTag{Purpose: "personal"}

			Expect(tagsOf(firstVIN)).To(Equal(map[int]TripTag{200: {Purpose: "work"}}))
		})
	})
}

var _ = describeTripTags("Memory", func(context.Context) tripTagStore {
	return NewMemory()
})

var _ = describeTripTags("Postgres", func(ctx context.Context) tripTagStore {
	postgres := openEmptyPostgres(ctx)
	_, err := postgres.pool.Exec(ctx, `TRUNCATE trip_tags`)
	Expect(err).NotTo(HaveOccurred())
	return postgres
})

var _ = Describe("Postgres trip tag notes", func() {
	const vin = "FAKEVIN0000000001"
	var (
		postgres *Postgres
		ctx      context.Context
	)

	BeforeEach(func() {
		ctx = context.Background()
		postgres = openEmptyPostgres(ctx)
		_, err := postgres.pool.Exec(ctx, `TRUNCATE trip_tags`)
		Expect(err).NotTo(HaveOccurred())
		Expect(postgres.SaveTripTag(ctx, vin, 200, TripTag{Purpose: "work", Note: "Fake client on Pretend Ave"})).To(Succeed())
	})

	It("are sealed in the database, since a note can name a client or a place", func() {
		var sealed []byte
		Expect(postgres.pool.QueryRow(ctx, `SELECT sealed_note FROM trip_tags WHERE number = 200`).Scan(&sealed)).To(Succeed())

		Expect(sealed).NotTo(BeEmpty())
		Expect(bytes.Contains(sealed, []byte("Pretend Ave"))).To(BeFalse())
	})

	It("aren't sealed at all when there's no note", func() {
		Expect(postgres.SaveTripTag(ctx, vin, 201, TripTag{Purpose: "personal"})).To(Succeed())
		var sealed []byte
		Expect(postgres.pool.QueryRow(ctx, `SELECT sealed_note FROM trip_tags WHERE number = 201`).Scan(&sealed)).To(Succeed())

		Expect(sealed).To(BeNil())
	})

	It("are dropped under another key, keeping the tag", func() {
		otherKey, err := OpenPostgres(ctx, testDatabaseURL, []byte("another-fake-key-of-32-bytes-ok!"))
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(otherKey.Close)

		Expect(otherKey.TripTags(ctx, vin)).To(Equal(map[int]TripTag{200: {Purpose: "work"}}))
	})

	It("won't open as a trip, since each kind is sealed for its own purpose", func() {
		_, err := postgres.pool.Exec(ctx, `INSERT INTO trips (vin, number, sealed)
			SELECT vin, number, sealed_note FROM trip_tags WHERE number = 200`)
		Expect(err).NotTo(HaveOccurred())

		_, found, err := postgres.SavedTrip(ctx, vin, 200)
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeFalse())
	})

	It("won't keep a purpose other than work or personal", func() {
		_, err := postgres.pool.Exec(ctx, `INSERT INTO trip_tags (vin, number, purpose) VALUES ($1, 202, 'holiday')`, vin)

		Expect(err).To(MatchError(ContainSubstring("trip_tags_purpose_check")))
	})
})

var _ = Describe("Postgres trip tags when the database has gone away", func() {
	It("says what it was doing", func() {
		ctx := context.Background()
		postgres := openEmptyPostgres(ctx)
		postgres.Close()

		_, readErr := postgres.TripTags(ctx, "FAKEVIN0000000001")
		saveErr := postgres.SaveTripTag(ctx, "FAKEVIN0000000001", 200, TripTag{Purpose: "work"})
		forgetErr := postgres.SaveTripTag(ctx, "FAKEVIN0000000001", 200, TripTag{})

		Expect(readErr).To(MatchError(ContainSubstring("reading the trips' tags")))
		Expect(saveErr).To(MatchError(ContainSubstring("saving a trip's tag")))
		Expect(forgetErr).To(MatchError(ContainSubstring("saving a trip's tag")))
		Expect(readErr).To(MatchError(ErrUnavailable))
	})
})
