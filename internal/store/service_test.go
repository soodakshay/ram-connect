package store

import (
	"bytes"
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// serviceStore is what both stores do with service reminders, so the same
// specs run on each.
type serviceStore interface {
	AddDefaultServiceItems(ctx context.Context, vin string, defaults []ServiceItem) error
	AddServiceItem(ctx context.Context, vin string, item ServiceItem) (ServiceItem, error)
	ServiceItems(ctx context.Context, vin string) ([]ServiceItem, error)
	UpdateServiceItem(ctx context.Context, vin string, item ServiceItem) (ServiceItem, bool, error)
	AddServiceRecord(ctx context.Context, vin string, record ServiceRecord) (ServiceRecord, bool, error)
	ServiceRecords(ctx context.Context, vin string) ([]ServiceRecord, error)
	DeleteServiceRecord(ctx context.Context, vin string, recordID int64) (bool, error)
}

func kilometres(value float64) *float64 { return &value }
func months(value int) *int             { return &value }

func describeService(name string, open func(ctx context.Context) serviceStore) bool {
	return Describe(name+" service reminders", func() {
		const (
			firstVIN  = "FAKEVIN0000000001"
			secondVIN = "FAKEVIN0000000002"
		)
		var (
			service serviceStore
			ctx     context.Context
		)
		oil := ServiceItem{Kind: "oil", Name: "Oil and filter", IntervalKm: kilometres(8000), IntervalMonths: months(6), Enabled: true}
		brakes := ServiceItem{Kind: "brakes", Name: "Brake check", IntervalMonths: months(12), Enabled: true}
		day := func(year int, month time.Month, date int) time.Time {
			return time.Date(year, month, date, 0, 0, 0, 0, time.UTC)
		}

		BeforeEach(func() {
			ctx = context.Background()
			service = open(ctx)
		})

		itemsOf := func(vin string) []ServiceItem {
			items, err := service.ServiceItems(ctx, vin)
			Expect(err).NotTo(HaveOccurred())
			return items
		}
		recordsOf := func(vin string) []ServiceRecord {
			records, err := service.ServiceRecords(ctx, vin)
			Expect(err).NotTo(HaveOccurred())
			return records
		}
		withoutIDs := func(items []ServiceItem) []ServiceItem {
			for index := range items {
				items[index].ID = 0
			}
			return items
		}
		addOil := func() ServiceItem {
			Expect(service.AddDefaultServiceItems(ctx, firstVIN, []ServiceItem{oil})).To(Succeed())
			return itemsOf(firstVIN)[0]
		}

		It("has no items before any are added", func() {
			Expect(itemsOf(firstVIN)).To(BeEmpty())
			Expect(recordsOf(firstVIN)).To(BeEmpty())
		})

		It("adds the usual items in order, with IDs", func() {
			Expect(service.AddDefaultServiceItems(ctx, firstVIN, []ServiceItem{oil, brakes})).To(Succeed())

			items := itemsOf(firstVIN)
			Expect(items[0].ID).NotTo(BeZero())
			Expect(withoutIDs(items)).To(Equal([]ServiceItem{oil, brakes}))
		})

		It("adds each usual item only once, even when one was changed or turned off", func() {
			Expect(service.AddDefaultServiceItems(ctx, firstVIN, []ServiceItem{oil})).To(Succeed())
			changed := itemsOf(firstVIN)[0]
			changed.Name, changed.Enabled = "Oil", false
			_, found, err := service.UpdateServiceItem(ctx, firstVIN, changed)
			Expect(err).NotTo(HaveOccurred())
			Expect(found).To(BeTrue())

			Expect(service.AddDefaultServiceItems(ctx, firstVIN, []ServiceItem{oil, brakes})).To(Succeed())

			Expect(withoutIDs(itemsOf(firstVIN))).To(Equal([]ServiceItem{
				{Kind: "oil", Name: "Oil", IntervalKm: kilometres(8000), IntervalMonths: months(6)},
				brakes,
			}))
		})

		It("adds as many custom items as asked, even with the same name", func() {
			wipers := ServiceItem{Kind: "custom", Name: "Wiper blades", IntervalMonths: months(12), Enabled: true}
			first, err := service.AddServiceItem(ctx, firstVIN, wipers)
			Expect(err).NotTo(HaveOccurred())
			second, err := service.AddServiceItem(ctx, firstVIN, wipers)
			Expect(err).NotTo(HaveOccurred())

			Expect(first.ID).NotTo(Equal(second.ID))
			Expect(itemsOf(firstVIN)).To(Equal([]ServiceItem{first, second}))
		})

		It("changes an item's name, intervals and whether it's on, keeping its kind", func() {
			item := addOil()
			changed := ServiceItem{ID: item.ID, Kind: "custom", Name: "Synthetic oil", IntervalKm: kilometres(10000)}

			kept, found, err := service.UpdateServiceItem(ctx, firstVIN, changed)

			Expect(err).NotTo(HaveOccurred())
			Expect(found).To(BeTrue())
			expected := ServiceItem{ID: item.ID, Kind: "oil", Name: "Synthetic oil", IntervalKm: kilometres(10000)}
			Expect(kept).To(Equal(expected))
			Expect(itemsOf(firstVIN)).To(Equal([]ServiceItem{expected}))
		})

		It("changes nothing for an item the truck doesn't have", func() {
			item := addOil()

			_, otherID, err := service.UpdateServiceItem(ctx, firstVIN, ServiceItem{ID: item.ID + 1000, Name: "Pretend"})
			Expect(err).NotTo(HaveOccurred())
			_, otherTruck, err := service.UpdateServiceItem(ctx, secondVIN, ServiceItem{ID: item.ID, Name: "Pretend"})
			Expect(err).NotTo(HaveOccurred())

			Expect(otherID).To(BeFalse())
			Expect(otherTruck).To(BeFalse())
			Expect(itemsOf(firstVIN)).To(Equal([]ServiceItem{item}))
		})

		It("gives back each time an item was done, oldest first, with its note", func() {
			item := addOil()
			later, found, err := service.AddServiceRecord(ctx, firstVIN, ServiceRecord{
				ItemID: item.ID, Date: day(2026, 12, 1), Odometer: kilometres(9100), Note: "Fake Lube Shop",
			})
			Expect(err).NotTo(HaveOccurred())
			Expect(found).To(BeTrue())
			earlier, _, err := service.AddServiceRecord(ctx, firstVIN, ServiceRecord{ItemID: item.ID, Date: day(2026, 6, 2)})
			Expect(err).NotTo(HaveOccurred())

			Expect(later.ID).NotTo(BeZero())
			Expect(recordsOf(firstVIN)).To(Equal([]ServiceRecord{
				{ID: earlier.ID, ItemID: item.ID, Date: day(2026, 6, 2)},
				{ID: later.ID, ItemID: item.ID, Date: day(2026, 12, 1), Odometer: kilometres(9100), Note: "Fake Lube Shop"},
			}))
		})

		It("keeps no record for an item the truck doesn't have", func() {
			item := addOil()

			_, found, err := service.AddServiceRecord(ctx, secondVIN, ServiceRecord{ItemID: item.ID, Date: day(2026, 12, 1)})

			Expect(err).NotTo(HaveOccurred())
			Expect(found).To(BeFalse())
			Expect(recordsOf(firstVIN)).To(BeEmpty())
			Expect(recordsOf(secondVIN)).To(BeEmpty())
		})

		It("forgets a record kept by mistake, and only the truck's own", func() {
			item := addOil()
			record, _, err := service.AddServiceRecord(ctx, firstVIN, ServiceRecord{ItemID: item.ID, Date: day(2026, 12, 1)})
			Expect(err).NotTo(HaveOccurred())

			Expect(service.DeleteServiceRecord(ctx, secondVIN, record.ID)).To(BeFalse())
			Expect(recordsOf(firstVIN)).To(HaveLen(1))
			Expect(service.DeleteServiceRecord(ctx, firstVIN, record.ID)).To(BeTrue())
			Expect(recordsOf(firstVIN)).To(BeEmpty())
			Expect(service.DeleteServiceRecord(ctx, firstVIN, record.ID)).To(BeFalse())
		})

		It("keeps each truck's items apart", func() {
			addOil()

			Expect(itemsOf(secondVIN)).To(BeEmpty())
		})

		It("doesn't let a change to the items read reach back into the store", func() {
			addOil()
			items := itemsOf(firstVIN)
			items[0].Name = "Changed"

			Expect(itemsOf(firstVIN)[0].Name).To(Equal("Oil and filter"))
		})
	})
}

var _ = describeService("Memory", func(context.Context) serviceStore {
	return NewMemory()
})

var _ = describeService("Postgres", func(ctx context.Context) serviceStore {
	postgres := openEmptyPostgres(ctx)
	_, err := postgres.pool.Exec(ctx, `TRUNCATE service_items CASCADE`)
	Expect(err).NotTo(HaveOccurred())
	return postgres
})

var _ = Describe("Postgres service notes", func() {
	const vin = "FAKEVIN0000000001"
	var (
		postgres *Postgres
		ctx      context.Context
		itemID   int64
	)

	BeforeEach(func() {
		ctx = context.Background()
		postgres = openEmptyPostgres(ctx)
		_, err := postgres.pool.Exec(ctx, `TRUNCATE service_items CASCADE`)
		Expect(err).NotTo(HaveOccurred())
		item, err := postgres.AddServiceItem(ctx, vin, ServiceItem{Kind: "custom", Name: "Wipers", Enabled: true})
		Expect(err).NotTo(HaveOccurred())
		itemID = item.ID
		_, _, err = postgres.AddServiceRecord(ctx, vin, ServiceRecord{
			ItemID: itemID, Date: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Note: "Fake Garage on Pretend Rd",
		})
		Expect(err).NotTo(HaveOccurred())
	})

	It("are sealed in the database, since a note can name a shop or a place", func() {
		var sealed []byte
		Expect(postgres.pool.QueryRow(ctx, `SELECT sealed_note FROM service_records`).Scan(&sealed)).To(Succeed())

		Expect(sealed).NotTo(BeEmpty())
		Expect(bytes.Contains(sealed, []byte("Pretend Rd"))).To(BeFalse())
	})

	It("aren't sealed at all when there's no note", func() {
		_, _, err := postgres.AddServiceRecord(ctx, vin, ServiceRecord{ItemID: itemID, Date: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)})
		Expect(err).NotTo(HaveOccurred())
		var sealed []byte
		Expect(postgres.pool.QueryRow(ctx, `SELECT sealed_note FROM service_records WHERE done_on = '2026-12-02'`).Scan(&sealed)).To(Succeed())

		Expect(sealed).To(BeNil())
	})

	It("are dropped under another key, keeping the record", func() {
		otherKey, err := OpenPostgres(ctx, testDatabaseURL, []byte("another-fake-key-of-32-bytes-ok!"))
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(otherKey.Close)

		records, err := otherKey.ServiceRecords(ctx, vin)
		Expect(err).NotTo(HaveOccurred())
		Expect(records).To(HaveLen(1))
		Expect(records[0].Note).To(BeEmpty())
	})

	It("won't open as a trip tag's note, since each kind is sealed for its own purpose", func() {
		_, err := postgres.pool.Exec(ctx, `INSERT INTO trip_tags (vin, number, purpose, sealed_note)
			SELECT $1, 300, 'work', sealed_note FROM service_records`, vin)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _, _ = postgres.pool.Exec(ctx, `TRUNCATE trip_tags`) })

		Expect(postgres.TripTags(ctx, vin)).To(Equal(map[int]TripTag{300: {Purpose: "work"}}))
	})

	It("go with their item when it's gone", func() {
		_, err := postgres.pool.Exec(ctx, `DELETE FROM service_items`)
		Expect(err).NotTo(HaveOccurred())

		Expect(postgres.ServiceRecords(ctx, vin)).To(BeEmpty())
	})

	It("won't keep a kind it doesn't know", func() {
		_, err := postgres.pool.Exec(ctx, `INSERT INTO service_items (vin, kind, name) VALUES ($1, 'spark_plugs', 'Plugs')`, vin)

		Expect(err).To(MatchError(ContainSubstring("service_items_kind_check")))
	})
})

