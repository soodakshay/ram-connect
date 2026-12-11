package truck_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/store"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

// failingTagStore fails reading or saving tags when told to.
type failingTagStore struct {
	*store.Memory
	readError error
	saveError error
}

func (f *failingTagStore) TripTags(ctx context.Context, vin string) (map[int]store.TripTag, error) {
	if f.readError != nil {
		return nil, f.readError
	}
	return f.Memory.TripTags(ctx, vin)
}

func (f *failingTagStore) SaveTripTag(ctx context.Context, vin string, number int, tag store.TripTag) error {
	if f.saveError != nil {
		return f.saveError
	}
	return f.Memory.SaveTripTag(ctx, vin, number, tag)
}

var _ = Describe("Trip tags", func() {
	const vin = "FAKEVIN0000000001"
	var (
		keeper   *fakeKeeper
		tags     *failingTagStore
		ramTruck *truck.Truck
		ctx      context.Context
	)

	BeforeEach(func() {
		keeper = &fakeKeeper{access: uconnect.Access{UID: "fake-uid"}}
		ramAPI := &fakeRamAPI{vehicles: []uconnect.Vehicle{{VIN: vin}}}
		ramTruck = truck.New(keeper, ramAPI, store.NewMemory(), &fakeMapMaker{})
		tags = &failingTagStore{Memory: store.NewMemory()}
		ramTruck.KeepTripTags(tags)
		ctx = context.Background()
	})

	tagsNow := func() map[int]store.TripTag {
		saved, err := ramTruck.TripTags(ctx)
		Expect(err).NotTo(HaveOccurred())
		return saved
	}

	It("keeps a trip's purpose and note with the truck's VIN", func() {
		kept, err := ramTruck.SetTripTag(ctx, 200, store.TripTag{Purpose: truck.PurposeWork, Note: "Fake client visit"})

		Expect(err).NotTo(HaveOccurred())
		Expect(kept).To(Equal(store.TripTag{Purpose: "work", Note: "Fake client visit"}))
		Expect(tags.Memory.TripTags(ctx, vin)).To(Equal(map[int]store.TripTag{200: kept}))
		Expect(tagsNow()).To(Equal(map[int]store.TripTag{200: kept}))
	})

	It("tidies the note onto one line", func() {
		kept, err := ramTruck.SetTripTag(ctx, 200, store.TripTag{Purpose: truck.PurposePersonal, Note: "  Fake\n errand \t run  "})

		Expect(err).NotTo(HaveOccurred())
		Expect(kept.Note).To(Equal("Fake errand run"))
	})

	It("takes a note of exactly 80 characters, counting letters rather than bytes", func() {
		note := strings.Repeat("é", 80)
		kept, err := ramTruck.SetTripTag(ctx, 200, store.TripTag{Note: note})

		Expect(err).NotTo(HaveOccurred())
		Expect(kept.Note).To(Equal(note))
	})

	It("clears a trip's tag with an empty one", func() {
		_, err := ramTruck.SetTripTag(ctx, 200, store.TripTag{Purpose: truck.PurposeWork})
		Expect(err).NotTo(HaveOccurred())

		_, err = ramTruck.SetTripTag(ctx, 200, store.TripTag{Note: "   "})

		Expect(err).NotTo(HaveOccurred())
		Expect(tagsNow()).To(BeEmpty())
	})

	DescribeTable("turns down a tag the mileage log doesn't know",
		func(tag store.TripTag) {
			_, err := ramTruck.SetTripTag(ctx, 200, tag)

			Expect(err).To(MatchError(truck.ErrBadTag))
			Expect(tagsNow()).To(BeEmpty())
		},
		Entry("another purpose", store.TripTag{Purpose: "holiday"}),
		Entry("a purpose in capitals", store.TripTag{Purpose: "WORK"}),
		Entry("a note of 81 characters", store.TripTag{Note: strings.Repeat("a", 81)}),
	)

	It("says so when tags aren't kept, and has none", func() {
		bare := truck.New(keeper, &fakeRamAPI{vehicles: []uconnect.Vehicle{{VIN: vin}}}, store.NewMemory(), &fakeMapMaker{})

		_, err := bare.SetTripTag(ctx, 200, store.TripTag{Purpose: truck.PurposeWork})
		Expect(err).To(MatchError(truck.ErrTagsNotKept))
		Expect(bare.TripTags(ctx)).To(BeEmpty())
	})

	It("needs a signed-in session to read or keep tags", func() {
		keeper.accessError = uconnect.ErrSessionExpired

		_, readErr := ramTruck.TripTags(ctx)
		_, saveErr := ramTruck.SetTripTag(ctx, 200, store.TripTag{Purpose: truck.PurposeWork})

		Expect(readErr).To(MatchError(uconnect.ErrSessionExpired))
		Expect(saveErr).To(MatchError(uconnect.ErrSessionExpired))
	})

	It("passes on the store's trouble", func() {
		trouble := errors.New("fake database trouble")
		tags.readError, tags.saveError = trouble, trouble

		_, readErr := ramTruck.TripTags(ctx)
		_, saveErr := ramTruck.SetTripTag(ctx, 200, store.TripTag{Purpose: truck.PurposeWork})

		Expect(readErr).To(MatchError(trouble))
		Expect(saveErr).To(MatchError(trouble))
	})
})

