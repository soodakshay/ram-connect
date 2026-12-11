package truck

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"ram-connect/internal/store"
	"ram-connect/internal/uconnect"
)

// NotificationsAPI reads the truck's notifications from Ram.
// *uconnect.VehicleAPI is the real one.
type NotificationsAPI interface {
	Notifications(ctx context.Context, access uconnect.Access, vin string) ([]uconnect.Notification, error)
}

// CommandLog keeps the commands sent from the app and the schedule.
// *store.Postgres and *store.Memory are the real ones.
type CommandLog interface {
	LogCommand(ctx context.Context, vin string, record store.CommandRecord) error
	FinishCommand(ctx context.Context, vin, commandID string, outcome store.CommandOutcome) error
	RecentCommands(ctx context.Context, vin string, count int) ([]store.CommandRecord, error)
}

// The activity list shows this many entries at most.
const activityLength = 200

// A command Ram hasn't finished counts as still going for this long. The
// app gives up after 90 seconds; Ram's notification can come later, but
// not this much later.
const stillGoingFor = 10 * time.Minute

// Writing to the log gets this long, even when the request that caused it
// is gone.
const commandLogTimeout = 5 * time.Second

// How an entry in the activity list went.
const (
	OutcomeSucceeded = "succeeded"
	OutcomeFailed    = "failed"
	OutcomePending   = "pending"
	// OutcomeUnknown is a command Ram never said anything final about.
	OutcomeUnknown = "unknown"
	// OutcomeNote is a notification that isn't a command's result.
	OutcomeNote = "note"
)

// SenderRamApp marks a command result in Ram's notifications that wasn't
// sent from here, so most likely from Ram's own app.
const SenderRamApp = "ram_app"

// The kinds of notification Ram has been seen to send for the app's
// actions, without their _SUCCESS or _FAILED... ending (Dec 8). Others
// show as they are until they're learned.
var actionsByKind = map[string]Action{
	"S12_RO_DOOR_LOCK":   Lock,
	"S12_RO_DOOR_UNLOCK": Unlock,
	"S12_RO_ACV":         Vent,
}

// Activity is the recent activity list: the commands sent from here, and
// the truck's notifications from Ram, newest first.
type Activity struct {
	Items []ActivityItem `json:"items"`
	// RamMissing says Ram's notifications couldn't be read, so only the
	// commands sent from here are listed, and MissingBecause says why.
	RamMissing     bool  `json:"ramMissing"`
	MissingBecause error `json:"-"`
}

// ActivityItem is one entry in the activity list.
type ActivityItem struct {
	Time time.Time `json:"time"`
	// Action is the app's name for what was asked, when it's known.
	Action Action `json:"action,omitempty"`
	// Kind is Ram's name for what happened, like S12_RO_DOOR_LOCK_SUCCESS.
	Kind    string `json:"kind,omitempty"`
	Outcome string `json:"outcome"`
	// Reason is Ram's word for a failure, like ERR_ACV_SOC.
	Reason string `json:"reason,omitempty"`
	// Sender is "app", "schedule", "ram_app", or "" when it isn't known.
	Sender string `json:"sender,omitempty"`
}

type activityKeeper struct {
	notifications NotificationsAPI
	log           CommandLog
	clock         uconnect.Clock
	logger        *slog.Logger
}

// KeepActivity keeps every command sent in log, and lists them with the
// truck's notifications for Activity. Without it nothing is kept and the
// list is empty.
func (t *Truck) KeepActivity(notifications NotificationsAPI, log CommandLog, clock uconnect.Clock, logger *slog.Logger) {
	t.activity = &activityKeeper{notifications: notifications, log: log, clock: clock, logger: logger}
}

// Activity lists the commands sent from here and the truck's notifications.
// If Ram's notifications can't be read, the commands are still listed.
func (t *Truck) Activity(ctx context.Context) (Activity, error) {
	if t.activity == nil {
		return Activity{Items: []ActivityItem{}}, nil
	}
	access, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return Activity{}, err
	}
	records, err := t.activity.log.RecentCommands(ctx, vehicle.VIN, activityLength)
	if err != nil {
		return Activity{}, err
	}
	notifications, ramErr := t.activity.notifications.Notifications(ctx, access, vehicle.VIN)
	t.activity.learnOutcomes(ctx, vehicle.VIN, records, notifications)
	items := listActivity(records, notifications, t.activity.clock.Now())
	return Activity{Items: items, RamMissing: ramErr != nil, MissingBecause: ramErr}, nil
}

// noteSent keeps a command Ram just took.
func (t *Truck) noteSent(ctx context.Context, vin string, action Action, commandID string) {
	if t.activity == nil {
		return
	}
	record := store.CommandRecord{
		ID: commandID, Action: string(action), Sender: SenderOf(ctx), SentAt: t.activity.clock.Now(),
		Outcome: store.CommandOutcome{State: uconnect.CommandPending},
	}
	t.activity.keep(ctx, func(ctx context.Context) error {
		return t.activity.log.LogCommand(ctx, vin, record)
	})
}

// noteProgress keeps how a command went, once Ram says it's done.
func (t *Truck) noteProgress(ctx context.Context, vin, commandID string, progress uconnect.CommandProgress) {
	if t.activity == nil || progress.State == uconnect.CommandPending {
		return
	}
	t.activity.finish(ctx, vin, commandID, progress.State, progress.RamStatus)
}

