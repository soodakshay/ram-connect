package truck_test

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/store"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

// failingServiceStore is the memory store, failing whichever call it's
// told to.
type failingServiceStore struct {
	*store.Memory
	defaultsError error
	addError      error
	itemsError    error
	updateError   error
	recordError   error
	recordsError  error
	deleteError   error
}

func (f *failingServiceStore) AddDefaultServiceItems(ctx context.Context, vin string, defaults []store.ServiceItem) error {
	if f.defaultsError != nil {
		return f.defaultsError
	}
	return f.Memory.AddDefaultServiceItems(ctx, vin, defaults)
}

func (f *failingServiceStore) AddServiceItem(ctx context.Context, vin string, item store.ServiceItem) (store.ServiceItem, error) {
	if f.addError != nil {
		return store.ServiceItem{}, f.addError
	}
	return f.Memory.AddServiceItem(ctx, vin, item)
}

func (f *failingServiceStore) ServiceItems(ctx context.Context, vin string) ([]store.ServiceItem, error) {
	if f.itemsError != nil {
		return nil, f.itemsError
	}
	return f.Memory.ServiceItems(ctx, vin)
}

func (f *failingServiceStore) UpdateServiceItem(ctx context.Context, vin string, item store.ServiceItem) (store.ServiceItem, bool, error) {
	if f.updateError != nil {
		return store.ServiceItem{}, false, f.updateError
	}
	return f.Memory.UpdateServiceItem(ctx, vin, item)
}

func (f *failingServiceStore) AddServiceRecord(ctx context.Context, vin string, record store.ServiceRecord) (store.ServiceRecord, bool, error) {
	if f.recordError != nil {
		return store.ServiceRecord{}, false, f.recordError
	}
	return f.Memory.AddServiceRecord(ctx, vin, record)
}

func (f *failingServiceStore) ServiceRecords(ctx context.Context, vin string) ([]store.ServiceRecord, error) {
	if f.recordsError != nil {
		return nil, f.recordsError
	}
	return f.Memory.ServiceRecords(ctx, vin)
}

func (f *failingServiceStore) DeleteServiceRecord(ctx context.Context, vin string, recordID int64) (bool, error) {
	if f.deleteError != nil {
		return false, f.deleteError
	}
	return f.Memory.DeleteServiceRecord(ctx, vin, recordID)
}

func wholeMonths(value int) *int { return &value }

var errServiceTrouble = errors.New("the database is unavailable")

