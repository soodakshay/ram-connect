package store

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/uconnect"
)

// stateStore is everything both stores do, so the same specs run on each.
type stateStore interface {
	AddDevice(ctx context.Context, tokenHash []byte, expiresAt time.Time) error
	HasDevice(ctx context.Context, tokenHash []byte, now time.Time) (bool, error)
	ForgetDevices(ctx context.Context) error
	SaveSession(ctx context.Context, saved uconnect.SavedSession) error
	LoadSession(ctx context.Context) (uconnect.SavedSession, error)
	DeleteSession(ctx context.Context) error
	SaveTrip(ctx context.Context, vin string, number int, trip uconnect.Trip) error
	SavedTrip(ctx context.Context, vin string, number int) (uconnect.Trip, bool, error)
	SavedTripsBelow(ctx context.Context, vin string, below, count int) ([]uconnect.Trip, error)
	SavedTripNumbers(ctx context.Context, vin string) ([]int, error)
}

var testSealingKey = []byte("fake-sealing-key-of-32-bytes-ok!")

func fakeSavedSession() uconnect.SavedSession {
	return uconnect.SavedSession{
		UID: "fake-uid", LoginToken: "fake-login-token", CookieSite: "https://login.example/",
		Cookies: []uconnect.SavedCookie{{Name: "gmid", Value: "fake-gmid"}}, PIN: "1234",
	}
}

func fakeStoredTrip(number int, startedAt time.Time) uconnect.Trip {
	return uconnect.Trip{
		ID:        uconnectID(number),
		StartedAt: startedAt,
		EndedAt:   startedAt.Add(9 * time.Minute),
		Distance:  &uconnect.Measurement{Value: 5.5, Unit: "km"},
		FuelUsed:  &uconnect.Measurement{Value: 0.5, Unit: "L"},
		Start:     &uconnect.TripPlace{Latitude: 10.123456, Longitude: -20.654321, Name: "Fake Place", Address: "12 Fake St, Faketown"},
		End:       &uconnect.TripPlace{Latitude: 10.2, Longitude: -20.7, Address: "34 Pretend Ave, Faketown"},
		Route:     []uconnect.RoutePoint{{Latitude: 10.123456, Longitude: -20.654321}, {Latitude: 10.2, Longitude: -20.7}},
	}
}

