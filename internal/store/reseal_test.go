package store

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Values sealed before the rename to ram-connect", func() {
	const vin = "FAKEVIN0000000001"
	var (
		ctx      context.Context
		postgres *Postgres
		itemID   int64
	)

	// sealUnderOldPurposes puts every sealed value back the way the app
	// sealed it while it was called ram-remote.
	sealUnderOldPurposes := func() {
		for _, column := range renamedPurposes {
			rows, err := postgres.pool.Query(ctx, `SELECT ctid::text, `+column.column+` FROM `+column.table+` WHERE `+column.column+` IS NOT NULL`)
			Expect(err).NotTo(HaveOccurred())
			var found []sealedRow
			for rows.Next() {
				var row sealedRow
				Expect(rows.Scan(&row.RowID, &row.Sealed)).To(Succeed())
				found = append(found, row)
			}
			Expect(found).NotTo(BeEmpty(), column.table)
			for _, row := range found {
				plain, err := postgres.sealer.open(column.purpose, row.Sealed)
				Expect(err).NotTo(HaveOccurred())
				_, err = postgres.pool.Exec(ctx, `UPDATE `+column.table+` SET `+column.column+` = $1 WHERE ctid = $2::tid`,
					postgres.sealer.seal(column.oldPurpose, plain), row.RowID)
				Expect(err).NotTo(HaveOccurred())
			}
		}
	}

	BeforeEach(func() {
		ctx = context.Background()
		postgres = openEmptyPostgres(ctx)
		Expect(postgres.SaveSession(ctx, fakeSavedSession())).To(Succeed())
		Expect(postgres.SaveTrip(ctx, vin, 229, fakeStoredTrip(229, time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)))).To(Succeed())
		Expect(postgres.SaveTripTag(ctx, vin, 229, TripTag{Purpose: "work", Note: "Fake client visit"})).To(Succeed())
		item, err := postgres.AddServiceItem(ctx, vin, ServiceItem{Kind: "custom", Name: "Wipers", Enabled: true})
		Expect(err).NotTo(HaveOccurred())
		itemID = item.ID
		_, _, err = postgres.AddServiceRecord(ctx, vin, ServiceRecord{
			ItemID: itemID, Date: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Note: "Fake Garage on Pretend Rd",
		})
		Expect(err).NotTo(HaveOccurred())
		sealUnderOldPurposes()
	})

	It("open again once the database is opened, resealed under the new purposes", func() {
		reopened, err := OpenPostgres(ctx, testDatabaseURL, testSealingKey)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(reopened.Close)

		session, err := reopened.LoadSession(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(session.LoginToken).To(Equal("fake-login-token"))
		trip, found, err := reopened.SavedTrip(ctx, vin, 229)
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeTrue())
		Expect(trip.ID).To(Equal(uconnectID(229)))
		tags, err := reopened.TripTags(ctx, vin)
		Expect(err).NotTo(HaveOccurred())
		Expect(tags[229].Note).To(Equal("Fake client visit"))
		records, err := reopened.ServiceRecords(ctx, vin)
		Expect(err).NotTo(HaveOccurred())
		Expect(records).To(HaveLen(1))
		Expect(records[0].Note).To(Equal("Fake Garage on Pretend Rd"))
	})

	It("leaves alone values that are already resealed or sealed with another key", func() {
		Expect(postgres.resealRenamedPurposes(ctx)).To(Succeed())
		var resealed []byte
		Expect(postgres.pool.QueryRow(ctx, `SELECT sealed FROM trips`).Scan(&resealed)).To(Succeed())
		otherKey, err := newSealer([]byte("another-fake-key-of-32-bytes-ok!"))
		Expect(err).NotTo(HaveOccurred())
		_, err = postgres.pool.Exec(ctx, `UPDATE ram_session SET sealed = $1`, otherKey.seal([]byte("ram-remote session v1"), []byte("{}")))
		Expect(err).NotTo(HaveOccurred())

		Expect(postgres.resealRenamedPurposes(ctx)).To(Succeed())

		var again []byte
		Expect(postgres.pool.QueryRow(ctx, `SELECT sealed FROM trips`).Scan(&again)).To(Succeed())
		Expect(again).To(Equal(resealed))
		_, err = postgres.LoadSession(ctx)
		Expect(err).To(HaveOccurred())
	})

	It("says the database is unavailable when it can't read them", func() {
		reopened, err := OpenPostgres(ctx, testDatabaseURL, testSealingKey)
		Expect(err).NotTo(HaveOccurred())
		reopened.Close()

		Expect(reopened.resealRenamedPurposes(ctx)).To(MatchError(ErrUnavailable))
	})

	It("won't open the database when a value can't be resealed", func() {
		_, err := postgres.pool.Exec(ctx, `CREATE FUNCTION refuse_trip_updates() RETURNS trigger LANGUAGE plpgsql AS
			$$ BEGIN RAISE EXCEPTION 'fake refusal'; END $$;
			CREATE TRIGGER refuse_trip_updates BEFORE UPDATE ON trips FOR EACH ROW EXECUTE FUNCTION refuse_trip_updates()`)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() {
			_, err := postgres.pool.Exec(context.Background(), `DROP TRIGGER refuse_trip_updates ON trips; DROP FUNCTION refuse_trip_updates()`)
			Expect(err).NotTo(HaveOccurred())
		})

		_, err = OpenPostgres(ctx, testDatabaseURL, testSealingKey)

		Expect(err).To(MatchError(ErrUnavailable))
		Expect(err).To(MatchError(ContainSubstring("resealing a value from before the rename")))
	})
})
