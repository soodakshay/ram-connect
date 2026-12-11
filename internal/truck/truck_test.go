package truck_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/store"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

type fakeKeeper struct {
	access      uconnect.Access
	accessError error
	forgotTimes int
	setPINError error
	pinsSet     []string
}

func (k *fakeKeeper) Access(context.Context) (uconnect.Access, error) {
	return k.access, k.accessError
}

func (k *fakeKeeper) ForgetRejectedPIN(context.Context) {
	k.forgotTimes++
}

func (k *fakeKeeper) SetPIN(_ context.Context, pin string) error {
	if k.setPINError != nil {
		return k.setPINError
	}
	k.pinsSet = append(k.pinsSet, pin)
	return nil
}

type sentCommand struct {
	access  uconnect.Access
	vehicle uconnect.Vehicle
	command uconnect.Command
}

type fakeRamAPI struct {
	vehicles      []uconnect.Vehicle
	vehiclesError error
	vehicleLists  int

	status      uconnect.Status
	statusError error
	statusVINs  []string

	commandID    string
	commandError error
	sent         []sentCommand

	pinCheckError error
	checkedPINs   []string

	commandProgress      uconnect.CommandProgress
	commandProgressError error
	checkedCommands      []string

	image          uconnect.Image
	imageError     error
	imageDownloads []string

	lastTrip      uconnect.Trip
	lastTripError error
	tripVINs      []string

	tripMutex     sync.Mutex
	tripsByNumber map[int]uconnect.Trip
	tripErrors    map[int]error
	// tripFailuresLeft makes a trip fail this many times before it reads.
	tripFailuresLeft  map[int]int
	tripDelay         time.Duration
	tripsInFlight     int
	mostTripsInFlight int
	askedTrips        []int
}

var errRamThrottled = errors.New("reading a trip: HTTP 429")

// Trip is called from several goroutines at once, so it holds tripMutex.
func (f *fakeRamAPI) Trip(_ context.Context, _ uconnect.Access, _ string, tripNumber int) (uconnect.Trip, error) {
	f.beginTrip(tripNumber)
	defer f.endTrip()
	time.Sleep(f.tripDelay)

	f.tripMutex.Lock()
	defer f.tripMutex.Unlock()
	if f.tripFailuresLeft[tripNumber] > 0 {
		f.tripFailuresLeft[tripNumber]--
		return uconnect.Trip{}, errRamThrottled
	}
	if err, failing := f.tripErrors[tripNumber]; failing {
		return uconnect.Trip{}, err
	}
	trip, known := f.tripsByNumber[tripNumber]
	if !known {
		return uconnect.Trip{}, uconnect.ErrNoTrip
	}
	return trip, nil
}

func (f *fakeRamAPI) LastTrip(_ context.Context, _ uconnect.Access, vin string) (uconnect.Trip, error) {
	f.tripVINs = append(f.tripVINs, vin)
	return f.lastTrip, f.lastTripError
}

func (f *fakeRamAPI) VehicleImage(_ context.Context, _ uconnect.Access, vin string, width, height int) (uconnect.Image, error) {
	f.imageDownloads = append(f.imageDownloads, fmt.Sprintf("%s %dx%d", vin, width, height))
	return f.image, f.imageError
}

func (f *fakeRamAPI) Vehicles(context.Context, uconnect.Access) ([]uconnect.Vehicle, error) {
	f.vehicleLists++
	return f.vehicles, f.vehiclesError
}

func (f *fakeRamAPI) beginTrip(tripNumber int) {
	f.tripMutex.Lock()
	defer f.tripMutex.Unlock()
	f.askedTrips = append(f.askedTrips, tripNumber)
	f.tripsInFlight++
	f.mostTripsInFlight = max(f.mostTripsInFlight, f.tripsInFlight)
}

func (f *fakeRamAPI) endTrip() {
	f.tripMutex.Lock()
	defer f.tripMutex.Unlock()
	f.tripsInFlight--
}

func (f *fakeRamAPI) Status(_ context.Context, _ uconnect.Access, vin string) (uconnect.Status, error) {
	f.statusVINs = append(f.statusVINs, vin)
	return f.status, f.statusError
}

func (f *fakeRamAPI) SendCommand(_ context.Context, access uconnect.Access, vehicle uconnect.Vehicle, command uconnect.Command) (string, error) {
	f.sent = append(f.sent, sentCommand{access: access, vehicle: vehicle, command: command})
	return f.commandID, f.commandError
}