// learnOutcomes keeps the outcomes Ram's notifications give for commands
// the log still has as going, so they're known even after Ram lets the
// notifications go.
func (a *activityKeeper) learnOutcomes(ctx context.Context, vin string, records []store.CommandRecord, notifications []uconnect.Notification) {
	notes := notesByCommand(notifications)
	for _, record := range records {
		note, found := notes[record.ID]
		if found && isFinal(note.State) && !isFinal(record.Outcome.State) {
			a.finish(ctx, vin, record.ID, note.State, note.RamStatus)
		}
	}
}

func (a *activityKeeper) finish(ctx context.Context, vin, commandID string, state uconnect.CommandState, ramStatus string) {
	outcome := store.CommandOutcome{State: state, RamStatus: ramStatus, At: a.clock.Now()}
	a.keep(ctx, func(ctx context.Context) error {
		return a.log.FinishCommand(ctx, vin, commandID, outcome)
	})
}

// keep writes to the log. The command went to the truck whether or not
// the browser waits for the answer, so a request it gave up on still gets
// written. Trouble is only logged: the command itself went fine.
func (a *activityKeeper) keep(ctx context.Context, write func(ctx context.Context) error) {
	writeCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), commandLogTimeout)
	defer stop()
	if err := write(writeCtx); err != nil {
		a.logger.Warn("Couldn't keep a command in the activity log", "error", err)
	}
}

// listActivity puts the log and Ram's notifications in one list, newest
// first. A notification that's a logged command's result goes with it,
// rather than being listed again.
func listActivity(records []store.CommandRecord, notifications []uconnect.Notification, now time.Time) []ActivityItem {
	notes := notesByCommand(notifications)
	items := make([]ActivityItem, 0, len(records)+len(notifications))
	logged := map[string]bool{}
	for _, record := range records {
		items = append(items, commandItem(record, notes[record.ID], now))
		logged[record.ID] = true
	}
	loggingSince := oldestSent(records)
	for _, note := range notifications {
		if note.CommandID == "" || !logged[note.CommandID] {
			items = append(items, noteItem(note, loggingSince, now))
		}
	}
	slices.SortStableFunc(items, func(a, b ActivityItem) int { return b.Time.Compare(a.Time) })
	return items[:min(len(items), activityLength)]
}

// notesByCommand finds each command's newest notification. Ram sends them
// newest first.
func notesByCommand(notifications []uconnect.Notification) map[string]uconnect.Notification {
	notes := map[string]uconnect.Notification{}
	for _, note := range notifications {
		if _, seen := notes[note.CommandID]; note.CommandID != "" && !seen {
			notes[note.CommandID] = note
		}
	}
	return notes
}

func commandItem(record store.CommandRecord, note uconnect.Notification, now time.Time) ActivityItem {
	state, ramStatus := record.Outcome.State, record.Outcome.RamStatus
	if !isFinal(state) && isFinal(note.State) {
		state, ramStatus = note.State, note.RamStatus
	}
	item := ActivityItem{Time: record.SentAt, Action: Action(record.Action), Kind: note.Kind, Sender: record.Sender}
	item.Outcome, item.Reason = outcomeOf(state, ramStatus, record.SentAt, now)
	return item
}

func noteItem(note uconnect.Notification, loggingSince, now time.Time) ActivityItem {
	item := ActivityItem{Time: note.Time, Action: actionForKind(note.Kind), Kind: note.Kind}
	if note.State == "" {
		item.Outcome = OutcomeNote
		return item
	}
	item.Outcome, item.Reason = outcomeOf(note.State, note.RamStatus, note.Time, now)
	item.Sender = senderOfNote(note, loggingSince)
	return item
}

// outcomeOf says how a command went, with Ram's reason when it failed.
func outcomeOf(state uconnect.CommandState, ramStatus string, sentAt, now time.Time) (string, string) {
	switch {
	case state == uconnect.CommandSucceeded:
		return OutcomeSucceeded, ""
	case state == uconnect.CommandFailed:
		return OutcomeFailed, ramStatus
	case now.Sub(sentAt) < stillGoingFor:
		return OutcomePending, ""
	default:
		return OutcomeUnknown, ""
	}
}

// senderOfNote is Ram's app for a command result the log would have kept
// if it had been sent from here. Before the log's oldest command, who
// sent it can't be told.
func senderOfNote(note uconnect.Notification, loggingSince time.Time) string {
	if loggingSince.IsZero() || note.Time.Before(loggingSince) {
		return ""
	}
	return SenderRamApp
}

func oldestSent(records []store.CommandRecord) time.Time {
	if len(records) == 0 {
		return time.Time{}
	}
	oldest := slices.MinFunc(records, func(a, b store.CommandRecord) int { return a.SentAt.Compare(b.SentAt) })
	return oldest.SentAt
}

func actionForKind(kind string) Action {
	for kindStart, action := range actionsByKind {
		if strings.HasPrefix(kind, kindStart+"_") {
			return action
		}
	}
	return ""
}

func isFinal(state uconnect.CommandState) bool {
	return state == uconnect.CommandSucceeded || state == uconnect.CommandFailed
}