func describeStore(name string, open func(ctx context.Context) stateStore) bool {
	return Describe(name, func() {
		var (
			state stateStore
			ctx   context.Context
			now   time.Time
		)

		BeforeEach(func() {
			ctx = context.Background()
			now = time.Date(2026, 12, 8, 16, 0, 0, 0, time.UTC)
			state = open(ctx)
		})

		Describe("devices", func() {
			firstDevice := []byte("fake-hash-of-the-first-device--!")
			secondDevice := []byte("fake-hash-of-the-second-device-!")

			It("knows a device until it expires", func() {
				Expect(state.AddDevice(ctx, firstDevice, now.Add(time.Hour))).To(Succeed())

				Expect(state.HasDevice(ctx, firstDevice, now)).To(BeTrue())
				Expect(state.HasDevice(ctx, firstDevice, now.Add(time.Hour))).To(BeFalse())
				Expect(state.HasDevice(ctx, secondDevice, now)).To(BeFalse())
			})

			It("gives a device that signs in again its new expiry", func() {
				Expect(state.AddDevice(ctx, firstDevice, now.Add(time.Hour))).To(Succeed())
				Expect(state.AddDevice(ctx, firstDevice, now.Add(2*time.Hour))).To(Succeed())

				Expect(state.HasDevice(ctx, firstDevice, now.Add(90*time.Minute))).To(BeTrue())
			})

			It("forgets every device at once", func() {
				Expect(state.AddDevice(ctx, firstDevice, now.Add(time.Hour))).To(Succeed())
				Expect(state.AddDevice(ctx, secondDevice, now.Add(time.Hour))).To(Succeed())

				Expect(state.ForgetDevices(ctx)).To(Succeed())

				Expect(state.HasDevice(ctx, firstDevice, now)).To(BeFalse())
				Expect(state.HasDevice(ctx, secondDevice, now)).To(BeFalse())
			})
		})

		Describe("the Ram session", func() {
			It("has nothing to load before one is saved", func() {
				_, err := state.LoadSession(ctx)

				Expect(err).To(MatchError(uconnect.ErrNoSavedSession))
			})

			It("loads what was saved, cookies and PIN included", func() {
				Expect(state.SaveSession(ctx, fakeSavedSession())).To(Succeed())

				Expect(state.LoadSession(ctx)).To(Equal(fakeSavedSession()))
			})

			It("keeps only the latest", func() {
				Expect(state.SaveSession(ctx, fakeSavedSession())).To(Succeed())
				newer := fakeSavedSession()
				newer.LoginToken = "fake-newer-login-token"
				Expect(state.SaveSession(ctx, newer)).To(Succeed())

				Expect(state.LoadSession(ctx)).To(Equal(newer))
			})

			It("has nothing to load once it's deleted", func() {
				Expect(state.SaveSession(ctx, fakeSavedSession())).To(Succeed())

				Expect(state.DeleteSession(ctx)).To(Succeed())

				_, err := state.LoadSession(ctx)
				Expect(err).To(MatchError(uconnect.ErrNoSavedSession))
			})
		})

		Describe("trips", func() {
			const vin = "FAKEVIN0000000001"

			It("gives back a saved trip as it was", func() {
				trip := fakeStoredTrip(200, now)
				Expect(state.SaveTrip(ctx, vin, 200, trip)).To(Succeed())

				saved, found, err := state.SavedTrip(ctx, vin, 200)

				Expect(err).NotTo(HaveOccurred())
				Expect(found).To(BeTrue())
				Expect(saved.StartedAt).To(BeTemporally("==", trip.StartedAt))
				Expect(saved.ID).To(Equal("200"))
				Expect(saved.Distance).To(Equal(trip.Distance))
				Expect(saved.FuelUsed).To(Equal(trip.FuelUsed))
				Expect(saved.AverageSpeed).To(BeNil())
				Expect(saved.Start).To(Equal(trip.Start))
				Expect(saved.End).To(Equal(trip.End))
				Expect(saved.Route).To(Equal(trip.Route))
			})

			It("says when a trip wasn't saved", func() {
				_, found, err := state.SavedTrip(ctx, vin, 199)

				Expect(err).NotTo(HaveOccurred())
				Expect(found).To(BeFalse())
			})

			It("keeps each truck's trips apart", func() {
				Expect(state.SaveTrip(ctx, vin, 200, fakeStoredTrip(200, now))).To(Succeed())

				_, found, err := state.SavedTrip(ctx, "FAKEVIN0000000002", 200)

				Expect(err).NotTo(HaveOccurred())
				Expect(found).To(BeFalse())
			})

			It("keeps a trip number past what a 32-bit integer holds", func() {
				const bigNumber = 4_490_001_229
				Expect(state.SaveTrip(ctx, vin, bigNumber, fakeStoredTrip(bigNumber, now))).To(Succeed())

				saved, found, err := state.SavedTrip(ctx, vin, bigNumber)

				Expect(err).NotTo(HaveOccurred())
				Expect(found).To(BeTrue())
				Expect(saved.ID).To(Equal("4490001229"))
			})

			It("lists the newest saved trips first, as many as asked", func() {
				for _, number := range []int{198, 200, 197, 199} {
					Expect(state.SaveTrip(ctx, vin, number, fakeStoredTrip(number, now))).To(Succeed())
				}

				newest, err := state.SavedTripsBelow(ctx, vin, 0, 3)

				Expect(err).NotTo(HaveOccurred())
				Expect(tripIDs(newest)).To(Equal([]string{"200", "199", "198"}))
			})

			It("lists the saved trips below a number, for the next page", func() {
				for _, number := range []int{198, 200, 197, 199} {
					Expect(state.SaveTrip(ctx, vin, number, fakeStoredTrip(number, now))).To(Succeed())
				}

				older, err := state.SavedTripsBelow(ctx, vin, 199, 10)

				Expect(err).NotTo(HaveOccurred())
				Expect(tripIDs(older)).To(Equal([]string{"198", "197"}))
			})

			It("lists the saved trip numbers, highest first", func() {
				for _, number := range []int{198, 200, 197} {
					Expect(state.SaveTrip(ctx, vin, number, fakeStoredTrip(number, now))).To(Succeed())
				}
				Expect(state.SaveTrip(ctx, "FAKEVIN0000000002", 500, fakeStoredTrip(500, now))).To(Succeed())

				numbers, err := state.SavedTripNumbers(ctx, vin)

				Expect(err).NotTo(HaveOccurred())
				Expect(numbers).To(Equal([]int{200, 198, 197}))
			})

			It("lists nothing for a truck without saved trips", func() {
				newest, err := state.SavedTripsBelow(ctx, vin, 0, 10)

				Expect(err).NotTo(HaveOccurred())
				Expect(newest).To(BeEmpty())
			})
		})
	})
}

func tripIDs(trips []uconnect.Trip) []string {
	ids := []string{}
	for _, trip := range trips {
		ids = append(ids, trip.ID)
	}
	return ids
}

var _ = describeStore("Memory", func(context.Context) stateStore {
	return NewMemory()
})

var _ = describeStore("Postgres", func(ctx context.Context) stateStore {
	return openEmptyPostgres(ctx)
})

// openEmptyPostgres opens the test database with every table emptied.
func openEmptyPostgres(ctx context.Context) *Postgres {
	postgres, err := OpenPostgres(ctx, testDatabaseURL, testSealingKey)
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(postgres.Close)
	_, err = postgres.pool.Exec(ctx, `TRUNCATE devices, ram_session, trips, command_log,
		warmup_schedule, battery_readings, plates, trip_tags, fuel_readings, fill_ups,
		fuel_settings, service_items, passkeys, receipt_scans CASCADE`)
	Expect(err).NotTo(HaveOccurred())
	return postgres
}
