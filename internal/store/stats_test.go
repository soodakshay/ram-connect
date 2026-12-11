package store

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/uconnect"
)

// tripsSinceStore is what the driving stats need from either store.
type tripsSinceStore interface {
	SaveTrip(ctx context.Context, vin string, number int, trip uconnect.Trip) error
	SavedTripsSince(ctx context.Context, vin string, since time.Time) ([]uconnect.Trip, error)
}

func describeTripsSince(name string, open func(ctx context.Context) tripsSinceStore) bool {
	return Describe(name+" trips for the driving stats", func() {
		const vin = "FAKEVIN0000000001"
		var (
			state tripsSinceStore
			ctx   context.Context
			since time.Time
		)

		BeforeEach(func() {
			ctx = context.Background()
			since = time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
			state = open(ctx)
		})

		It("lists the trips that started since then, newest first", func() {
			Expect(state.SaveTrip(ctx, vin, 7, fakeStoredTrip(7, since.Add(48*time.Hour)))).To(Succeed())
			Expect(state.SaveTrip(ctx, vin, 9, fakeStoredTrip(9, since.Add(72*time.Hour)))).To(Succeed())
			Expect(state.SaveTrip(ctx, vin, 8, fakeStoredTrip(8, since))).To(Succeed())
			Expect(state.SaveTrip(ctx, vin, 3, fakeStoredTrip(3, since.Add(-time.Minute)))).To(Succeed())

			trips, err := state.SavedTripsSince(ctx, vin, since)

			Expect(err).NotTo(HaveOccurred())
			Expect(tripIDs(trips)).To(Equal([]string{"9", "7", "8"}))
		})

		It("leaves out other trucks' trips", func() {
			Expect(state.SaveTrip(ctx, "FAKEVIN0000000002", 5, fakeStoredTrip(5, since.Add(time.Hour)))).To(Succeed())

			trips, err := state.SavedTripsSince(ctx, vin, since)

			Expect(err).NotTo(HaveOccurred())
			Expect(trips).To(BeEmpty())
		})
	})
}

var _ = describeTripsSince("Memory", func(context.Context) tripsSinceStore {
	return NewMemory()
})

var _ = describeTripsSince("Postgres", func(ctx context.Context) tripsSinceStore {
	return openEmptyPostgres(ctx)
})

var _ = Describe("Postgres trips for the driving stats", func() {
	const vin = "FAKEVIN0000000001"
	var (
		ctx      context.Context
		postgres *Postgres
		since    time.Time
	)

	BeforeEach(func() {
		ctx = context.Background()
		since = time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
		postgres = openEmptyPostgres(ctx)
	})

	It("leaves out a trip that won't open", func() {
		Expect(postgres.SaveTrip(ctx, vin, 200, fakeStoredTrip(200, since.Add(time.Hour)))).To(Succeed())
		Expect(postgres.SaveTrip(ctx, vin, 199, fakeStoredTrip(199, since.Add(time.Minute)))).To(Succeed())
		_, err := postgres.pool.Exec(ctx, `UPDATE trips SET sealed = $1 WHERE number = 200`, []byte{1, 2})
		Expect(err).NotTo(HaveOccurred())

		trips, err := postgres.SavedTripsSince(ctx, vin, since)

		Expect(err).NotTo(HaveOccurred())
		Expect(tripIDs(trips)).To(Equal([]string{"199"}))
	})

	It("says what it was doing when the database has gone away", func() {
		postgres.Close()

		_, err := postgres.SavedTripsSince(ctx, vin, since)

		Expect(err).To(MatchError(ContainSubstring("reading the saved trips for stats")))
		Expect(err).To(MatchError(ErrUnavailable))
	})
})