var _ = Describe("Postgres service reminders when the database has gone away", func() {
	It("says what it was doing", func() {
		ctx := context.Background()
		postgres := openEmptyPostgres(ctx)
		postgres.Close()
		const vin = "FAKEVIN0000000001"
		item := ServiceItem{Kind: "oil", Name: "Oil", Enabled: true}

		defaultsErr := postgres.AddDefaultServiceItems(ctx, vin, []ServiceItem{item})
		_, addErr := postgres.AddServiceItem(ctx, vin, item)
		_, readErr := postgres.ServiceItems(ctx, vin)
		_, _, updateErr := postgres.UpdateServiceItem(ctx, vin, item)
		_, _, recordErr := postgres.AddServiceRecord(ctx, vin, ServiceRecord{ItemID: 1})
		_, recordsErr := postgres.ServiceRecords(ctx, vin)
		_, deleteErr := postgres.DeleteServiceRecord(ctx, vin, 1)

		Expect(defaultsErr).To(MatchError(ContainSubstring("adding the usual service items")))
		Expect(addErr).To(MatchError(ContainSubstring("adding a service item")))
		Expect(readErr).To(MatchError(ContainSubstring("reading the service items")))
		Expect(updateErr).To(MatchError(ContainSubstring("changing a service item")))
		Expect(recordErr).To(MatchError(ContainSubstring("keeping a service")))
		Expect(recordsErr).To(MatchError(ContainSubstring("reading the services")))
		Expect(deleteErr).To(MatchError(ContainSubstring("forgetting a service")))
		Expect(readErr).To(MatchError(ErrUnavailable))
	})
})
