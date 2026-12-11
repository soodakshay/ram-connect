package truck_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/store"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

type activityClock struct {
	now time.Time
}

func (c *activityClock) Now() time.Time {
	return c.now
}

type fakeNotifications struct {
	notifications []uconnect.Notification
	err           error
	askedVINs     []string
}

func (f *fakeNotifications) Notifications(_ context.Context, _ uconnect.Access, vin string) ([]uconnect.Notification, error) {
	f.askedVINs = append(f.askedVINs, vin)
	return f.notifications, f.err
}

// failingCommandLog is a command log whose database has gone away. It
// notes whether each write's context was still live.
type failingCommandLog struct {
	readErr       error
	writeErr      error
	writesCutOff  []bool
	finishedCalls int
}

func (f *failingCommandLog) LogCommand(ctx context.Context, _ string, _ store.CommandRecord) error {
	f.writesCutOff = append(f.writesCutOff, ctx.Err() != nil)
	return f.writeErr
}

func (f *failingCommandLog) FinishCommand(ctx context.Context, _, _ string, _ store.CommandOutcome) error {
	f.writesCutOff = append(f.writesCutOff, ctx.Err() != nil)
	f.finishedCalls++
	return f.writeErr
}

func (f *failingCommandLog) RecentCommands(context.Context, string, int) ([]store.CommandRecord, error) {
	return nil, f.readErr
}

