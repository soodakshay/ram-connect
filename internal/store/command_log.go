package store

import (
	"context"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"ram-connect/internal/uconnect"
)

// CommandRecord is one command sent from the app or the warm-up schedule,
// kept for the activity list. It never holds a PIN or a token.
type CommandRecord struct {
	ID     string
	Action string
	// Sender is who sent it: "app" or "schedule".
	Sender  string
	SentAt  time.Time
	Outcome CommandOutcome
}

// CommandOutcome is how a command went. It's pending, with no time, until
// Ram says it's done or failed.
type CommandOutcome struct {
	State uconnect.CommandState
	// RamStatus is Ram's word for it: SUCCESS, or a reason like ERR_ACV_SOC.
	RamStatus string
	At        time.Time
}

// The command log keeps 90 days, and at most the newest 500 commands: more
// than anyone scrolls back through.
const (
	commandLogKept = 90 * 24 * time.Hour
	commandLogSize = 500
)

// LogCommand keeps a sent command, and lets go of the ones beyond the log's
// bounds. A command already kept stays as it was.
func (p *Postgres) LogCommand(ctx context.Context, vin string, record CommandRecord) error {
	// The DELETE sees the log as it was before this command, so it keeps one
	// fewer than the limit to leave room for it.
	_, err := p.pool.Exec(ctx, `WITH dropped AS (
			DELETE FROM command_log WHERE vin = $1 AND (sent_at < $2 OR command_id NOT IN (
				SELECT command_id FROM command_log WHERE vin = $1 ORDER BY sent_at DESC LIMIT $3)))
		INSERT INTO command_log (vin, command_id, action, sender, sent_at, state, ram_status)
		VALUES ($1, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (vin, command_id) DO NOTHING`,
		vin, record.SentAt.Add(-commandLogKept), commandLogSize-1,
		record.ID, record.Action, record.Sender, record.SentAt, string(record.Outcome.State), record.Outcome.RamStatus)
	if err != nil {
		return databaseTrouble("keeping a command", err)
	}
	return nil
}

// FinishCommand notes how a kept command went. A command that isn't in the
// log is left alone.
func (p *Postgres) FinishCommand(ctx context.Context, vin, commandID string, outcome CommandOutcome) error {
	_, err := p.pool.Exec(ctx, `UPDATE command_log SET state = $3, ram_status = $4, finished_at = $5
		WHERE vin = $1 AND command_id = $2`,
		vin, commandID, string(outcome.State), outcome.RamStatus, outcome.At)
	if err != nil {
		return databaseTrouble("noting how a command went", err)
	}
	return nil
}

// RecentCommands lists the newest kept commands, newest first.
func (p *Postgres) RecentCommands(ctx context.Context, vin string, count int) ([]CommandRecord, error) {
	// pgx hands a failed query's error to the rows as well, so it's checked
	// once, after collecting them.
	rows, _ := p.pool.Query(ctx, `SELECT command_id, action, sender, sent_at, state, ram_status, finished_at
		FROM command_log WHERE vin = $1 ORDER BY sent_at DESC LIMIT $2`, vin, count)
	records, err := pgx.CollectRows(rows, scanCommandRecord)
	if err != nil {
		return nil, databaseTrouble("reading the command log", err)
	}
	return records, nil
}

func scanCommandRecord(row pgx.CollectableRow) (CommandRecord, error) {
	var (
		record     CommandRecord
		state      string
		finishedAt *time.Time
	)
	err := row.Scan(&record.ID, &record.Action, &record.Sender, &record.SentAt,
		&state, &record.Outcome.RamStatus, &finishedAt)
	record.Outcome.State = uconnect.CommandState(state)
	record.SentAt = record.SentAt.UTC()
	if finishedAt != nil {
		record.Outcome.At = finishedAt.UTC()
	}
	return record, err
}

// LogCommand keeps a sent command, and lets go of the ones beyond the log's
// bounds. A command already kept stays as it was.
func (m *Memory) LogCommand(_ context.Context, vin string, record CommandRecord) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	if m.commands == nil {
		m.commands = map[string][]CommandRecord{}
	}
	if slices.ContainsFunc(m.commands[vin], sameCommand(record.ID)) {
		return nil
	}
	m.commands[vin] = keptCommands(append(m.commands[vin], record), record.SentAt)
	return nil
}

// FinishCommand notes how a kept command went. A command that isn't in the
// log is left alone.
func (m *Memory) FinishCommand(_ context.Context, vin, commandID string, outcome CommandOutcome) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	if index := slices.IndexFunc(m.commands[vin], sameCommand(commandID)); index >= 0 {
		m.commands[vin][index].Outcome = outcome
	}
	return nil
}

// RecentCommands lists the newest kept commands, newest first.
func (m *Memory) RecentCommands(_ context.Context, vin string, count int) ([]CommandRecord, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	newestFirst := slices.Clone(m.commands[vin])
	slices.SortStableFunc(newestFirst, func(a, b CommandRecord) int { return b.SentAt.Compare(a.SentAt) })
	return append([]CommandRecord{}, newestFirst[:min(count, len(newestFirst))]...), nil
}

func sameCommand(commandID string) func(CommandRecord) bool {
	return func(record CommandRecord) bool { return record.ID == commandID }
}

// keptCommands drops the commands more than 90 days older than newest, and
// all but the newest 500.
func keptCommands(records []CommandRecord, newest time.Time) []CommandRecord {
	records = slices.DeleteFunc(records, func(record CommandRecord) bool {
		return record.SentAt.Before(newest.Add(-commandLogKept))
	})
	slices.SortStableFunc(records, func(a, b CommandRecord) int { return a.SentAt.Compare(b.SentAt) })
	return records[max(0, len(records)-commandLogSize):]
}