func (f *fakeRamAPI) CheckPIN(_ context.Context, _ uconnect.Access, _ uconnect.Vehicle, pin string) error {
	f.checkedPINs = append(f.checkedPINs, pin)
	return f.pinCheckError
}

func (f *fakeRamAPI) CommandProgress(_ context.Context, _ uconnect.Access, vin, commandID string) (uconnect.CommandProgress, error) {
	f.checkedCommands = append(f.checkedCommands, vin+" "+commandID)
	return f.commandProgress, f.commandProgressError
}

var _ = Describe("Truck", func() {
	var (
		keeper     *fakeKeeper
		ramAPI     *fakeRamAPI
		ramTruck   *truck.Truck
		ctx        context.Context
		firstTruck uconnect.Vehicle
		errRamDown = errors.New("connection refused")
	)

	BeforeEach(func() {
		keeper = &fakeKeeper{access: uconnect.Access{UID: "fake-uid", PIN: "1234"}}
		firstTruck = uconnect.Vehicle{VIN: "FAKEVIN0000000001", Nickname: "Big Red", Year: 2026}
		ramAPI = &fakeRamAPI{
			vehicles:  []uconnect.Vehicle{firstTruck, {VIN: "FAKEVIN0000000002"}},
			commandID: "fake-command-id",
		}
		ramTruck = truck.New(keeper, ramAPI, store.NewMemory(), &fakeMapMaker{})
		ctx = context.Background()
	})

	Describe("VIN", func() {
		It("is the account's first vehicle's, read from the vehicle list once", func() {
			first, err := ramTruck.VIN(ctx)
			Expect(err).NotTo(HaveOccurred())
			again, err := ramTruck.VIN(ctx)
			Expect(err).NotTo(HaveOccurred())

			Expect([]string{first, again}).To(Equal([]string{"FAKEVIN0000000001", "FAKEVIN0000000001"}))
			Expect(ramAPI.vehicleLists).To(Equal(1))
		})

		It("passes on why there's no access", func() {
			keeper.accessError = uconnect.ErrSessionExpired

			_, err := ramTruck.VIN(ctx)

			Expect(err).To(MatchError(uconnect.ErrSessionExpired))
		})
	})

	Describe("Overview", func() {
		It("names the account's first vehicle and gives its VIN and status", func() {
			engineOn := true
			ramAPI.status = uconnect.Status{EngineOn: &engineOn}

			overview, err := ramTruck.Overview(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(overview).To(Equal(truck.Overview{
				Name: "Big Red", Year: 2026, VIN: "FAKEVIN0000000001", Status: ramAPI.status,
				EngineState: &truck.EngineState{Running: true, Source: truck.EngineFromReport},
			}))
			Expect(ramAPI.statusVINs).To(Equal([]string{"FAKEVIN0000000001"}))
		})

		It("reads the vehicle list once per account", func() {
			_, _ = ramTruck.Overview(ctx)
			_, _ = ramTruck.Overview(ctx)
			Expect(ramAPI.vehicleLists).To(Equal(1))

			keeper.access.UID = "another-fake-uid"
			_, _ = ramTruck.Overview(ctx)
			Expect(ramAPI.vehicleLists).To(Equal(2))
		})

		It("passes on why there's no access", func() {
			keeper.accessError = uconnect.ErrSessionExpired

			_, err := ramTruck.Overview(ctx)

			Expect(err).To(MatchError(uconnect.ErrSessionExpired))
			Expect(ramAPI.vehicleLists).To(BeZero())
		})

		It("fails when the vehicle list can't be read, and tries again next time", func() {
			ramAPI.vehiclesError = errRamDown

			_, err := ramTruck.Overview(ctx)
			Expect(err).To(MatchError(errRamDown))

			ramAPI.vehiclesError = nil
			_, err = ramTruck.Overview(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(ramAPI.vehicleLists).To(Equal(2))
		})

		It("says so when the account has no vehicle", func() {
			ramAPI.vehicles = nil

			_, err := ramTruck.Overview(ctx)

			Expect(err).To(MatchError(truck.ErrNoVehicle))
		})

		It("fails when the status can't be read", func() {
			ramAPI.statusError = errRamDown

			_, err := ramTruck.Overview(ctx)

			Expect(err).To(MatchError(errRamDown))
		})
	})

	Describe("Send", func() {
		DescribeTable("sends the command for each action to the first vehicle",
			func(action truck.Action, command uconnect.Command) {
				commandID, err := ramTruck.Send(ctx, action)

				Expect(err).NotTo(HaveOccurred())
				Expect(commandID).To(Equal("fake-command-id"))
				Expect(ramAPI.sent).To(Equal([]sentCommand{{access: keeper.access, vehicle: firstTruck, command: command}}))
			},
			Entry("lock", truck.Lock, uconnect.LockDoors),
			Entry("unlock", truck.Unlock, uconnect.UnlockDoors),
			Entry("start", truck.Start, uconnect.StartEngine),
			Entry("stop", truck.Stop, uconnect.StopEngine),
			Entry("honk", truck.Honk, uconnect.HonkAndFlash),
			Entry("vent", truck.Vent, uconnect.Ventilate),
			Entry("locate", truck.Locate, uconnect.Locate),
		)

		It("refuses an action the app doesn't offer", func() {
			_, err := ramTruck.Send(ctx, truck.Action("clear-personal-data"))

			Expect(err).To(MatchError(truck.ErrUnknownAction))
			Expect(ramAPI.sent).To(BeEmpty())
		})

		It("passes on why there's no access", func() {
			keeper.accessError = uconnect.ErrSignedOut

			_, err := ramTruck.Send(ctx, truck.Lock)

			Expect(err).To(MatchError(uconnect.ErrSignedOut))
			Expect(ramAPI.sent).To(BeEmpty())
		})

		It("sends nothing to Ram until a PIN is set", func() {
			keeper.access.PIN = ""

			_, err := ramTruck.Send(ctx, truck.Lock)

			Expect(err).To(MatchError(uconnect.ErrPINRequired))
			Expect(ramAPI.sent).To(BeEmpty())
		})

		It("forgets the PIN when Ram turns it down", func() {
			ramAPI.commandError = fmt.Errorf("sending RDL: %w", uconnect.ErrPINRejected)

			_, err := ramTruck.Send(ctx, truck.Lock)

			Expect(err).To(MatchError(uconnect.ErrPINRejected))
			Expect(keeper.forgotTimes).To(Equal(1))
		})

		It("keeps the session when the command fails for another reason", func() {
			ramAPI.commandError = errRamDown

			_, err := ramTruck.Send(ctx, truck.Lock)

			Expect(err).To(MatchError(errRamDown))
			Expect(keeper.forgotTimes).To(BeZero())
		})

		Describe("SendWithPIN", func() {
			It("sends the PIN the user just typed instead of the saved one", func() {
				_, err := ramTruck.SendWithPIN(ctx, truck.Start, "4321")

				Expect(err).NotTo(HaveOccurred())
				expectedAccess := keeper.access
				expectedAccess.PIN = "4321"
				Expect(ramAPI.sent).To(Equal([]sentCommand{{
					access:  expectedAccess,
					vehicle: firstTruck,
					command: uconnect.StartEngine,
				}}))
				Expect(keeper.pinsSet).To(BeEmpty())
			})

			It("still sends when no PIN is saved", func() {
				keeper.access.PIN = ""

				_, err := ramTruck.SendWithPIN(ctx, truck.Lock, "4321")

				Expect(err).NotTo(HaveOccurred())
				Expect(ramAPI.sent).To(HaveLen(1))
			})

			It("sends nothing when the typed PIN is empty", func() {
				_, err := ramTruck.SendWithPIN(ctx, truck.Lock, "")

				Expect(err).To(MatchError(uconnect.ErrPINRequired))
				Expect(ramAPI.sent).To(BeEmpty())
			})

			It("leaves the saved PIN alone when Ram turns the typed PIN down", func() {
				ramAPI.commandError = fmt.Errorf("sending RDL: %w", uconnect.ErrPINRejected)

				_, err := ramTruck.SendWithPIN(ctx, truck.Lock, "0000")

				Expect(err).To(MatchError(uconnect.ErrPINRejected))
				Expect(keeper.forgotTimes).To(BeZero())
				Expect(keeper.pinsSet).To(BeEmpty())
			})
		})
	})

	Describe("CommandProgress", func() {
		It("asks Ram about the command on the first vehicle", func() {
			ramAPI.commandProgress = uconnect.CommandProgress{State: uconnect.CommandSucceeded, RamStatus: "SUCCESS"}

			progress, err := ramTruck.CommandProgress(ctx, "fake-command-id")

			Expect(err).NotTo(HaveOccurred())
			Expect(progress).To(Equal(ramAPI.commandProgress))
			Expect(ramAPI.checkedCommands).To(Equal([]string{"FAKEVIN0000000001 fake-command-id"}))
		})

		It("passes on why there's no access", func() {
			keeper.accessError = uconnect.ErrSessionExpired

			_, err := ramTruck.CommandProgress(ctx, "fake-command-id")

			Expect(err).To(MatchError(uconnect.ErrSessionExpired))
		})
	})

	Describe("LastTrip", func() {
		It("reads the first vehicle's last trip", func() {
			ramAPI.lastTrip = uconnect.Trip{ID: "200", Distance: &uconnect.Measurement{Value: 5.5, Unit: "km"}}

			trip, err := ramTruck.LastTrip(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(trip).To(Equal(ramAPI.lastTrip))
			Expect(ramAPI.tripVINs).To(Equal([]string{"FAKEVIN0000000001"}))
		})

		It("passes on Ram's answer when there's no trip", func() {
			ramAPI.lastTripError = uconnect.ErrNoTrip

			_, err := ramTruck.LastTrip(ctx)

			Expect(err).To(MatchError(uconnect.ErrNoTrip))
		})

		It("passes on why there's no access", func() {
			keeper.accessError = uconnect.ErrSessionExpired

			_, err := ramTruck.LastTrip(ctx)

			Expect(err).To(MatchError(uconnect.ErrSessionExpired))
			Expect(ramAPI.tripVINs).To(BeEmpty())
		})
	})
})

var _ = Describe("Truck.Image", func() {
	var (
		keeper   *fakeKeeper
		ramAPI   *fakeRamAPI
		ramTruck *truck.Truck
		ctx      context.Context
	)

	BeforeEach(func() {
		keeper = &fakeKeeper{access: uconnect.Access{UID: "fake-uid"}}
		ramAPI = &fakeRamAPI{
			vehicles: []uconnect.Vehicle{{VIN: "FAKEVIN0000000001"}},
			image:    uconnect.Image{ContentType: "image/png", Data: []byte("fake picture")},
		}
		ramTruck = truck.New(keeper, ramAPI, store.NewMemory(), &fakeMapMaker{})
		ctx = context.Background()
	})

	It("downloads the first vehicle's picture at a size for phone screens", func() {
		picture, err := ramTruck.Image(ctx)

		Expect(err).NotTo(HaveOccurred())
		Expect(picture).To(Equal(ramAPI.image))
		Expect(ramAPI.imageDownloads).To(Equal([]string{"FAKEVIN0000000001 1200x680"}))
	})

	It("downloads it once per vehicle", func() {
		_, _ = ramTruck.Image(ctx)
		_, _ = ramTruck.Image(ctx)
		Expect(ramAPI.imageDownloads).To(HaveLen(1))

		keeper.access.UID = "another-fake-uid"
		ramAPI.vehicles = []uconnect.Vehicle{{VIN: "FAKEVIN0000000002"}}
		_, _ = ramTruck.Image(ctx)
		Expect(ramAPI.imageDownloads).To(HaveLen(2))
	})

	It("tries again next time when the download fails", func() {
		ramAPI.imageError = uconnect.ErrNoImage

		_, err := ramTruck.Image(ctx)
		Expect(err).To(MatchError(uconnect.ErrNoImage))

		ramAPI.imageError = nil
		_, err = ramTruck.Image(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(ramAPI.imageDownloads).To(HaveLen(2))
	})

	It("passes on why there's no access", func() {
		keeper.accessError = uconnect.ErrSignedOut

		_, err := ramTruck.Image(ctx)

		Expect(err).To(MatchError(uconnect.ErrSignedOut))
		Expect(ramAPI.imageDownloads).To(BeEmpty())
	})
})

var _ = Describe("ParseAction", func() {
	It("knows the app's actions", func() {
		for _, name := range []string{"lock", "unlock", "start", "stop", "honk", "vent", "locate"} {
			action, known := truck.ParseAction(name)
			Expect(known).To(BeTrue(), name)
			Expect(string(action)).To(Equal(name))
		}
	})

	It("doesn't know anything else", func() {
		_, known := truck.ParseAction("ROCLRPERSDATA")
		Expect(known).To(BeFalse())
	})
})