var _ = Describe("Recent activity", func() {
	const fakeVIN = "FAKEVIN0000000001"

	var (
		keeper        *fakeKeeper
		ramAPI        *fakeRamAPI
		ramTruck      *truck.Truck
		notifications *fakeNotifications
		commandLog    *store.Memory
		clock         *activityClock
		logs          *bytes.Buffer
		ctx           context.Context
		now           time.Time
	)

	BeforeEach(func() {
		now = time.Date(2026, 12, 8, 18, 0, 0, 0, time.UTC)
		keeper = &fakeKeeper{access: uconnect.Access{UID: "fake-uid", PIN: "1234"}}
		ramAPI = &fakeRamAPI{
			vehicles:  []uconnect.Vehicle{{VIN: fakeVIN, Nickname: "Big Red"}},
			commandID: "fake-command-id",
		}
		ramTruck = truck.New(keeper, ramAPI, store.NewMemory(), &fakeMapMaker{})
		notifications = &fakeNotifications{}
		commandLog = store.NewMemory()
		clock = &activityClock{now: now}
		logs = &bytes.Buffer{}
		ramTruck.KeepActivity(notifications, commandLog, clock, slog.New(slog.NewTextHandler(logs, nil)))
		ctx = context.Background()
	})

	keptCommands := func() []store.CommandRecord {
		records, err := commandLog.RecentCommands(ctx, fakeVIN, 10)
		Expect(err).NotTo(HaveOccurred())
		return records
	}

	logCommand := func(record store.CommandRecord) {
		Expect(commandLog.LogCommand(ctx, fakeVIN, record)).To(Succeed())
	}

	sentCommand := func(id string, action truck.Action, sentAt time.Time, outcome store.CommandOutcome) store.CommandRecord {
		return store.CommandRecord{ID: id, Action: string(action), Sender: truck.SenderApp, SentAt: sentAt, Outcome: outcome}
	}

	going := store.CommandOutcome{State: uconnect.CommandPending}

	Describe("keeping the commands sent", func() {
		It("keeps each command Ram takes, with who sent it and when", func() {
			_, err := ramTruck.Send(ctx, truck.Lock)
			Expect(err).NotTo(HaveOccurred())

			Expect(keptCommands()).To(Equal([]store.CommandRecord{sentCommand("fake-command-id", truck.Lock, now, going)}))
		})

		It("keeps that the schedule sent a command", func() {
			_, err := ramTruck.Send(truck.WithSender(ctx, truck.SenderSchedule), truck.Start)
			Expect(err).NotTo(HaveOccurred())

			Expect(keptCommands()).To(HaveLen(1))
			Expect(keptCommands()[0].Sender).To(Equal(truck.SenderSchedule))
		})

		It("keeps nothing when Ram doesn't take the command", func() {
			ramAPI.commandError = errors.New("sending RDL: HTTP 502")

			_, err := ramTruck.Send(ctx, truck.Lock)

			Expect(err).To(HaveOccurred())
			Expect(keptCommands()).To(BeEmpty())
		})

		It("keeps how a command went once Ram says it's done", func() {
			_, _ = ramTruck.Send(ctx, truck.Vent)
			clock.now = now.Add(9 * time.Second)
			ramAPI.commandProgress = uconnect.CommandProgress{State: uconnect.CommandFailed, RamStatus: "ERR_ACV_SOC", Source: "notifications"}

			_, err := ramTruck.CommandProgress(ctx, "fake-command-id")

			Expect(err).NotTo(HaveOccurred())
			Expect(keptCommands()[0].Outcome).To(Equal(store.CommandOutcome{
				State: uconnect.CommandFailed, RamStatus: "ERR_ACV_SOC", At: now.Add(9 * time.Second)}))
		})

		It("leaves a command as going while Ram says it is", func() {
			_, _ = ramTruck.Send(ctx, truck.Lock)
			ramAPI.commandProgress = uconnect.CommandProgress{State: uconnect.CommandPending, RamStatus: "pending", Source: "status"}

			_, err := ramTruck.CommandProgress(ctx, "fake-command-id")

			Expect(err).NotTo(HaveOccurred())
			Expect(keptCommands()[0].Outcome).To(Equal(going))
		})

		It("keeps nothing new when Ram can't be asked how a command went", func() {
			_, _ = ramTruck.Send(ctx, truck.Lock)
			ramAPI.commandProgressError = errors.New("checking on the command: HTTP 502")

			_, err := ramTruck.CommandProgress(ctx, "fake-command-id")

			Expect(err).To(HaveOccurred())
			Expect(keptCommands()[0].Outcome).To(Equal(going))
		})

		It("still writes the command when the browser has stopped waiting", func() {
			cutOffLog := &failingCommandLog{}
			ramTruck.KeepActivity(notifications, cutOffLog, clock, slog.New(slog.NewTextHandler(logs, nil)))
			givenUp, giveUp := context.WithCancel(ctx)
			giveUp()

			_, _ = ramTruck.Send(givenUp, truck.Lock)

			Expect(cutOffLog.writesCutOff).To(Equal([]bool{false}))
		})

		It("still sends the command when the log can't be written, and says so in the server log", func() {
			brokenLog := &failingCommandLog{writeErr: fmt.Errorf("keeping a command: %w", store.ErrUnavailable)}
			ramTruck.KeepActivity(notifications, brokenLog, clock, slog.New(slog.NewTextHandler(logs, nil)))
			ramAPI.commandProgress = uconnect.CommandProgress{State: uconnect.CommandSucceeded, RamStatus: "SUCCESS"}

			commandID, sendErr := ramTruck.Send(ctx, truck.Lock)
			_, progressErr := ramTruck.CommandProgress(ctx, commandID)

			Expect(sendErr).NotTo(HaveOccurred())
			Expect(progressErr).NotTo(HaveOccurred())
			Expect(logs.String()).To(ContainSubstring(`msg="Couldn't keep a command in the activity log"`))
			Expect(logs.String()).To(ContainSubstring("the database is unavailable"))
			Expect(logs.String()).NotTo(ContainSubstring(fakeVIN))
		})

		It("keeps nothing, and lists nothing, without a log", func() {
			plainTruck := truck.New(keeper, ramAPI, store.NewMemory(), &fakeMapMaker{})
			ramAPI.commandProgress = uconnect.CommandProgress{State: uconnect.CommandSucceeded}

			_, sendErr := plainTruck.Send(ctx, truck.Lock)
			_, progressErr := plainTruck.CommandProgress(ctx, "fake-command-id")
			activity, activityErr := plainTruck.Activity(ctx)

			Expect(sendErr).NotTo(HaveOccurred())
			Expect(progressErr).NotTo(HaveOccurred())
			Expect(activityErr).NotTo(HaveOccurred())
			Expect(activity).To(Equal(truck.Activity{Items: []truck.ActivityItem{}}))
		})
	})

	Describe("listing it", func() {
		It("lists the commands sent, newest first, with how each went", func() {
			logCommand(sentCommand("fake-lock", truck.Lock, now.Add(-time.Hour),
				store.CommandOutcome{State: uconnect.CommandSucceeded, RamStatus: "SUCCESS"}))
			logCommand(sentCommand("fake-vent", truck.Vent, now.Add(-30*time.Minute),
				store.CommandOutcome{State: uconnect.CommandFailed, RamStatus: "ERR_ACV_SOC"}))
			logCommand(sentCommand("fake-locate", truck.Locate, now.Add(-20*time.Minute), going))
			logCommand(sentCommand("fake-honk", truck.Honk, now.Add(-time.Minute), going))

			activity, err := ramTruck.Activity(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(activity).To(Equal(truck.Activity{Items: []truck.ActivityItem{
				{Time: now.Add(-time.Minute), Action: truck.Honk, Outcome: truck.OutcomePending, Sender: truck.SenderApp},
				{Time: now.Add(-20 * time.Minute), Action: truck.Locate, Outcome: truck.OutcomeUnknown, Sender: truck.SenderApp},
				{Time: now.Add(-30 * time.Minute), Action: truck.Vent, Outcome: truck.OutcomeFailed, Reason: "ERR_ACV_SOC", Sender: truck.SenderApp},
				{Time: now.Add(-time.Hour), Action: truck.Lock, Outcome: truck.OutcomeSucceeded, Sender: truck.SenderApp},
			}}))
			Expect(notifications.askedVINs).To(Equal([]string{fakeVIN}))
		})

		It("takes a command's outcome from Ram's notification, and keeps it", func() {
			logCommand(sentCommand("fake-lock", truck.Lock, now.Add(-time.Hour), going))
			notifications.notifications = []uconnect.Notification{{
				Time: now.Add(-time.Hour + 2*time.Second), Kind: "S12_RO_DOOR_LOCK_SUCCESS", CommandID: "fake-lock",
				State: uconnect.CommandSucceeded, RamStatus: "SUCCESS",
			}}

			activity, err := ramTruck.Activity(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(activity.Items).To(Equal([]truck.ActivityItem{{
				Time: now.Add(-time.Hour), Action: truck.Lock, Kind: "S12_RO_DOOR_LOCK_SUCCESS",
				Outcome: truck.OutcomeSucceeded, Sender: truck.SenderApp,
			}}))
			Expect(keptCommands()[0].Outcome).To(Equal(store.CommandOutcome{
				State: uconnect.CommandSucceeded, RamStatus: "SUCCESS", At: now}))
		})

		It("goes by the newest notification when Ram sent more than one for a command", func() {
			logCommand(sentCommand("fake-vent", truck.Vent, now.Add(-time.Hour), going))
			notifications.notifications = []uconnect.Notification{
				{Time: now.Add(-50 * time.Minute), Kind: "S12_RO_ACV_FAILED_SOC", CommandID: "fake-vent",
					State: uconnect.CommandFailed, RamStatus: "ERR_ACV_SOC"},
				{Time: now.Add(-59 * time.Minute), Kind: "FAKE_RECEIVED", CommandID: "fake-vent",
					State: uconnect.CommandPending, RamStatus: "QUEUED"},
			}

			activity, err := ramTruck.Activity(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(activity.Items).To(HaveLen(1))
			Expect(activity.Items[0].Outcome).To(Equal(truck.OutcomeFailed))
			Expect(activity.Items[0].Reason).To(Equal("ERR_ACV_SOC"))
		})

		It("doesn't write an outcome the log already has", func() {
			countingLog := &failingCommandLog{}
			ramTruck.KeepActivity(notifications, countingLog, clock, slog.New(slog.NewTextHandler(logs, nil)))
			notifications.notifications = []uconnect.Notification{{CommandID: "fake-lock", State: uconnect.CommandSucceeded}}

			_, err := ramTruck.Activity(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(countingLog.finishedCalls).To(BeZero())
		})

		It("lists the results of commands sent elsewhere since the log began as Ram's app's", func() {
			logCommand(sentCommand("fake-lock", truck.Lock, now.Add(-2*time.Hour),
				store.CommandOutcome{State: uconnect.CommandSucceeded}))
			notifications.notifications = []uconnect.Notification{
				{Time: now.Add(-time.Hour), Kind: "S12_RO_DOOR_UNLOCK_SUCCESS", CommandID: "fake-ram-app-unlock",
					State: uconnect.CommandSucceeded, RamStatus: "SUCCESS"},
				{Time: now.Add(-3 * time.Hour), Kind: "S12_RO_ACV_FAILED_SOC", CommandID: "fake-before-the-log",
					State: uconnect.CommandFailed, RamStatus: "ERR_ACV_SOC"},
			}

			activity, err := ramTruck.Activity(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(activity.Items).To(Equal([]truck.ActivityItem{
				{Time: now.Add(-time.Hour), Action: truck.Unlock, Kind: "S12_RO_DOOR_UNLOCK_SUCCESS",
					Outcome: truck.OutcomeSucceeded, Sender: truck.SenderRamApp},
				{Time: now.Add(-2 * time.Hour), Action: truck.Lock, Outcome: truck.OutcomeSucceeded, Sender: truck.SenderApp},
				{Time: now.Add(-3 * time.Hour), Action: truck.Vent, Kind: "S12_RO_ACV_FAILED_SOC",
					Outcome: truck.OutcomeFailed, Reason: "ERR_ACV_SOC"},
			}))
		})

		It("can't tell who sent a command when nothing has been sent from here", func() {
			notifications.notifications = []uconnect.Notification{{Time: now.Add(-time.Minute), Kind: "S12_RO_DOOR_LOCK_SUCCESS",
				CommandID: "fake-lock", State: uconnect.CommandSucceeded, RamStatus: "SUCCESS"}}

			activity, err := ramTruck.Activity(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(activity.Items[0].Sender).To(BeEmpty())
		})

		It("lists Ram's notes about the truck as notes, and kinds it doesn't know without an action", func() {
			notifications.notifications = []uconnect.Notification{
				{Time: now.Add(-time.Minute), Kind: "FAKE_TRUCK_NOTE"},
				{Time: now.Add(-2 * time.Minute), Kind: "S12_RO_FAKE_NEW_COMMAND_SUCCESS", CommandID: "fake-new",
					State: uconnect.CommandSucceeded, RamStatus: "SUCCESS"},
				{Time: now.Add(-3 * time.Minute), Kind: "S12_RO_FAKE_SLOW_COMMAND", CommandID: "fake-slow",
					State: uconnect.CommandPending, RamStatus: "QUEUED"},
			}

			activity, err := ramTruck.Activity(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(activity.Items).To(Equal([]truck.ActivityItem{
				{Time: now.Add(-time.Minute), Kind: "FAKE_TRUCK_NOTE", Outcome: truck.OutcomeNote},
				{Time: now.Add(-2 * time.Minute), Kind: "S12_RO_FAKE_NEW_COMMAND_SUCCESS", Outcome: truck.OutcomeSucceeded},
				{Time: now.Add(-3 * time.Minute), Kind: "S12_RO_FAKE_SLOW_COMMAND", Outcome: truck.OutcomePending},
			}))
		})

		It("lists at most 200", func() {
			for minute := range 210 {
				id := fmt.Sprintf("fake-note-%d", minute)
				notifications.notifications = append(notifications.notifications, uconnect.Notification{
					Time: now.Add(-time.Duration(minute) * time.Minute), Kind: "FAKE_TRUCK_NOTE", CommandID: id})
			}

			activity, err := ramTruck.Activity(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(activity.Items).To(HaveLen(200))
			Expect(activity.Items[199].Time).To(Equal(now.Add(-199 * time.Minute)))
		})

		It("still lists the commands sent when Ram's notifications can't be read", func() {
			logCommand(sentCommand("fake-lock", truck.Lock, now.Add(-time.Hour), going))
			notifications.err = errors.New("reading the notifications: HTTP 502")

			activity, err := ramTruck.Activity(ctx)

			Expect(err).NotTo(HaveOccurred())
			Expect(activity.Items).To(HaveLen(1))
			Expect(activity.RamMissing).To(BeTrue())
			Expect(activity.MissingBecause).To(MatchError("reading the notifications: HTTP 502"))
		})

		It("fails when the log can't be read", func() {
			ramTruck.KeepActivity(notifications, &failingCommandLog{readErr: store.ErrUnavailable}, clock,
				slog.New(slog.NewTextHandler(logs, nil)))

			_, err := ramTruck.Activity(ctx)

			Expect(err).To(MatchError(store.ErrUnavailable))
		})

		It("fails when the truck can't be found", func() {
			keeper.accessError = uconnect.ErrSignedOut

			_, err := ramTruck.Activity(ctx)

			Expect(err).To(MatchError(uconnect.ErrSignedOut))
		})
	})
})
