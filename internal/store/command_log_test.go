package store

import (
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/uconnect"
)

// commandLog is the command log both stores keep, so the same specs run on
// each.
type commandLog interface {
	LogCommand(ctx context.Context, vin string, record CommandRecord) error
	FinishCommand(ctx context.Context, vin, commandID string, outcome CommandOutcome) error
	RecentCommands(ctx context.Context, vin string, count int) ([]CommandRecord, error)
}

const fakeLogVIN = "FAKEVIN0000000001"

func fakeCommandRecord(id string, sentAt time.Time) CommandRecord {
	return CommandRecord{
		ID: id, Action: "lock", Sender: "app", SentAt: sentAt,
		Outcome: CommandOutcome{State: uconnect.CommandPending},
	}
}

func commandIDs(records []CommandRecord) []string {
	ids := []string{}
	for _, record := range records {
		ids = append(ids, record.ID)
	}
	return ids
}

func describeCommandLog(name string, open func(ctx context.Context) commandLog) bool {
	return Describe(name+"'s command log", func() {
		var (
			log commandLog
			ctx context.Context
			now time.Time
		)

		BeforeEach(func() {
			ctx = context.Background()
			now = time.Date(2026, 12, 8, 18, 0, 0, 0, time.UTC)
			log = open(ctx)
		})

		It("lists the commands kept, newest first", func() {
			Expect(log.LogCommand(ctx, fakeLogVIN, fakeCommandRecord("fake-older", now.Add(-time.Hour)))).To(Succeed())
			Expect(log.LogCommand(ctx, fakeLogVIN, fakeCommandRecord("fake-newer", now))).To(Succeed())

			records, err := log.RecentCommands(ctx, fakeLogVIN, 10)

			Expect(err).NotTo(HaveOccurred())
			Expect(records).To(Equal([]CommandRecord{
				fakeCommandRecord("fake-newer", now), fakeCommandRecord("fake-older", now.Add(-time.Hour)),
			}))
		})

		It("lists only as many as asked for", func() {
			for minute := range 3 {
				id := fmt.Sprintf("fake-%d", minute)
				Expect(log.LogCommand(ctx, fakeLogVIN, fakeCommandRecord(id, now.Add(time.Duration(minute)*time.Minute)))).To(Succeed())
			}

			records, err := log.RecentCommands(ctx, fakeLogVIN, 2)

			Expect(err).NotTo(HaveOccurred())
			Expect(commandIDs(records)).To(Equal([]string{"fake-2", "fake-1"}))
		})

		It("keeps each truck's commands apart", func() {
			Expect(log.LogCommand(ctx, "FAKEVIN0000000002", fakeCommandRecord("fake-other-truck", now))).To(Succeed())

			Expect(log.RecentCommands(ctx, fakeLogVIN, 10)).To(BeEmpty())
		})

		It("keeps who sent a command", func() {
			scheduled := fakeCommandRecord("fake-start", now)
			scheduled.Action, scheduled.Sender = "start", "schedule"
			Expect(log.LogCommand(ctx, fakeLogVIN, scheduled)).To(Succeed())

			Expect(log.RecentCommands(ctx, fakeLogVIN, 10)).To(Equal([]CommandRecord{scheduled}))
		})

		It("leaves a command kept twice as it was the first time", func() {
			Expect(log.LogCommand(ctx, fakeLogVIN, fakeCommandRecord("fake-lock", now))).To(Succeed())
			Expect(log.LogCommand(ctx, fakeLogVIN, fakeCommandRecord("fake-lock", now.Add(time.Minute)))).To(Succeed())

			Expect(log.RecentCommands(ctx, fakeLogVIN, 10)).To(Equal([]CommandRecord{fakeCommandRecord("fake-lock", now)}))
		})

		It("notes how a command went", func() {
			Expect(log.LogCommand(ctx, fakeLogVIN, fakeCommandRecord("fake-vent", now))).To(Succeed())
			refused := CommandOutcome{State: uconnect.CommandFailed, RamStatus: "ERR_ACV_SOC", At: now.Add(9 * time.Second)}

			Expect(log.FinishCommand(ctx, fakeLogVIN, "fake-vent", refused)).To(Succeed())

			records, err := log.RecentCommands(ctx, fakeLogVIN, 10)
			Expect(err).NotTo(HaveOccurred())
			Expect(records).To(HaveLen(1))
			Expect(records[0].Outcome).To(Equal(refused))
		})

		It("leaves the log alone when told how a command it never kept went", func() {
			Expect(log.FinishCommand(ctx, fakeLogVIN, "fake-unknown", CommandOutcome{State: uconnect.CommandSucceeded})).To(Succeed())

			Expect(log.RecentCommands(ctx, fakeLogVIN, 10)).To(BeEmpty())
		})

		It("lets go of commands more than 90 days older than the newest", func() {
			Expect(log.LogCommand(ctx, fakeLogVIN, fakeCommandRecord("fake-too-old", now.Add(-91*24*time.Hour)))).To(Succeed())
			Expect(log.LogCommand(ctx, fakeLogVIN, fakeCommandRecord("fake-old-enough", now.Add(-89*24*time.Hour)))).To(Succeed())
			Expect(log.LogCommand(ctx, fakeLogVIN, fakeCommandRecord("fake-new", now))).To(Succeed())

			records, err := log.RecentCommands(ctx, fakeLogVIN, 10)

			Expect(err).NotTo(HaveOccurred())
			Expect(commandIDs(records)).To(Equal([]string{"fake-new", "fake-old-enough"}))
		})

		It("keeps at most the newest 500", func() {
			for second := range commandLogSize + 2 {
				id := fmt.Sprintf("fake-%03d", second)
				Expect(log.LogCommand(ctx, fakeLogVIN, fakeCommandRecord(id, now.Add(time.Duration(second)*time.Second)))).To(Succeed())
			}

			records, err := log.RecentCommands(ctx, fakeLogVIN, commandLogSize+10)

			Expect(err).NotTo(HaveOccurred())
			Expect(records).To(HaveLen(commandLogSize))
			Expect(records[0].ID).To(Equal("fake-501"))
			Expect(records[commandLogSize-1].ID).To(Equal("fake-002"))
		})
	})
}

var _ = describeCommandLog("Memory", func(context.Context) commandLog {
	return NewMemory()
})

var _ = describeCommandLog("Postgres", func(ctx context.Context) commandLog {
	return openEmptyCommandLog(ctx)
})

// openEmptyCommandLog opens the test database with the command log emptied
// too.
func openEmptyCommandLog(ctx context.Context) *Postgres {
	postgres := openEmptyPostgres(ctx)
	_, err := postgres.pool.Exec(ctx, `TRUNCATE command_log`)
	Expect(err).NotTo(HaveOccurred())
	return postgres
}

var _ = Describe("The command log, when the database has gone away", func() {
	It("says what it was doing", func() {
		ctx := context.Background()
		postgres := openEmptyCommandLog(ctx)
		postgres.Close()

		_, recentErr := postgres.RecentCommands(ctx, fakeLogVIN, 10)

		Expect(postgres.LogCommand(ctx, fakeLogVIN, fakeCommandRecord("fake-lock", time.Now()))).To(
			MatchError(ContainSubstring("keeping a command")))
		Expect(postgres.FinishCommand(ctx, fakeLogVIN, "fake-lock", CommandOutcome{})).To(
			MatchError(ContainSubstring("noting how a command went")))
		Expect(recentErr).To(MatchError(ContainSubstring("reading the command log")))
		Expect(recentErr).To(MatchError(ErrUnavailable))
	})
})