var _ = Describe("Truck.MileageLog", func() {
	const vin = "FAKEVIN0000000001"
	var (
		keeper   *fakeKeeper
		trips    *failingStatsStore
		tags     *failingTagStore
		fuel     *failingFuelStore
		ramTruck *truck.Truck
		ctx      context.Context
		eastern  *time.Location
	)

	BeforeEach(func() {
		keeper = &fakeKeeper{access: uconnect.Access{UID: "fake-uid"}}
		ramAPI := &fakeRamAPI{vehicles: []uconnect.Vehicle{{VIN: vin}}}
		trips = &failingStatsStore{Memory: store.NewMemory()}
		fuel = &failingFuelStore{Memory: store.NewMemory()}
		eastern = time.FixedZone("Fake Eastern", -5*60*60)
		ramTruck = truck.New(keeper, ramAPI, trips, &fakeMapMaker{})
		ramTruck.WatchFuel(fuel, fuelClock{now: time.Date(2026, 12, 1, 0, 0, 0, 0, eastern)},
			slog.New(slog.NewTextHandler(io.Discard, nil)))
		tags = &failingTagStore{Memory: store.NewMemory()}
		ramTruck.KeepTripTags(tags)
		ctx = context.Background()
	})

	at := func(day, hour int) time.Time {
		return time.Date(2026, 12, day, hour, 0, 0, 0, eastern)
	}
	yes := func(answer bool) *bool { return &answer }

	saveTrip := func(number int, startedAt time.Time, kilometres float64, businessByRam *bool) {
		trip := uconnect.Trip{
			ID:            strconv.Itoa(number),
			StartedAt:     startedAt.UTC(),
			EndedAt:       startedAt.Add(20 * time.Minute).UTC(),
			Distance:      &uconnect.Measurement{Value: kilometres, Unit: "km"},
			Start:         &uconnect.TripPlace{Name: "Fake Home", Address: "1 Pretend St, Faketown"},
			End:           &uconnect.TripPlace{Address: "2 Fake Ave, Faketown"},
			BusinessByRam: businessByRam,
		}
		Expect(trips.SaveTrip(ctx, vin, number, trip)).To(Succeed())
	}
	saveTripTo := func(number int, startedAt time.Time, kilometres float64, businessByRam *bool, destination string) {
		trip := uconnect.Trip{
			ID:            strconv.Itoa(number),
			StartedAt:     startedAt.UTC(),
			EndedAt:       startedAt.Add(20 * time.Minute).UTC(),
			Distance:      &uconnect.Measurement{Value: kilometres, Unit: "km"},
			Start:         &uconnect.TripPlace{Name: "Fake Home"},
			End:           &uconnect.TripPlace{Address: destination},
			BusinessByRam: businessByRam,
		}
		Expect(trips.SaveTrip(ctx, vin, number, trip)).To(Succeed())
	}
	saveFillUp := func(at time.Time, totalPaid, pricePerLitre, litres *float64, dismissed bool) {
		Expect(fuel.Memory.SaveFillUp(ctx, vin, store.FillUp{
			At: at.UTC(), TotalPaid: totalPaid, PricePerLitre: pricePerLitre, Litres: litres, Dismissed: dismissed,
		})).To(Succeed())
	}
	tag := func(number int, purpose, note string) {
		Expect(tags.SaveTripTag(ctx, vin, number, store.TripTag{Purpose: purpose, Note: note})).To(Succeed())
	}
	december := func(onlyWork bool) truck.MileageLog {
		log, err := ramTruck.MileageLog(ctx, at(1, 0), at(1, 0).AddDate(0, 1, 0), onlyWork)
		Expect(err).NotTo(HaveOccurred())
		return log
	}
	numbersOf := func(log truck.MileageLog) []int {
		numbers := []int{}
		for _, entry := range log.Entries {
			numbers = append(numbers, entry.Number)
		}
		return numbers
	}

	It("is empty, in km, with nothing saved", func() {
		Expect(december(false)).To(Equal(truck.MileageLog{
			DistanceUnit: "km", Entries: []truck.MileageEntry{}, WorkUse: &truck.WorkUse{},
		}))
	})

	It("lists the range's trips oldest first, with places, times and the note", func() {
		saveTrip(201, at(3, 9), 12.5, nil)
		saveTrip(200, at(2, 9), 7, nil)
		tag(200, truck.PurposeWork, "Fake client visit")

		log := december(false)

		Expect(numbersOf(log)).To(Equal([]int{200, 201}))
		Expect(log.Entries[0]).To(Equal(truck.MileageEntry{
			Number:    200,
			StartedAt: at(2, 9).UTC(),
			EndedAt:   at(2, 9).Add(20 * time.Minute).UTC(),
			From:      "Fake Home · 1 Pretend St, Faketown",
			To:        "2 Fake Ave, Faketown",
			Purpose:   "work",
			TaggedBy:  "you",
			Note:      "Fake client visit",
			Distance:  func() *float64 { distance := 7.0; return &distance }(),
		}))
	})

	It("leaves out trips before the start and from the end on", func() {
		saveTrip(199, at(1, 0).Add(-time.Minute), 5, nil)
		saveTrip(200, at(1, 0), 5, nil)
		saveTrip(201, at(1, 0).AddDate(0, 1, 0), 5, nil)

		Expect(numbersOf(december(false))).To(Equal([]int{200}))
	})

	It("takes the owner's purpose over Ram's, and Ram's work flag when he said nothing", func() {
		saveTrip(200, at(2, 9), 10, yes(true))
		saveTrip(201, at(3, 9), 20, yes(true))
		saveTrip(202, at(4, 9), 30, yes(false))
		saveTrip(203, at(5, 9), 40, nil)
		tag(201, truck.PurposePersonal, "")
		tag(203, "", "Pretend errand")

		entries := december(false).Entries

		Expect(entries[0].Purpose).To(Equal("work"), "Ram said work")
		Expect(entries[0].TaggedBy).To(Equal("ram"))
		Expect(entries[1].Purpose).To(Equal("personal"))
		Expect(entries[1].TaggedBy).To(Equal("you"))
		Expect(entries[2].Purpose).To(BeEmpty(), "Ram's 'not work' isn't personal")
		Expect(entries[2].TaggedBy).To(BeEmpty())
		Expect(entries[3].Purpose).To(BeEmpty())
		Expect(entries[3].Note).To(Equal("Pretend errand"))
	})

	It("adds up work, personal and untagged distance, leaving out trips without one", func() {
		saveTrip(200, at(2, 9), 10, nil)
		saveTrip(201, at(3, 9), 20, nil)
		saveTrip(202, at(4, 9), 30, nil)
		saveTrip(203, at(5, 9), 40, yes(true))
		tag(200, truck.PurposeWork, "")
		tag(201, truck.PurposePersonal, "")
		Expect(trips.SaveTrip(ctx, vin, 204, uconnect.Trip{ID: "204", StartedAt: at(6, 9), EndedAt: at(6, 10)})).To(Succeed())
		tag(204, truck.PurposeWork, "")

		log := december(false)

		Expect(log.WorkDistance).To(Equal(50.0))
		Expect(log.Personal).To(Equal(20.0))
		Expect(log.Untagged).To(Equal(30.0))
		Expect(log.Entries[4].Distance).To(BeNil())
	})

	It("lists only work trips when asked, keeping every trip in the totals", func() {
		saveTrip(200, at(2, 9), 10, nil)
		saveTrip(201, at(3, 9), 20, yes(true))
		saveTrip(202, at(4, 9), 30, nil)
		tag(200, truck.PurposePersonal, "")

		log := december(true)

		Expect(numbersOf(log)).To(Equal([]int{201}))
		Expect(log.WorkDistance).To(Equal(20.0))
		Expect(log.Personal).To(Equal(10.0))
		Expect(log.Untagged).To(Equal(30.0))
	})

	It("shows a place with only a name, or the same name and address once", func() {
		Expect(trips.SaveTrip(ctx, vin, 200, uconnect.Trip{
			ID: "200", StartedAt: at(2, 9), EndedAt: at(2, 10),
			Start: &uconnect.TripPlace{Name: "Fake Depot"},
			End:   &uconnect.TripPlace{Name: "3 Fake Rd", Address: "3 Fake Rd"},
		})).To(Succeed())

		entry := december(false).Entries[0]

		Expect(entry.From).To(Equal("Fake Depot"))
		Expect(entry.To).To(Equal("3 Fake Rd"))
	})

	It("leaves places blank when Ram didn't note them", func() {
		Expect(trips.SaveTrip(ctx, vin, 200, uconnect.Trip{ID: "200", StartedAt: at(2, 9), EndedAt: at(2, 10)})).To(Succeed())

		entry := december(false).Entries[0]

		Expect(entry.From).To(BeEmpty())
		Expect(entry.To).To(BeEmpty())
	})

	It("works without kept tags, going by Ram's flag alone", func() {
		bare := truck.New(keeper, &fakeRamAPI{vehicles: []uconnect.Vehicle{{VIN: vin}}}, trips, &fakeMapMaker{})
		saveTrip(200, at(2, 9), 10, yes(true))

		log, err := bare.MileageLog(ctx, at(1, 0), at(31, 0), false)

		Expect(err).NotTo(HaveOccurred())
		Expect(log.Entries[0].Purpose).To(Equal("work"))
	})

	It("needs a signed-in session", func() {
		keeper.accessError = uconnect.ErrSessionExpired

		_, err := ramTruck.MileageLog(ctx, at(1, 0), at(31, 0), false)

		Expect(err).To(MatchError(uconnect.ErrSessionExpired))
	})

	It("passes on trouble reading trips or tags", func() {
		trouble := errors.New("fake database trouble")

		trips.sinceError = trouble
		_, tripsErr := ramTruck.MileageLog(ctx, at(1, 0), at(31, 0), false)
		trips.sinceError = nil
		tags.readError = trouble
		_, tagsErr := ramTruck.MileageLog(ctx, at(1, 0), at(31, 0), false)

		Expect(tripsErr).To(MatchError(trouble))
		Expect(tagsErr).To(MatchError(trouble))
	})

	Describe("the work-use summary", func() {
		It("adds up the range's priced fuel and the work share", func() {
			saveTrip(200, at(2, 9), 30, nil)
			saveTrip(201, at(3, 9), 10, nil)
			saveTrip(202, at(4, 9), 10, nil)
			tag(200, truck.PurposeWork, "")
			tag(201, truck.PurposePersonal, "")
			saveFillUp(at(5, 9), amount(80), nil, nil, false)
			saveFillUp(at(6, 9), nil, amount(2), amount(10), false)
			saveFillUp(at(7, 9), amount(50), nil, nil, true)
			saveFillUp(at(1, 0).Add(-time.Hour), amount(99), nil, nil, false)

			use := december(false).WorkUse

			Expect(use).NotTo(BeNil())
			Expect(use.Distance).To(Equal(50.0))
			Expect(use.WorkDistance).To(Equal(30.0))
			Expect(use.WorkShare).To(BeNumerically("~", 0.6, 1e-9))
			Expect(use.FuelCost).NotTo(BeNil())
			Expect(*use.FuelCost).To(Equal(100.0))
			Expect(use.WorkFuelCost).NotTo(BeNil())
			Expect(*use.WorkFuelCost).To(BeNumerically("~", 60.0, 1e-9))
			Expect(use.FuelCostEstimated).To(BeTrue())
		})

		It("has no fuel cost when no fill-up in the range was priced", func() {
			saveTrip(200, at(2, 9), 10, nil)
			tag(200, truck.PurposeWork, "")
			saveFillUp(at(5, 9), nil, nil, nil, false)

			use := december(false).WorkUse

			Expect(use.FuelCost).To(BeNil())
			Expect(use.WorkFuelCost).To(BeNil())
			Expect(use.WorkShare).To(Equal(1.0))
		})

		It("is all zero when no trip has a distance", func() {
			Expect(trips.SaveTrip(ctx, vin, 200, uconnect.Trip{
				ID: "200", StartedAt: at(2, 9), EndedAt: at(2, 10),
			})).To(Succeed())

			Expect(december(false).WorkUse).To(Equal(&truck.WorkUse{}))
		})
	})

	It("fails when the fuel can't be read for work use", func() {
		fuel.readingsError = errFuelTrouble

		_, err := ramTruck.MileageLog(ctx, at(1, 0), at(31, 0), false)

		Expect(err).To(HaveOccurred())
	})

	Describe("suggested purposes", func() {
		It("suggests work after two unanimous work trips to the same place", func() {
			saveTripTo(200, at(2, 9), 10, nil, "Fake Client")
			saveTripTo(201, at(3, 9), 10, nil, "Fake Client")
			saveTripTo(202, at(4, 9), 10, nil, "Fake Client")
			tag(200, truck.PurposeWork, "")
			tag(201, truck.PurposeWork, "")

			Expect(december(false).Entries[2].SuggestedPurpose).To(Equal("work"))
		})

		It("suggests the purpose that has 2:1 over the other", func() {
			saveTripTo(200, at(2, 9), 10, nil, "Fake Client")
			saveTripTo(201, at(3, 9), 10, nil, "Fake Client")
			saveTripTo(202, at(4, 9), 10, nil, "Fake Client")
			saveTripTo(203, at(5, 9), 10, nil, "Fake Client")
			tag(200, truck.PurposeWork, "")
			tag(201, truck.PurposeWork, "")
			tag(202, truck.PurposePersonal, "")

			Expect(december(false).Entries[3].SuggestedPurpose).To(Equal("work"))
		})

		It("suggests personal when personal has 2:1 over work", func() {
			saveTripTo(200, at(2, 9), 10, nil, "Fake Errand")
			saveTripTo(201, at(3, 9), 10, nil, "Fake Errand")
			saveTripTo(202, at(4, 9), 10, nil, "Fake Errand")
			saveTripTo(203, at(5, 9), 10, nil, "Fake Errand")
			tag(200, truck.PurposePersonal, "")
			tag(201, truck.PurposePersonal, "")
			tag(202, truck.PurposeWork, "")

			Expect(december(false).Entries[3].SuggestedPurpose).To(Equal("personal"))
		})

		It("suggests nothing for a place with mixed history", func() {
			saveTripTo(200, at(2, 9), 10, nil, "Fake Mix")
			saveTripTo(201, at(3, 9), 10, nil, "Fake Mix")
			saveTripTo(202, at(4, 9), 10, nil, "Fake Mix")
			tag(200, truck.PurposeWork, "")
			tag(201, truck.PurposePersonal, "")

			Expect(december(false).Entries[2].SuggestedPurpose).To(BeEmpty())
		})

		It("suggests nothing for a place with no history", func() {
			saveTripTo(200, at(2, 9), 10, nil, "Fake Nowhere")

			Expect(december(false).Entries[0].SuggestedPurpose).To(BeEmpty())
		})

		It("suggests nothing for a trip Ram called work", func() {
			saveTripTo(200, at(2, 9), 10, nil, "Fake Client")
			saveTripTo(201, at(3, 9), 10, nil, "Fake Client")
			saveTripTo(202, at(4, 9), 10, yes(true), "Fake Client")
			tag(200, truck.PurposeWork, "")
			tag(201, truck.PurposeWork, "")

			entry := december(false).Entries[2]
			Expect(entry.Purpose).To(Equal("work"))
			Expect(entry.SuggestedPurpose).To(BeEmpty())
		})

		It("keeps the owner's own tag over any suggestion", func() {
			saveTripTo(200, at(2, 9), 10, nil, "Fake Client")
			saveTripTo(201, at(3, 9), 10, nil, "Fake Client")
			saveTripTo(202, at(4, 9), 10, nil, "Fake Client")
			tag(200, truck.PurposeWork, "")
			tag(201, truck.PurposeWork, "")
			tag(202, truck.PurposePersonal, "")

			entry := december(false).Entries[2]
			Expect(entry.Purpose).To(Equal("personal"))
			Expect(entry.SuggestedPurpose).To(BeEmpty())
		})
	})
})