var _ = Describe("Service reminders", func() {
	const vin = "FAKEVIN0000000001"
	var (
		keeper   *fakeKeeper
		ramAPI   *fakeRamAPI
		fuel     *failingFuelStore
		service  *failingServiceStore
		ramTruck *truck.Truck
		ctx      context.Context
		eastern  *time.Location
		now      time.Time
	)

	BeforeEach(func() {
		keeper = &fakeKeeper{access: uconnect.Access{UID: "fake-uid", PIN: "1234"}}
		ramAPI = &fakeRamAPI{vehicles: []uconnect.Vehicle{{VIN: vin}}}
		fuel = &failingFuelStore{Memory: store.NewMemory()}
		service = &failingServiceStore{Memory: store.NewMemory()}
		eastern = time.FixedZone("Fake Eastern", -5*60*60)
		// Late evening on Dec 9 in the app's zone is already Dec 10 in UTC.
		now = time.Date(2026, 12, 9, 22, 0, 0, 0, eastern)
		ramTruck = truck.New(keeper, ramAPI, &failingStatsStore{Memory: store.NewMemory()}, &fakeMapMaker{})
		ramTruck.WatchFuel(fuel, fuelClock{now: now}, slog.New(slog.DiscardHandler))
		ramTruck.KeepService(service, fuelClock{now: now})
		ctx = context.Background()
	})

	day := func(month time.Month, date int) time.Time { return time.Date(2026, month, date, 0, 0, 0, 0, time.UTC) }
	saveOdometer := func(reportedAt time.Time, odometer float64) {
		Expect(fuel.Memory.SaveFuelReading(ctx, vin, store.FuelReading{ReportedAt: reportedAt, Odometer: &odometer, Percent: amount(50)})).To(Succeed())
	}
	report := func() truck.ServiceReport {
		serviceReport, err := ramTruck.Service(ctx, now)
		Expect(err).NotTo(HaveOccurred())
		return serviceReport
	}
	itemOf := func(kind string) truck.ServiceStatus {
		for _, item := range report().Items {
			if item.Kind == kind {
				return item
			}
		}
		Fail("no " + kind + " item")
		return truck.ServiceStatus{}
	}
	idOf := func(kind string) int64 { return itemOf(kind).ID }
	record := func(kind string, date time.Time, odometer *float64) {
		_, found, err := service.Memory.AddServiceRecord(ctx, vin, store.ServiceRecord{ItemID: idOf(kind), Date: date, Odometer: odometer})
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeTrue())
	}
	setItem := func(kind string, intervalKm *float64, intervalMonths *int) {
		item := itemOf(kind)
		_, err := ramTruck.SetServiceItem(ctx, item.ID, truck.ServiceChange{
			Name: item.Name, IntervalKm: intervalKm, IntervalMonths: intervalMonths, Enabled: true,
		})
		Expect(err).NotTo(HaveOccurred())
	}

	Describe("the report", func() {
		It("starts with the usual items, each never done", func() {
			serviceReport := report()

			Expect(serviceReport.Today).To(Equal("2026-12-09"))
			Expect(serviceReport.Odometer).To(BeNil())
			Expect(serviceReport.KmPerDay).To(BeNil())
			var kinds []string
			for _, item := range serviceReport.Items {
				kinds = append(kinds, item.Kind)
				Expect(item.State).To(Equal(truck.ServiceNever))
				Expect(item.History).To(BeEmpty())
				Expect(item.History).NotTo(BeNil())
			}
			Expect(kinds).To(Equal([]string{"oil", "tire_rotation", "engine_air_filter", "cabin_air_filter", "brakes"}))
			Expect(itemOf("oil").Name).To(Equal("Oil and filter"))
			Expect(*itemOf("oil").IntervalKm).To(Equal(8000.0))
			Expect(*itemOf("oil").IntervalMonths).To(Equal(6))
		})

		It("adds the usual items only once", func() {
			report()
			report()

			Expect(report().Items).To(HaveLen(5))
		})

		It("puts the usual items back beside custom ones added first", func() {
			_, err := ramTruck.AddServiceItem(ctx, truck.ServiceChange{Name: "Wipers", IntervalMonths: wholeMonths(12)})
			Expect(err).NotTo(HaveOccurred())

			Expect(report().Items).To(HaveLen(6))
		})

		It("takes the odometer from the newest fuel reading that has one", func() {
			saveOdometer(now.Add(-48*time.Hour), 9000)
			saveOdometer(now.Add(-time.Hour), 9100)
			Expect(fuel.Memory.SaveFuelReading(ctx, vin, store.FuelReading{ReportedAt: now.Add(-time.Minute), Percent: amount(40)})).To(Succeed())

			serviceReport := report()

			Expect(*serviceReport.Odometer).To(Equal(9100.0))
			Expect(serviceReport.OdometerAt.Equal(now.Add(-time.Hour))).To(BeTrue())
		})

		It("works out the km a day once the readings span a week", func() {
			saveOdometer(now.Add(-6*24*time.Hour), 9000)
			saveOdometer(now, 9300)
			Expect(report().KmPerDay).To(BeNil())

			saveOdometer(now.Add(-10*24*time.Hour), 8800)
			Expect(*report().KmPerDay).To(BeNumerically("~", 50, 0.001))
		})

		It("leaves out readings older than 90 days from the pace", func() {
			saveOdometer(now.Add(-200*24*time.Hour), 1000)
			saveOdometer(now.Add(-10*24*time.Hour), 8800)
			saveOdometer(now, 9300)

			Expect(*report().KmPerDay).To(BeNumerically("~", 50, 0.001))
		})

		It("never has a pace below nothing, even if the odometer went back", func() {
			saveOdometer(now.Add(-10*24*time.Hour), 9300)
			saveOdometer(now, 9000)

			Expect(*report().KmPerDay).To(BeZero())
		})

		It("has no odometer without fuel readings at all", func() {
			bare := truck.New(keeper, ramAPI, &failingStatsStore{Memory: store.NewMemory()}, &fakeMapMaker{})
			bare.KeepService(service, fuelClock{now: now})

			serviceReport, err := bare.Service(ctx, now)

			Expect(err).NotTo(HaveOccurred())
			Expect(serviceReport.Odometer).To(BeNil())
		})

		It("lists an item's services newest first, with the last one", func() {
			record("oil", day(6, 1), floatPointer(2000))
			record("oil", day(12, 1), floatPointer(9000))

			oil := itemOf("oil")

			Expect(oil.History).To(HaveLen(2))
			Expect(oil.History[0].Date).To(Equal("2026-12-01"))
			Expect(oil.History[1].Date).To(Equal("2026-06-01"))
			Expect(*oil.LastDone).To(Equal(oil.History[0]))
		})

		It("says an item that's turned off is off, keeping its history", func() {
			record("brakes", day(12, 1), nil)
			item := itemOf("brakes")
			_, err := ramTruck.SetServiceItem(ctx, item.ID, truck.ServiceChange{Name: item.Name, Enabled: false})
			Expect(err).NotTo(HaveOccurred())

			brakes := itemOf("brakes")
			Expect(brakes.State).To(Equal(truck.ServiceOff))
			Expect(brakes.History).To(HaveLen(1))
			Expect(brakes.LastDone).To(BeNil())
		})
	})

	Describe("the km side", func() {
		BeforeEach(func() {
			setItem("oil", floatPointer(8000), nil)
		})

		It("counts the km left from the last service's odometer", func() {
			saveOdometer(now, 10000)
			record("oil", day(11, 1), floatPointer(9000))

			oil := itemOf("oil")

			Expect(oil.State).To(Equal(truck.ServiceOK))
			Expect(*oil.DueOdometer).To(Equal(17000.0))
			Expect(*oil.KmLeft).To(Equal(7000.0))
			Expect(*oil.Progress).To(BeNumerically("~", 0.125, 0.0001))
			Expect(oil.EstimatedDate).To(BeEmpty())
		})

		It("estimates the date from the pace", func() {
			saveOdometer(now.Add(-10*24*time.Hour), 9500)
			saveOdometer(now, 10000)
			record("oil", day(11, 1), floatPointer(9000))

			Expect(itemOf("oil").EstimatedDate).To(Equal("2027-04-28"))
		})

		It("is due soon within 10% of the interval", func() {
			saveOdometer(now, 16300)
			record("oil", day(11, 1), floatPointer(9000))

			Expect(itemOf("oil").State).To(Equal(truck.ServiceSoon))
		})

		It("is due soon within 500 km even when 10% is less", func() {
			setItem("oil", floatPointer(3000), nil)
			saveOdometer(now, 11600)
			record("oil", day(11, 1), floatPointer(9000))

			Expect(itemOf("oil").State).To(Equal(truck.ServiceSoon))
		})

		It("is due from the mark to the same window past it", func() {
			record("oil", day(11, 1), floatPointer(9000))
			saveOdometer(now.Add(-time.Hour), 17000)
			Expect(itemOf("oil").State).To(Equal(truck.ServiceDue))

			saveOdometer(now, 17800)
			Expect(itemOf("oil").State).To(Equal(truck.ServiceDue))
		})

		It("is overdue past the window", func() {
			saveOdometer(now, 17801)
			record("oil", day(11, 1), floatPointer(9000))

			oil := itemOf("oil")
			Expect(oil.State).To(Equal(truck.ServiceOverdue))
			Expect(oil.EstimatedDate).To(BeEmpty())
		})

		It("counts from the service when it was typed in with a newer odometer than the last reading", func() {
			saveOdometer(now, 10000)
			record("oil", day(12, 9), floatPointer(10005))

			Expect(*itemOf("oil").KmLeft).To(Equal(8000.0))
		})

		It("can't tell without the last service's odometer", func() {
			saveOdometer(now, 10000)
			record("oil", day(11, 1), nil)

			oil := itemOf("oil")
			Expect(oil.State).To(Equal(truck.ServiceUnknown))
			Expect(oil.KmLeft).To(BeNil())
			Expect(oil.Progress).To(BeNil())
		})

		It("can't tell without the odometer now", func() {
			record("oil", day(11, 1), floatPointer(9000))

			Expect(itemOf("oil").State).To(Equal(truck.ServiceUnknown))
		})
	})

	Describe("the months side", func() {
		BeforeEach(func() {
			setItem("oil", nil, wholeMonths(6))
		})

		It("counts the days left in the app's own date", func() {
			record("oil", day(9, 9), nil)

			oil := itemOf("oil")

			Expect(oil.State).To(Equal(truck.ServiceOK))
			Expect(oil.DueDate).To(Equal("2027-03-09"))
			Expect(*oil.DaysLeft).To(Equal(90))
			Expect(*oil.Progress).To(BeNumerically("~", 91.0/181.0, 0.0001))
		})

		It("lands on the month's last day rather than spilling over", func() {
			record("oil", day(8, 31), nil)

			Expect(itemOf("oil").DueDate).To(Equal("2027-02-28"))
		})

		It("is due soon within three weeks even when 10% is less", func() {
			record("oil", day(6, 20), nil)

			Expect(itemOf("oil").State).To(Equal(truck.ServiceSoon))
		})

		It("is due on the day and for the window after it, then overdue", func() {
			record("oil", day(6, 9), nil)
			Expect(itemOf("oil").State).To(Equal(truck.ServiceDue))

			now = time.Date(2026, 12, 30, 22, 0, 0, 0, eastern)
			Expect(itemOf("oil").State).To(Equal(truck.ServiceDue))

			now = time.Date(2026, 12, 31, 22, 0, 0, 0, eastern)
			Expect(itemOf("oil").State).To(Equal(truck.ServiceOverdue))
		})
	})

	Describe("both sides", func() {
		It("goes by whichever comes first", func() {
			saveOdometer(now, 9500)
			record("oil", day(5, 1), floatPointer(9000))

			oil := itemOf("oil")

			Expect(*oil.KmLeft).To(Equal(7500.0))
			Expect(oil.State).To(Equal(truck.ServiceOverdue))
			Expect(*oil.Progress).To(BeNumerically(">", 1))
		})

		It("keeps the time side's word when the km side is fine", func() {
			saveOdometer(now, 9500)
			record("oil", day(11, 1), floatPointer(9000))

			Expect(itemOf("oil").State).To(Equal(truck.ServiceOK))
		})
	})

	Describe("the next service forecast", func() {
		forecastDate := func(year int, month time.Month, date int) time.Time {
			return time.Date(year, month, date, 0, 0, 0, 0, time.UTC)
		}
		forecastRecordItem := func(id int64, date time.Time) {
			_, found, err := service.Memory.AddServiceRecord(ctx, vin, store.ServiceRecord{ItemID: id, Date: date})
			Expect(err).NotTo(HaveOccurred())
			Expect(found).To(BeTrue())
		}

		It("has none until an item has a forecast", func() {
			Expect(report().Next).To(BeNil())
		})

		It("picks the overdue item over a due one and a soon one", func() {
			record("oil", forecastDate(2026, time.January, 1), nil)
			record("brakes", forecastDate(2025, time.December, 5), nil)
			record("cabin_air_filter", forecastDate(2025, time.December, 25), nil)

			next := report().Next

			Expect(next).NotTo(BeNil())
			Expect(next.Name).To(Equal("Oil and filter"))
			Expect(next.State).To(Equal(truck.ServiceOverdue))
			Expect(next.DueDate).To(Equal("2026-07-01"))
			Expect(next.DaysLeft).NotTo(BeNil())
		})

		It("picks the due item when nothing is overdue", func() {
			record("brakes", forecastDate(2025, time.December, 5), nil)
			record("cabin_air_filter", forecastDate(2025, time.December, 25), nil)

			next := report().Next

			Expect(next.Name).To(Equal("Brake check"))
			Expect(next.State).To(Equal(truck.ServiceDue))
		})

		It("picks the soon item when nothing is due", func() {
			record("cabin_air_filter", forecastDate(2025, time.December, 25), nil)

			next := report().Next

			Expect(next.Name).To(Equal("Cabin air filter"))
			Expect(next.State).To(Equal(truck.ServiceSoon))
		})

		It("picks the nearest upcoming when all are fine", func() {
			record("oil", forecastDate(2026, time.September, 9), nil)
			record("brakes", forecastDate(2026, time.February, 1), nil)

			next := report().Next

			Expect(next.Name).To(Equal("Brake check"))
			Expect(next.State).To(Equal(truck.ServiceOK))
			Expect(next.DueDate).To(Equal("2027-02-01"))
		})

		It("carries the km left and estimate when the km side is nearest", func() {
			setItem("oil", floatPointer(8000), nil)
			saveOdometer(now.Add(-10*24*time.Hour), 9500)
			saveOdometer(now, 10000)
			record("oil", day(11, 1), floatPointer(9000))

			next := report().Next

			Expect(next).NotTo(BeNil())
			Expect(next.KmLeft).NotTo(BeNil())
			Expect(*next.KmLeft).To(Equal(7000.0))
			Expect(next.EstimatedDate).NotTo(BeEmpty())
		})

		It("keeps to the older item when two are equally near", func() {
			first, err := ramTruck.AddServiceItem(ctx, truck.ServiceChange{Name: "First", IntervalMonths: wholeMonths(12)})
			Expect(err).NotTo(HaveOccurred())
			second, err := ramTruck.AddServiceItem(ctx, truck.ServiceChange{Name: "Second", IntervalMonths: wholeMonths(12)})
			Expect(err).NotTo(HaveOccurred())
			forecastRecordItem(first.ID, forecastDate(2026, time.June, 1))
			forecastRecordItem(second.ID, forecastDate(2026, time.June, 1))

			next := report().Next

			Expect(next.Name).To(Equal("First"))
			Expect(next.State).To(Equal(truck.ServiceOK))
		})
	})

	Describe("changing an item", func() {
		It("tidies the name and keeps the change", func() {
			oil := itemOf("oil")

			changed, err := ramTruck.SetServiceItem(ctx, oil.ID, truck.ServiceChange{
				Name: "  Synthetic \n oil ", IntervalKm: floatPointer(12000), Enabled: true,
			})

			Expect(err).NotTo(HaveOccurred())
			Expect(changed).To(Equal(store.ServiceItem{ID: oil.ID, Kind: "oil", Name: "Synthetic oil", IntervalKm: floatPointer(12000), Enabled: true}))
			Expect(itemOf("oil").Name).To(Equal("Synthetic oil"))
		})

		DescribeTable("turns down a change the app can't use",
			func(change truck.ServiceChange) {
				_, err := ramTruck.SetServiceItem(ctx, idOf("oil"), change)

				Expect(err).To(MatchError(truck.ErrBadServiceItem))
			},
			Entry("no name", truck.ServiceChange{Name: "  ", IntervalKm: floatPointer(8000), Enabled: true}),
			Entry("a name over 40", truck.ServiceChange{Name: "An extremely long name for an oil change!!", IntervalKm: floatPointer(8000), Enabled: true}),
			Entry("under 500 km", truck.ServiceChange{Name: "Oil", IntervalKm: floatPointer(499), Enabled: true}),
			Entry("over 100,000 km", truck.ServiceChange{Name: "Oil", IntervalKm: floatPointer(100001), Enabled: true}),
			Entry("not a number of km", truck.ServiceChange{Name: "Oil", IntervalKm: floatPointer(math.NaN()), Enabled: true}),
			Entry("no months", truck.ServiceChange{Name: "Oil", IntervalMonths: wholeMonths(0), Enabled: true}),
			Entry("over five years", truck.ServiceChange{Name: "Oil", IntervalMonths: wholeMonths(61), Enabled: true}),
			Entry("on with no interval", truck.ServiceChange{Name: "Oil", Enabled: true}),
		)

		It("takes the limits themselves", func() {
			_, err := ramTruck.SetServiceItem(ctx, idOf("oil"), truck.ServiceChange{
				Name: "Forty characters exactly, for the specs", IntervalKm: floatPointer(500), IntervalMonths: wholeMonths(60), Enabled: true,
			})
			Expect(err).NotTo(HaveOccurred())
			_, err = ramTruck.SetServiceItem(ctx, idOf("tire_rotation"), truck.ServiceChange{
				Name: "Tires", IntervalKm: floatPointer(100000), IntervalMonths: wholeMonths(1), Enabled: true,
			})
			Expect(err).NotTo(HaveOccurred())
		})

		It("says when the truck has no such item", func() {
			_, err := ramTruck.SetServiceItem(ctx, 4242, truck.ServiceChange{Name: "Oil", IntervalKm: floatPointer(8000), Enabled: true})

			Expect(err).To(MatchError(truck.ErrNoServiceItem))
		})

		It("adds a custom item, turned on", func() {
			added, err := ramTruck.AddServiceItem(ctx, truck.ServiceChange{Name: "Wiper blades", IntervalMonths: wholeMonths(12)})

			Expect(err).NotTo(HaveOccurred())
			Expect(added.ID).NotTo(BeZero())
			Expect(added.Kind).To(Equal("custom"))
			Expect(added.Enabled).To(BeTrue())
		})

		It("turns down a custom item with no interval", func() {
			_, err := ramTruck.AddServiceItem(ctx, truck.ServiceChange{Name: "Wipers"})

			Expect(err).To(MatchError(truck.ErrBadServiceItem))
		})
	})

	Describe("recording a service", func() {
		It("keeps it with a tidied note and gives it back", func() {
			done, err := ramTruck.RecordService(ctx, idOf("oil"), truck.ServiceDone{
				Date: "2026-12-09", Odometer: floatPointer(9100), Note: " Fake \t Lube ",
			})

			Expect(err).NotTo(HaveOccurred())
			Expect(done.ID).NotTo(BeZero())
			Expect(done).To(Equal(truck.ServiceDone{ID: done.ID, Date: "2026-12-09", Odometer: floatPointer(9100), Note: "Fake Lube"}))
			Expect(itemOf("oil").History).To(Equal([]truck.ServiceDone{done}))
		})

		It("takes a date a day ahead, for a phone further east", func() {
			_, err := ramTruck.RecordService(ctx, idOf("oil"), truck.ServiceDone{Date: "2026-12-11"})

			Expect(err).NotTo(HaveOccurred())
		})

		DescribeTable("turns down a service the app can't use",
			func(done truck.ServiceDone) {
				_, err := ramTruck.RecordService(ctx, idOf("oil"), done)

				Expect(err).To(MatchError(truck.ErrBadServiceRecord))
			},
			Entry("no date", truck.ServiceDone{}),
			Entry("a date it can't read", truck.ServiceDone{Date: "Dec 9"}),
			Entry("a date in the future", truck.ServiceDone{Date: "2026-12-12"}),
			Entry("a date before 1990", truck.ServiceDone{Date: "1989-12-31"}),
			Entry("an odometer below nothing", truck.ServiceDone{Date: "2026-12-09", Odometer: floatPointer(-1)}),
			Entry("an odometer that isn't a number", truck.ServiceDone{Date: "2026-12-09", Odometer: floatPointer(math.NaN())}),
			Entry("a note over 80", truck.ServiceDone{Date: "2026-12-09", Note: "This note is far too long to fit on one line of the app, so the app turns it down"}),
		)

		It("says when the truck has no such item", func() {
			_, err := ramTruck.RecordService(ctx, 4242, truck.ServiceDone{Date: "2026-12-09"})

			Expect(err).To(MatchError(truck.ErrNoServiceItem))
		})

		It("forgets one kept by mistake", func() {
			done, err := ramTruck.RecordService(ctx, idOf("oil"), truck.ServiceDone{Date: "2026-12-09"})
			Expect(err).NotTo(HaveOccurred())

			Expect(ramTruck.ForgetServiceRecord(ctx, done.ID)).To(Succeed())
			Expect(itemOf("oil").History).To(BeEmpty())
			Expect(ramTruck.ForgetServiceRecord(ctx, done.ID)).To(MatchError(truck.ErrNoServiceRecord))
		})
	})

	Describe("trouble", func() {
		It("says service reminders aren't kept when nothing was set up", func() {
			bare := truck.New(keeper, ramAPI, &failingStatsStore{Memory: store.NewMemory()}, &fakeMapMaker{})
			change := truck.ServiceChange{Name: "Oil", IntervalKm: floatPointer(8000), Enabled: true}

			_, reportErr := bare.Service(ctx, now)
			_, setErr := bare.SetServiceItem(ctx, 1, change)
			_, addErr := bare.AddServiceItem(ctx, change)
			_, recordErr := bare.RecordService(ctx, 1, truck.ServiceDone{Date: "2026-12-09"})
			forgetErr := bare.ForgetServiceRecord(ctx, 1)

			for _, err := range []error{reportErr, setErr, addErr, recordErr, forgetErr} {
				Expect(err).To(MatchError(truck.ErrServiceNotKept))
			}
		})

		It("passes on a session that has run out", func() {
			oilID := idOf("oil")
			keeper.accessError = uconnect.ErrSessionExpired
			change := truck.ServiceChange{Name: "Oil", IntervalKm: floatPointer(8000), Enabled: true}

			_, reportErr := ramTruck.Service(ctx, now)
			_, setErr := ramTruck.SetServiceItem(ctx, oilID, change)
			_, addErr := ramTruck.AddServiceItem(ctx, change)
			_, recordErr := ramTruck.RecordService(ctx, oilID, truck.ServiceDone{Date: "2026-12-09"})
			forgetErr := ramTruck.ForgetServiceRecord(ctx, 1)

			for _, err := range []error{reportErr, setErr, addErr, recordErr, forgetErr} {
				Expect(err).To(MatchError(uconnect.ErrSessionExpired))
			}
		})

		DescribeTable("passes on the store's trouble with the report",
			func(breakStore func()) {
				breakStore()

				_, err := ramTruck.Service(ctx, now)

				Expect(err).To(MatchError(errServiceTrouble))
			},
			Entry("reading the items", func() { service.itemsError = errServiceTrouble }),
			Entry("adding the usual items", func() { service.defaultsError = errServiceTrouble }),
			Entry("reading the records", func() { service.recordsError = errServiceTrouble }),
			Entry("reading the odometer", func() { fuel.readingsError = errServiceTrouble }),
		)

		It("passes on the store's trouble with the items once they exist", func() {
			oilID := idOf("oil")
			change := truck.ServiceChange{Name: "Oil", IntervalKm: floatPointer(8000), Enabled: true}

			service.updateError = errServiceTrouble
			_, err := ramTruck.SetServiceItem(ctx, oilID, change)
			Expect(err).To(MatchError(errServiceTrouble))

			service.addError = errServiceTrouble
			_, err = ramTruck.AddServiceItem(ctx, change)
			Expect(err).To(MatchError(errServiceTrouble))

			service.recordError = errServiceTrouble
			_, err = ramTruck.RecordService(ctx, oilID, truck.ServiceDone{Date: "2026-12-09"})
			Expect(err).To(MatchError(errServiceTrouble))

			service.deleteError = errServiceTrouble
			Expect(ramTruck.ForgetServiceRecord(ctx, 1)).To(MatchError(errServiceTrouble))
		})
	})
})

func floatPointer(value float64) *float64 { return &value }
