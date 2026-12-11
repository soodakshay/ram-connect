package truck_test

import (
	"context"
	"errors"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/store"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

type fakeExtrasAPI struct {
	recalls       []uconnect.Recall
	recallsError  error
	alarm         uconnect.TheftAlarm
	alarmError    error
	tracking      uconnect.StolenVehicleTracking
	trackingError error
	health        uconnect.HealthReport
	healthError   error

	// asked lists the parts read, in order, with the VIN they were read for.
	asked []string
	// cancelDuring cancels the request while this part is being read.
	cancelDuring string
	cancel       context.CancelFunc
}

func (f *fakeExtrasAPI) Recalls(_ context.Context, _ uconnect.Access, vin string) ([]uconnect.Recall, error) {
	f.note("recalls", vin)
	return f.recalls, f.recallsError
}

func (f *fakeExtrasAPI) TheftAlarm(_ context.Context, _ uconnect.Access, vin string) (uconnect.TheftAlarm, error) {
	f.note("alarm", vin)
	return f.alarm, f.alarmError
}

func (f *fakeExtrasAPI) StolenVehicleTracking(_ context.Context, _ uconnect.Access, vin string) (uconnect.StolenVehicleTracking, error) {
	f.note("tracking", vin)
	return f.tracking, f.trackingError
}

func (f *fakeExtrasAPI) HealthReport(_ context.Context, _ uconnect.Access, vin string) (uconnect.HealthReport, error) {
	f.note("health", vin)
	return f.health, f.healthError
}

func (f *fakeExtrasAPI) note(part, vin string) {
	f.asked = append(f.asked, part+" "+vin)
	if part == f.cancelDuring {
		f.cancel()
	}
}

type extrasClock struct {
	now time.Time
}

func (c *extrasClock) Now() time.Time {
	return c.now
}

var errExtrasTrouble = fmt.Errorf("reading recalls: %w", errors.New("HTTP 502"))

var checkEngineOff = false

// everyPart is the order the extras are read in, for the fake VIN.
var everyPart = []string{
	"recalls FAKEVIN0000000001", "alarm FAKEVIN0000000001", "tracking FAKEVIN0000000001", "health FAKEVIN0000000001",
}

var _ = Describe("The truck's extras", func() {
	var (
		keeper    *fakeKeeper
		ramAPI    *fakeRamAPI
		extrasAPI *fakeExtrasAPI
		clock     *extrasClock
		ramTruck  *truck.Truck
		ctx       context.Context
	)

	BeforeEach(func() {
		keeper = &fakeKeeper{access: uconnect.Access{UID: "fake-uid"}}
		ramAPI = &fakeRamAPI{vehicles: []uconnect.Vehicle{{VIN: "FAKEVIN0000000001"}}}
		extrasAPI = &fakeExtrasAPI{
			recalls: []uconnect.Recall{
				{ID: "Z99", RecallNumber: "2026-000", Title: "Fake rear camera", Status: "INCOMPLETE"},
				{ID: "Y11", Title: "Fake seat belt", Status: "COMPLETE", Dismissed: true},
				{ID: "X22", Title: "Fake wiper", Dismissed: true},
			},
			alarm:    uconnect.TheftAlarm{AlertsPaused: true, PausedFor: "TWOHOURS"},
			tracking: uconnect.StolenVehicleTracking{Active: false},
			health:   uconnect.HealthReport{CheckEngineLight: &checkEngineOff},
		}
		clock = &extrasClock{now: time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)}
		ramTruck = truck.New(keeper, ramAPI, store.NewMemory(), &fakeMapMaker{})
		ramTruck.ReadExtrasWith(extrasAPI, clock)
		ctx = context.Background()
	})

	It("gives the recalls, the theft alarm, stolen vehicle tracking and the health report", func() {
		extras, err := ramTruck.Extras(ctx)

		Expect(err).NotTo(HaveOccurred())
		Expect(extras.Alarm).To(Equal(&uconnect.TheftAlarm{AlertsPaused: true, PausedFor: "TWOHOURS"}))
		Expect(extras.Tracking).To(Equal(&uconnect.StolenVehicleTracking{Active: false}))
		Expect(extras.HealthReport).To(Equal(&uconnect.HealthReport{CheckEngineLight: &checkEngineOff}))
		Expect(extras.LeftOut).To(BeEmpty())
	})

	It("splits the recalls into open and fixed, keeping one only dismissed in Ram's app as open", func() {
		extras, err := ramTruck.Extras(ctx)

		Expect(err).NotTo(HaveOccurred())
		Expect(extras.Recalls).To(Equal(&truck.Recalls{
			Open: []uconnect.Recall{
				{ID: "Z99", RecallNumber: "2026-000", Title: "Fake rear camera", Status: "INCOMPLETE"},
				{ID: "X22", Title: "Fake wiper", Dismissed: true},
			},
			Fixed: []uconnect.Recall{{ID: "Y11", Title: "Fake seat belt", Status: "COMPLETE", Dismissed: true}},
		}))
	})

	It("sends empty lists, not nothing, when Ram lists no recalls", func() {
		extrasAPI.recalls = nil

		extras, err := ramTruck.Extras(ctx)

		Expect(err).NotTo(HaveOccurred())
		Expect(extras.Recalls).To(Equal(&truck.Recalls{Open: []uconnect.Recall{}, Fixed: []uconnect.Recall{}}))
	})

	It("asks Ram for one part after another, for the account's truck", func() {
		_, err := ramTruck.Extras(ctx)

		Expect(err).NotTo(HaveOccurred())
		Expect(extrasAPI.asked).To(Equal(everyPart))
	})

	It("keeps the health report for half an hour, since it carries the check engine light", func() {
		_, err := ramTruck.Extras(ctx)
		Expect(err).NotTo(HaveOccurred())

		clock.now = clock.now.Add(30*time.Minute - time.Second)
		_, err = ramTruck.Extras(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(extrasAPI.asked).To(Equal(everyPart))

		clock.now = clock.now.Add(time.Second)
		_, err = ramTruck.Extras(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(extrasAPI.asked).To(Equal(append(everyPart, "health FAKEVIN0000000001")))
	})

	It("keeps Ram's other answers for six hours", func() {
		_, err := ramTruck.Extras(ctx)
		Expect(err).NotTo(HaveOccurred())

		clock.now = clock.now.Add(6*time.Hour - time.Second)
		_, err = ramTruck.Extras(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(extrasAPI.asked).To(Equal(append(everyPart, "health FAKEVIN0000000001")))

		clock.now = clock.now.Add(time.Second)
		_, err = ramTruck.Extras(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(extrasAPI.asked).To(Equal(append(everyPart, "health FAKEVIN0000000001",
			"recalls FAKEVIN0000000001", "alarm FAKEVIN0000000001", "tracking FAKEVIN0000000001",
		)))
	})

	It("reads them again for another account's truck", func() {
		_, err := ramTruck.Extras(ctx)
		Expect(err).NotTo(HaveOccurred())

		keeper.access = uconnect.Access{UID: "other-fake-uid"}
		ramAPI.vehicles = []uconnect.Vehicle{{VIN: "FAKEVIN0000000002"}}
		_, err = ramTruck.Extras(ctx)

		Expect(err).NotTo(HaveOccurred())
		Expect(extrasAPI.asked).To(ContainElement("recalls FAKEVIN0000000002"))
	})

	Context("when Ram has trouble with one part", func() {
		BeforeEach(func() {
			extrasAPI.recallsError = errExtrasTrouble
		})

		It("leaves that part out and names it for the log", func() {
			extras, err := ramTruck.Extras(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(extras.Recalls).To(BeNil())
			Expect(extras.Alarm).NotTo(BeNil())
			Expect(extras.LeftOut).To(Equal([]truck.LeftOutPart{{Part: "recalls", Err: errExtrasTrouble}}))
		})

		It("doesn't name it again while the trouble is kept, and asks again after 15 minutes", func() {
			_, err := ramTruck.Extras(ctx)
			Expect(err).NotTo(HaveOccurred())

			clock.now = clock.now.Add(15*time.Minute - time.Second)
			extras, err := ramTruck.Extras(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(extras.LeftOut).To(BeEmpty())
			Expect(extrasAPI.asked).To(Equal(everyPart))

			clock.now = clock.now.Add(time.Second)
			extrasAPI.recallsError = nil
			extras, err = ramTruck.Extras(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(extrasAPI.asked).To(Equal(append(everyPart, "recalls FAKEVIN0000000001")))
			Expect(extras.Recalls.Open).To(HaveLen(2))
		})
	})

	It("keeps a part Ram doesn't offer out for six hours", func() {
		extrasAPI.trackingError = uconnect.ErrNotOffered

		extras, err := ramTruck.Extras(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(extras.Tracking).To(BeNil())
		Expect(extras.LeftOut).To(Equal([]truck.LeftOutPart{{Part: "tracking", Err: uconnect.ErrNotOffered}}))

		clock.now = clock.now.Add(time.Hour)
		_, err = ramTruck.Extras(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(extrasAPI.asked).To(Equal(append(everyPart, "health FAKEVIN0000000001")))
	})

	It("keeps a health report Ram doesn't offer out for six hours too", func() {
		extrasAPI.healthError = uconnect.ErrNotOffered

		extras, err := ramTruck.Extras(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(extras.HealthReport).To(BeNil())

		clock.now = clock.now.Add(time.Hour)
		_, err = ramTruck.Extras(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(extrasAPI.asked).To(Equal(everyPart))
	})

	It("is empty, not an error, when Ram offers none of it", func() {
		extrasAPI.recallsError = uconnect.ErrNotOffered
		extrasAPI.alarmError = uconnect.ErrNotOffered
		extrasAPI.trackingError = uconnect.ErrNotOffered
		extrasAPI.healthError = uconnect.ErrNotOffered

		extras, err := ramTruck.Extras(ctx)

		Expect(err).NotTo(HaveOccurred())
		Expect(extras.Recalls).To(BeNil())
		Expect(extras.Alarm).To(BeNil())
		Expect(extras.Tracking).To(BeNil())
		Expect(extras.HealthReport).To(BeNil())
	})

	It("is Ram's trouble when no part could be read", func() {
		extrasAPI.recallsError = uconnect.ErrNotOffered
		extrasAPI.alarmError = errExtrasTrouble
		extrasAPI.trackingError = uconnect.ErrUnreadable
		extrasAPI.healthError = uconnect.ErrNotOffered

		_, err := ramTruck.Extras(ctx)

		Expect(err).To(MatchError(errExtrasTrouble))
	})

	It("passes on trouble with the session", func() {
		keeper.accessError = uconnect.ErrSessionExpired

		_, err := ramTruck.Extras(ctx)

		Expect(err).To(MatchError(uconnect.ErrSessionExpired))
		Expect(extrasAPI.asked).To(BeEmpty())
	})

	It("keeps nothing from a request the browser gave up on partway", func() {
		cancelled, cancel := context.WithCancel(ctx)
		extrasAPI.cancelDuring = "alarm"
		extrasAPI.cancel = cancel
		extrasAPI.alarmError = context.Canceled

		_, err := ramTruck.Extras(cancelled)
		Expect(err).To(MatchError(context.Canceled))

		extrasAPI.cancelDuring = ""
		extrasAPI.alarmError = nil
		extras, err := ramTruck.Extras(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(extras.Alarm).NotTo(BeNil())
		Expect(extrasAPI.asked).To(Equal(append(everyPart,
			"alarm FAKEVIN0000000001", "tracking FAKEVIN0000000001", "health FAKEVIN0000000001",
		)))
	})

	It("is empty when the truck wasn't given a way to read them", func() {
		bareTruck := truck.New(keeper, ramAPI, store.NewMemory(), &fakeMapMaker{})

		extras, err := bareTruck.Extras(ctx)

		Expect(err).NotTo(HaveOccurred())
		Expect(extras).To(Equal(truck.Extras{}))
	})
})
