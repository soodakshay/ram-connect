package store

import (
	"bytes"
	"context"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/uconnect"
)

func uconnectID(number int) string {
	return strconv.Itoa(number)
}

var _ = Describe("Postgres", func() {
	var ctx context.Context

	BeforeEach(func() {
		ctx = context.Background()
	})

	Describe("opening", func() {
		It("can open the same database again, running each migration once", func() {
			openEmptyPostgres(ctx)
			postgres := openEmptyPostgres(ctx)

			var versions []int
			rows, err := postgres.pool.Query(ctx, `SELECT version FROM schema_migrations ORDER BY version`)
			Expect(err).NotTo(HaveOccurred())
			for rows.Next() {
				var version int
				Expect(rows.Scan(&version)).To(Succeed())
				versions = append(versions, version)
			}
			var embeddedVersions []int
			for _, embedded := range embeddedMigrations() {
				embeddedVersions = append(embeddedVersions, embedded.version)
			}
			Expect(versions).To(Equal(embeddedVersions))
		})

		It("refuses a sealing key that isn't 32 bytes", func() {
			_, err := OpenPostgres(ctx, testDatabaseURL, []byte("too short"))

			Expect(err).To(MatchError(ErrBadSealingKey))
		})

		It("says so when the URL isn't one, without repeating it", func() {
			_, err := OpenPostgres(ctx, "postgres://ram_remote:fake-secret-password@127.0.0.1:not-a-port/x", testSealingKey)

			Expect(err).To(MatchError(ContainSubstring("reading the database URL")))
			Expect(err.Error()).NotTo(ContainSubstring("fake-secret-password"))
		})

		It("says so when the database can't be reached", func() {
			url := "postgres://ram_remote:fake-test-password@127.0.0.1:" + strconv.Itoa(int(freePort())) + "/x?sslmode=disable"

			_, err := OpenPostgres(ctx, url, testSealingKey)

			Expect(err).To(MatchError(ContainSubstring("reaching the database")))
		})
	})

	Describe("migrating", func() {
		var pool *pgxpool.Pool

		// Each spec gets its own empty schema, so it can break things.
		BeforeEach(func() {
			schema := "migration_test_" + strconv.FormatInt(time.Now().UnixNano(), 10)
			config, err := pgxpool.ParseConfig(testDatabaseURL)
			Expect(err).NotTo(HaveOccurred())
			setup, err := pgxpool.NewWithConfig(ctx, config)
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(setup.Close)
			_, err = setup.Exec(ctx, `CREATE SCHEMA `+schema)
			Expect(err).NotTo(HaveOccurred())

			config.ConnConfig.RuntimeParams["search_path"] = schema
			pool, err = pgxpool.NewWithConfig(ctx, config)
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(pool.Close)
		})

		It("leaves nothing behind when a migration fails", func() {
			err := migrate(ctx, pool, []migration{{version: 1, sql: `CREATE TABLE half_done (id int); SELECT broken(`}})

			Expect(err).To(MatchError(ContainSubstring("updating the tables to version 1")))
			var tables int
			Expect(pool.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE tablename = 'half_done'`).Scan(&tables)).To(Succeed())
			Expect(tables).To(BeZero())
		})

		It("fails when the migration can't be recorded", func() {
			err := migrate(ctx, pool, []migration{{version: 1, sql: `DROP TABLE schema_migrations`}})

			Expect(err).To(MatchError(ContainSubstring("updating the tables to version 1")))
		})

		It("fails when there's no record of migrations to check", func() {
			err := applyMigration(ctx, pool, migration{version: 1, sql: `SELECT 1`})

			Expect(err).To(MatchError(ContainSubstring("schema_migrations")))
		})

		It("drops trips saved before trips were sealed, since they have no places", func() {
			migrations := embeddedMigrations()
			Expect(migrate(ctx, pool, migrations[:1])).To(Succeed())
			_, err := pool.Exec(ctx, `INSERT INTO trips (vin, number, trip) VALUES ('FAKEVIN0000000001', 1, '{"id": "1"}')`)
			Expect(err).NotTo(HaveOccurred())

			Expect(migrate(ctx, pool, migrations)).To(Succeed())

			var trips int
			Expect(pool.QueryRow(ctx, `SELECT count(*) FROM trips`).Scan(&trips)).To(Succeed())
			Expect(trips).To(BeZero())
			_, err = pool.Exec(ctx, `INSERT INTO trips (vin, number, sealed) VALUES ('FAKEVIN0000000001', 1, '\x00')`)
			Expect(err).NotTo(HaveOccurred())
		})

		It("fails when it can't start a transaction", func() {
			pool.Close()

			err := applyMigration(ctx, pool, migration{version: 1, sql: `SELECT 1`})

			Expect(err).To(HaveOccurred())
		})
	})

	Describe("the saved session", func() {
		var postgres *Postgres

		BeforeEach(func() {
			postgres = openEmptyPostgres(ctx)
			Expect(postgres.SaveSession(ctx, fakeSavedSession())).To(Succeed())
		})

		It("is sealed in the database, so the token, cookies and PIN aren't readable there", func() {
			var sealed []byte
			Expect(postgres.pool.QueryRow(ctx, `SELECT sealed FROM ram_session`).Scan(&sealed)).To(Succeed())

			Expect(sealed).NotTo(BeEmpty())
			for _, secret := range []string{"fake-login-token", "fake-gmid", `"pin":"1234"`, "fake-uid"} {
				Expect(bytes.Contains(sealed, []byte(secret))).To(BeFalse(), secret)
			}
		})

		It("doesn't open with another key", func() {
			otherKey, err := OpenPostgres(ctx, testDatabaseURL, []byte("another-fake-key-of-32-bytes-ok!"))
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(otherKey.Close)

			_, err = otherKey.LoadSession(ctx)

			Expect(err).To(MatchError(ContainSubstring("opening the saved session")))
		})

		DescribeTable("doesn't open once it's been changed",
			func(change string) {
				_, err := postgres.pool.Exec(ctx, `UPDATE ram_session SET sealed = `+change)
				Expect(err).NotTo(HaveOccurred())

				_, err = postgres.LoadSession(ctx)

				Expect(err).To(MatchError(ContainSubstring("opening the saved session")))
			},
			Entry("a flipped byte", `set_byte(sealed, 20, get_byte(sealed, 20) # 1)`),
			Entry("cut short", `'\x0102'::bytea`),
		)

		It("fails when what was sealed isn't a session", func() {
			_, err := postgres.pool.Exec(ctx, `UPDATE ram_session SET sealed = $1`, postgres.sealer.seal(sessionPurpose, []byte("not json")))
			Expect(err).NotTo(HaveOccurred())

			_, err = postgres.LoadSession(ctx)

			Expect(err).To(MatchError(ContainSubstring("reading the saved session")))
		})
	})

	Describe("saved trips", func() {
		const vin = "FAKEVIN0000000001"
		var postgres *Postgres

		BeforeEach(func() {
			postgres = openEmptyPostgres(ctx)
			Expect(postgres.SaveTrip(ctx, vin, 200, fakeStoredTrip(200, time.Now()))).To(Succeed())
			Expect(postgres.SaveTrip(ctx, vin, 199, fakeStoredTrip(199, time.Now()))).To(Succeed())
		})

		It("are sealed in the database, so where the truck went isn't readable there", func() {
			var sealed []byte
			Expect(postgres.pool.QueryRow(ctx, `SELECT sealed FROM trips WHERE number = 200`).Scan(&sealed)).To(Succeed())

			Expect(sealed).NotTo(BeEmpty())
			for _, place := range []string{"Fake Place", "12 Fake St", "Pretend Ave", "10.123456", "-20.654321"} {
				Expect(bytes.Contains(sealed, []byte(place))).To(BeFalse(), place)
			}
		})

		It("count as not saved under another key, so they're read from Ram again", func() {
			otherKey, err := OpenPostgres(ctx, testDatabaseURL, []byte("another-fake-key-of-32-bytes-ok!"))
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(otherKey.Close)

			_, found, err := otherKey.SavedTrip(ctx, vin, 200)
			Expect(err).NotTo(HaveOccurred())
			Expect(found).To(BeFalse())

			newest, err := otherKey.SavedTripsBelow(ctx, vin, 0, 10)
			Expect(err).NotTo(HaveOccurred())
			Expect(newest).To(BeEmpty())
		})

		DescribeTable("count as not saved once changed, and drop out of the newest list",
			func(change func() []byte) {
				_, err := postgres.pool.Exec(ctx, `UPDATE trips SET sealed = $1 WHERE number = 200`, change())
				Expect(err).NotTo(HaveOccurred())

				_, found, err := postgres.SavedTrip(ctx, vin, 200)
				Expect(err).NotTo(HaveOccurred())
				Expect(found).To(BeFalse())

				newest, err := postgres.SavedTripsBelow(ctx, vin, 0, 10)
				Expect(err).NotTo(HaveOccurred())
				Expect(tripIDs(newest)).To(Equal([]string{"199"}))
			},
			Entry("a flipped byte", func() []byte {
				var sealed []byte
				Expect(postgres.pool.QueryRow(ctx, `SELECT sealed FROM trips WHERE number = 200`).Scan(&sealed)).To(Succeed())
				sealed[20] ^= 1
				return sealed
			}),
			Entry("cut short", func() []byte { return []byte{1, 2} }),
			Entry("sealed as a session", func() []byte {
				return postgres.sealer.seal(sessionPurpose, []byte(`{"id": "200"}`))
			}),
			Entry("sealed, but not a trip", func() []byte {
				return postgres.sealer.seal(tripPurpose, []byte("not json"))
			}),
		)

		It("fails to list them when the database gives up part way", func() {
			_, err := postgres.SavedTripsBelow(ctx, vin, 0, -1)

			Expect(err).To(MatchError(ContainSubstring("reading the saved trips")))
			Expect(err).To(MatchError(ErrUnavailable))
		})
	})

	It("never opens a sealed session as a trip, or a trip as a session", func() {
		postgres := openEmptyPostgres(ctx)
		sealedTrip := postgres.sealer.seal(tripPurpose, []byte(`{"uid": "fake-uid"}`))

		_, err := postgres.sealer.open(sessionPurpose, sealedTrip)

		Expect(err).To(MatchError(errNotSealedWithThisKey))
	})

	Describe("when the database has gone away", func() {
		var postgres *Postgres

		BeforeEach(func() {
			postgres = openEmptyPostgres(ctx)
			postgres.Close()
		})

		It("says what it was doing", func() {
			hash := []byte("fake-hash")
			_, _, savedErr := postgres.SavedTrip(ctx, "FAKEVIN0000000001", 1)
			_, newestErr := postgres.SavedTripsBelow(ctx, "FAKEVIN0000000001", 0, 1)
			_, numbersErr := postgres.SavedTripNumbers(ctx, "FAKEVIN0000000001")
			Expect(numbersErr).To(MatchError(ContainSubstring("reading the saved trip numbers")))
			_, hasErr := postgres.HasDevice(ctx, hash, time.Now())
			_, loadErr := postgres.LoadSession(ctx)

			Expect(postgres.AddDevice(ctx, hash, time.Now())).To(MatchError(ContainSubstring("saving a device")))
			Expect(hasErr).To(MatchError(ContainSubstring("looking up a device")))
			Expect(postgres.ForgetDevices(ctx)).To(MatchError(ContainSubstring("forgetting the devices")))
			Expect(postgres.SaveSession(ctx, uconnect.SavedSession{})).To(MatchError(ContainSubstring("saving the session")))
			Expect(loadErr).To(MatchError(ContainSubstring("loading the session")))
			Expect(postgres.DeleteSession(ctx)).To(MatchError(ContainSubstring("deleting the session")))
			Expect(postgres.SaveTrip(ctx, "FAKEVIN0000000001", 1, uconnect.Trip{})).To(MatchError(ContainSubstring("saving a trip")))
			Expect(savedErr).To(MatchError(ContainSubstring("reading a saved trip")))
			Expect(newestErr).To(MatchError(ContainSubstring("reading the saved trips")))
			for _, err := range []error{hasErr, loadErr, savedErr, newestErr, postgres.ForgetDevices(ctx)} {
				Expect(err).To(MatchError(ErrUnavailable))
			}
		})
	})

	It("doesn't blame the database for a request the browser gave up on", func() {
		postgres := openEmptyPostgres(ctx)
		givenUp, cancel := context.WithCancel(ctx)
		cancel()

		_, _, err := postgres.SavedTrip(givenUp, "FAKEVIN0000000001", 1)

		Expect(err).To(MatchError(context.Canceled))
		Expect(err).NotTo(MatchError(ErrUnavailable))
		Expect(err).To(MatchError(ContainSubstring("reading a saved trip")))
	})
})
