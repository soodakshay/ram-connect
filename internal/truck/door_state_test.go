package truck_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/store"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

var _ = Describe("Whether the truck is locked", func() {
	const fakeVIN = "FAKEVIN0000000001"

	var (
		ramAPI     *fakeRamAPI
		ramTruck   *truck.Truck
		commandLog *store.Memory
		logs       *bytes.Buffer
		ctx        context.Context
		reportedAt time.Time
	)

	unlockedDoors := []uconnect.Door{{Name: "driver", Locked: false}, {Name: "passenger", Locked: true}}
	lockedDoors := []uconnect.Door{{Name: "driver", Locked: true}, {Name: "passenger", Locked: true}}

	BeforeEach(func() {
		reportedAt = time.Date(2026, 12, 8, 14, 36, 55, 0, time.UTC)
		keeper := &fakeKeeper{access: uconnect.Access{UID: "fake-uid", PIN: "1234"}}
		ramAPI = &fakeRamAPI{
			vehicles: []uconnect.Vehicle{{VIN: fakeVIN, Nickname: "Big Red"}},
			status:   uconnect.Status{Doors: unlockedDoors, DoorsReportedAt: &reportedAt},
		}
		ramTruck = truck.New(keeper, ramAPI, store.NewMemory(), &fakeMapMaker{})
		commandLog = store.NewMemory()
		logs = &bytes.Buffer{}
		clock := &activityClock{now: time.Date(2026, 12, 8, 23, 0, 0, 0, time.UTC)}
		ramTruck.KeepActivity(&fakeNotifications{}, commandLog, clock, slog.New(slog.NewTextHandler(logs, nil)))
		ctx = context.Background()
	})

	logDoorCommand := func(id string, action truck.Action, state uconnect.CommandState, doneAt time.Time) {
		record := store.CommandRecord{
			ID: id, Action: string(action), Sender: truck.SenderApp, SentAt: doneAt.Add(-3 * time.Second),
			Outcome: store.CommandOutcome{State: state, RamStatus: "SUCCESS", At: doneAt},
		}
		Expect(commandLog.LogCommand(ctx, fakeVIN, record)).To(Succeed())
	}

	doorState := func() *truck.DoorState {
		overview, err := ramTruck.Overview(ctx)
		Expect(err).NotTo(HaveOccurred())
		return overview.DoorState
	}

	It("goes by the truck's report when nothing has been sent since", func() {
		Expect(doorState()).To(Equal(&truck.DoorState{Locked: false, At: reportedAt, Source: truck.DoorsFromReport}))
	})

	It("says locked when the report has every door locked", func() {
		ramAPI.status.Doors = lockedDoors

		Expect(doorState()).To(HaveField("Locked", BeTrue()))
	})

	It("goes by a lock Ram confirmed after the report", func() {
		lockedAt := time.Date(2026, 12, 8, 23, 41, 0, 0, time.UTC)
		logDoorCommand("fake-lock", truck.Lock, uconnect.CommandSucceeded, lockedAt)

		Expect(doorState()).To(Equal(&truck.DoorState{Locked: true, At: lockedAt, Source: truck.DoorsFromCommand}))
	})

	It("goes by a report that came after the last lock", func() {
		logDoorCommand("fake-lock", truck.Lock, uconnect.CommandSucceeded, reportedAt.Add(-time.Hour))

		Expect(doorState()).To(HaveField("Source", truck.DoorsFromReport))
	})

	It("ignores a lock Ram said didn't work", func() {
		logDoorCommand("fake-lock", truck.Lock, uconnect.CommandFailed, reportedAt.Add(time.Hour))

		Expect(doorState()).To(HaveField("Source", truck.DoorsFromReport))
	})

	It("ignores a lock Ram hasn't finished", func() {
		logDoorCommand("fake-lock", truck.Lock, uconnect.CommandPending, reportedAt.Add(time.Hour))

		Expect(doorState()).To(HaveField("Source", truck.DoorsFromReport))
	})

	It("ignores commands that don't touch the locks", func() {
		logDoorCommand("fake-honk", truck.Honk, uconnect.CommandSucceeded, reportedAt.Add(time.Hour))

		Expect(doorState()).To(HaveField("Source", truck.DoorsFromReport))
	})

	It("goes by the newest of a lock and an unlock", func() {
		ramAPI.status.Doors = lockedDoors
		logDoorCommand("fake-lock", truck.Lock, uconnect.CommandSucceeded, reportedAt.Add(time.Hour))
		logDoorCommand("fake-unlock", truck.Unlock, uconnect.CommandSucceeded, reportedAt.Add(2*time.Hour))

		Expect(doorState()).To(Equal(&truck.DoorState{
			Locked: false, At: reportedAt.Add(2 * time.Hour), Source: truck.DoorsFromCommand,
		}))
	})

	It("dates a command by when it was sent when Ram's answer wasn't timed", func() {
		sentAt := reportedAt.Add(time.Hour)
		record := store.CommandRecord{
			ID: "fake-lock", Action: string(truck.Lock), Sender: truck.SenderApp, SentAt: sentAt,
			Outcome: store.CommandOutcome{State: uconnect.CommandSucceeded},
		}
		Expect(commandLog.LogCommand(ctx, fakeVIN, record)).To(Succeed())

		Expect(doorState()).To(HaveField("At", sentAt))
	})

	Context("when the times are in different zones", func() {
		var eastern *time.Location

		BeforeEach(func() {
			var err error
			eastern, err = time.LoadLocation("America/New_York")
			Expect(err).NotTo(HaveOccurred())
			reportedAt = time.Date(2026, 12, 8, 18, 0, 0, 0, time.UTC)
		})

		It("compares the moments, not the clock faces", func() {
			logDoorCommand("fake-lock", truck.Lock, uconnect.CommandSucceeded, time.Date(2026, 12, 8, 13, 30, 0, 0, eastern))

			Expect(doorState()).To(HaveField("Source", truck.DoorsFromCommand))
		})

		It("keeps the report when it's the later moment", func() {
			logDoorCommand("fake-lock", truck.Lock, uconnect.CommandSucceeded, time.Date(2026, 12, 8, 12, 30, 0, 0, eastern))

			Expect(doorState()).To(HaveField("Source", truck.DoorsFromReport))
		})
	})

	It("goes by a confirmed lock when the report gave no time", func() {
		ramAPI.status.DoorsReportedAt = nil
		logDoorCommand("fake-lock", truck.Lock, uconnect.CommandSucceeded, reportedAt)

		Expect(doorState()).To(HaveField("Source", truck.DoorsFromCommand))
	})

	It("goes by a confirmed lock when the report said nothing about the doors", func() {
		ramAPI.status = uconnect.Status{}
		logDoorCommand("fake-lock", truck.Lock, uconnect.CommandSucceeded, reportedAt)

		Expect(doorState()).To(HaveField("Locked", BeTrue()))
	})

	It("says nothing when neither the report nor the log does", func() {
		ramAPI.status = uconnect.Status{}

		Expect(doorState()).To(BeNil())
	})

	It("goes by the report on a truck that keeps no command log", func() {
		ramTruck = truck.New(&fakeKeeper{}, ramAPI, store.NewMemory(), &fakeMapMaker{})

		Expect(doorState()).To(HaveField("Source", truck.DoorsFromReport))
	})

	Context("when the command log can't be read", func() {
		BeforeEach(func() {
			failing := &failingCommandLog{readErr: errors.New("fake database gone")}
			ramTruck.KeepActivity(&fakeNotifications{}, failing, &activityClock{}, slog.New(slog.NewTextHandler(logs, nil)))
		})

		It("still gives the overview, with the doors as the truck reported them", func() {
			Expect(doorState()).To(HaveField("Source", truck.DoorsFromReport))
			Expect(logs.String()).To(ContainSubstring("Couldn't read the command log"))
		})
	})

	Context("when the browser gives up while the log is read", func() {
		BeforeEach(func() {
			failing := &failingCommandLog{readErr: context.Canceled}
			ramTruck.KeepActivity(&fakeNotifications{}, failing, &activityClock{}, slog.New(slog.NewTextHandler(logs, nil)))
		})

		It("doesn't warn about it", func() {
			Expect(doorState()).To(HaveField("Source", truck.DoorsFromReport))
			Expect(logs.String()).NotTo(ContainSubstring("level=WARN"))
		})
	})
})
