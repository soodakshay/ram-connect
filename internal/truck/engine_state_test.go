package truck_test

import (
	"bytes"
	"context"
	"log/slog"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/store"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

var _ = Describe("Whether the engine is running", func() {
	const fakeVIN = "FAKEVIN0000000001"

	var (
		ramAPI     *fakeRamAPI
		ramTruck   *truck.Truck
		commandLog *store.Memory
		clock      *activityClock
		ctx        context.Context
		reportedAt time.Time
	)

	running, stopped := true, false

	BeforeEach(func() {
		reportedAt = time.Date(2026, 12, 10, 7, 0, 0, 0, time.UTC)
		keeper := &fakeKeeper{access: uconnect.Access{UID: "fake-uid", PIN: "1234"}}
		ramAPI = &fakeRamAPI{
			vehicles: []uconnect.Vehicle{{VIN: fakeVIN}},
			status:   uconnect.Status{EngineOn: &stopped, EngineReportedAt: &reportedAt},
		}
		ramTruck = truck.New(keeper, ramAPI, store.NewMemory(), &fakeMapMaker{})
		commandLog = store.NewMemory()
		clock = &activityClock{now: reportedAt.Add(5 * time.Minute)}
		ramTruck.KeepActivity(&fakeNotifications{}, commandLog, clock, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
		ctx = context.Background()
	})

	logEngineCommand := func(action truck.Action, state uconnect.CommandState, doneAt time.Time) {
		record := store.CommandRecord{
			ID: "fake-" + string(action), Action: string(action), Sender: truck.SenderApp, SentAt: doneAt.Add(-5 * time.Second),
			Outcome: store.CommandOutcome{State: state, RamStatus: "SUCCESS", At: doneAt},
		}
		Expect(commandLog.LogCommand(ctx, fakeVIN, record)).To(Succeed())
	}

	engineState := func() *truck.EngineState {
		overview, err := ramTruck.Overview(ctx)
		Expect(err).NotTo(HaveOccurred())
		return overview.EngineState
	}

	It("goes by the truck's report when nothing has been sent since", func() {
		Expect(engineState()).To(Equal(&truck.EngineState{Running: false, At: reportedAt, Source: truck.EngineFromReport}))
	})

	It("believes a fresh report that the engine is running", func() {
		ramAPI.status.EngineOn = &running

		Expect(engineState()).To(Equal(&truck.EngineState{Running: true, At: reportedAt, Source: truck.EngineFromReport}))
	})

	It("takes a running engine as stopped once a remote start would have run out", func() {
		ramAPI.status.EngineOn = &running
		clock.now = reportedAt.Add(15 * time.Minute)

		Expect(engineState()).To(Equal(&truck.EngineState{
			Running: false, At: reportedAt.Add(15 * time.Minute), Source: truck.EngineTimedOut,
		}))
	})

	It("keeps a running engine without a report time, since it can't tell how old it is", func() {
		ramAPI.status.EngineOn = &running
		ramAPI.status.EngineReportedAt = nil
		clock.now = reportedAt.Add(time.Hour)

		Expect(engineState()).To(Equal(&truck.EngineState{Running: true, Source: truck.EngineFromReport}))
	})

	It("goes by a start Ram confirmed after the report", func() {
		startedAt := reportedAt.Add(2 * time.Minute)
		logEngineCommand(truck.Start, uconnect.CommandSucceeded, startedAt)

		Expect(engineState()).To(Equal(&truck.EngineState{Running: true, At: startedAt, Source: truck.EngineFromCommand}))
	})

	It("times out a confirmed start fifteen minutes after it was done", func() {
		startedAt := reportedAt.Add(2 * time.Minute)
		logEngineCommand(truck.Start, uconnect.CommandSucceeded, startedAt)
		clock.now = startedAt.Add(16 * time.Minute)

		Expect(engineState()).To(Equal(&truck.EngineState{
			Running: false, At: startedAt.Add(15 * time.Minute), Source: truck.EngineTimedOut,
		}))
	})

	It("goes by a stop Ram confirmed after a report that said running", func() {
		ramAPI.status.EngineOn = &running
		stoppedAt := reportedAt.Add(3 * time.Minute)
		logEngineCommand(truck.Stop, uconnect.CommandSucceeded, stoppedAt)

		Expect(engineState()).To(Equal(&truck.EngineState{Running: false, At: stoppedAt, Source: truck.EngineFromCommand}))
	})

	It("goes by a report that came after the last start", func() {
		logEngineCommand(truck.Start, uconnect.CommandSucceeded, reportedAt.Add(-time.Minute))

		Expect(engineState()).To(HaveField("Source", truck.EngineFromReport))
	})

	It("goes by the newest of a start and a stop", func() {
		logEngineCommand(truck.Start, uconnect.CommandSucceeded, reportedAt.Add(time.Minute))
		logEngineCommand(truck.Stop, uconnect.CommandSucceeded, reportedAt.Add(2*time.Minute))

		Expect(engineState()).To(HaveField("Running", BeFalse()))
		Expect(engineState()).To(HaveField("Source", truck.EngineFromCommand))
	})

	It("ignores a start Ram said didn't work", func() {
		logEngineCommand(truck.Start, uconnect.CommandFailed, reportedAt.Add(time.Minute))

		Expect(engineState()).To(HaveField("Source", truck.EngineFromReport))
	})

	It("ignores commands that don't touch the engine", func() {
		logEngineCommand(truck.Lock, uconnect.CommandSucceeded, reportedAt.Add(time.Minute))

		Expect(engineState()).To(HaveField("Source", truck.EngineFromReport))
	})

	It("goes by a confirmed start when the report said nothing about the engine", func() {
		ramAPI.status = uconnect.Status{}
		logEngineCommand(truck.Start, uconnect.CommandSucceeded, reportedAt)

		Expect(engineState()).To(HaveField("Running", BeTrue()))
	})

	It("says nothing when neither the report nor the log does", func() {
		ramAPI.status = uconnect.Status{}

		Expect(engineState()).To(BeNil())
	})

	It("times out an old running report on a truck that keeps no command log", func() {
		ramTruck = truck.New(&fakeKeeper{}, ramAPI, store.NewMemory(), &fakeMapMaker{})
		ramAPI.status.EngineOn = &running

		Expect(engineState()).To(HaveField("Source", truck.EngineTimedOut))
	})
})
