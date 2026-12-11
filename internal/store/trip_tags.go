package store

import (
	"context"
	"maps"

	"github.com/jackc/pgx/v5"
)

// TripTag is the owner's own word on a trip for the mileage log: its purpose
// ("work", "personal", or "" for not said) and a short note.
type TripTag struct {
	Purpose string `json:"purpose"`
	Note    string `json:"note,omitempty"`
}

// isEmpty says there's nothing to keep.
func (tag TripTag) isEmpty() bool {
	return tag.Purpose == "" && tag.Note == ""
}

// tripTagPurpose binds the note's sealing to trip tags, so a note can't be
// opened as a trip or a session, or one of those as a note.
var tripTagPurpose = []byte("ram-connect trip tag v1")

// SaveTripTag keeps the tag on a trip, sealing its note. An empty tag
// forgets it.
func (p *Postgres) SaveTripTag(ctx context.Context, vin string, number int, tag TripTag) error {
	var err error
	if tag.isEmpty() {
		_, err = p.pool.Exec(ctx, `DELETE FROM trip_tags WHERE vin = $1 AND number = $2`, vin, number)
	} else {
		_, err = p.pool.Exec(ctx, `INSERT INTO trip_tags (vin, number, purpose, sealed_note) VALUES ($1, $2, $3, $4)
			ON CONFLICT (vin, number) DO UPDATE SET purpose = EXCLUDED.purpose,
				sealed_note = EXCLUDED.sealed_note, set_at = now()`,
			vin, number, tag.Purpose, p.sealedNote(tag.Note))
	}
	if err != nil {
		return databaseTrouble("saving a trip's tag", err)
	}
	return nil
}

// sealedNote is nil for no note, so an empty one isn't sealed at all.
func (p *Postgres) sealedNote(note string) []byte {
	if note == "" {
		return nil
	}
	return p.sealer.seal(tripTagPurpose, []byte(note))
}

// TripTags returns the truck's tagged trips by trip number. A note that
// won't open (another key, or changed) is dropped and the tag kept.
func (p *Postgres) TripTags(ctx context.Context, vin string) (map[int]TripTag, error) {
	// pgx hands a failed query's error to the rows as well, so it's checked
	// once, after collecting them.
	rows, _ := p.pool.Query(ctx, `SELECT number, purpose, sealed_note FROM trip_tags WHERE vin = $1`, vin)
	saved, err := pgx.CollectRows(rows, pgx.RowToStructByPos[savedTripTag])
	if err != nil {
		return nil, databaseTrouble("reading the trips' tags", err)
	}
	tags := map[int]TripTag{}
	for _, row := range saved {
		tags[row.Number] = TripTag{Purpose: row.Purpose, Note: p.openNote(row.SealedNote)}
	}
	return tags, nil
}

// savedTripTag is one row of trip_tags as read.
type savedTripTag struct {
	Number     int
	Purpose    string
	SealedNote []byte
}

func (p *Postgres) openNote(sealedNote []byte) string {
	if sealedNote == nil {
		return ""
	}
	note, err := p.sealer.open(tripTagPurpose, sealedNote)
	if err != nil {
		return ""
	}
	return string(note)
}

func (m *Memory) SaveTripTag(_ context.Context, vin string, number int, tag TripTag) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	if m.tripTags == nil {
		m.tripTags = map[string]map[int]TripTag{}
	}
	if tag.isEmpty() {
		delete(m.tripTags[vin], number)
		return nil
	}
	if m.tripTags[vin] == nil {
		m.tripTags[vin] = map[int]TripTag{}
	}
	m.tripTags[vin][number] = tag
	return nil
}

func (m *Memory) TripTags(_ context.Context, vin string) (map[int]TripTag, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	tags := maps.Clone(m.tripTags[vin])
	if tags == nil {
		tags = map[int]TripTag{}
	}
	return tags, nil
}
