package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// Plate is the truck's licence plate and, once someone has placed it,
// where it sits on Ram's picture of the truck.
type Plate struct {
	Plate string      `json:"plate"`
	Mount *PlateMount `json:"mount"`
}

// PlateMount is where the plate sits on the picture: its centre and width
// as fractions of the picture, and how far it's turned away (around its
// upright) and tilted (in the picture's plane), in degrees.
type PlateMount struct {
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	Width float64 `json:"width"`
	Turn  float64 `json:"turn"`
	Tilt  float64 `json:"tilt"`
}

// SavePlate keeps the truck's licence plate and where it sits. An empty
// plate forgets both.
func (p *Postgres) SavePlate(ctx context.Context, vin string, plate Plate) error {
	var err error
	if plate.Plate == "" {
		_, err = p.pool.Exec(ctx, `DELETE FROM plates WHERE vin = $1`, vin)
	} else {
		err = p.upsertPlate(ctx, vin, plate)
	}
	if err != nil {
		return databaseTrouble("saving the plate", err)
	}
	return nil
}

func (p *Postgres) upsertPlate(ctx context.Context, vin string, plate Plate) error {
	var x, y, width, turn, tilt *float64
	if mount := plate.Mount; mount != nil {
		x, y, width, turn, tilt = &mount.X, &mount.Y, &mount.Width, &mount.Turn, &mount.Tilt
	}
	_, err := p.pool.Exec(ctx, `INSERT INTO plates (vin, plate, mount_x, mount_y, mount_width, mount_turn, mount_tilt)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (vin) DO UPDATE SET plate = EXCLUDED.plate,
			mount_x = EXCLUDED.mount_x, mount_y = EXCLUDED.mount_y, mount_width = EXCLUDED.mount_width,
			mount_turn = EXCLUDED.mount_turn, mount_tilt = EXCLUDED.mount_tilt, set_at = now()`,
		vin, plate.Plate, x, y, width, turn, tilt)
	return err
}

// Plate is the truck's licence plate, with an empty Plate when none was
// saved and no Mount when it was never placed.
func (p *Postgres) Plate(ctx context.Context, vin string) (Plate, error) {
	var plate Plate
	var x, y, width, turn, tilt *float64
	err := p.pool.QueryRow(ctx, `SELECT plate, mount_x, mount_y, mount_width, mount_turn, mount_tilt
		FROM plates WHERE vin = $1`, vin).Scan(&plate.Plate, &x, &y, &width, &turn, &tilt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Plate{}, nil
	}
	if err != nil {
		return Plate{}, databaseTrouble("reading the plate", err)
	}
	// The table keeps all five or none, so x stands for the rest.
	if x != nil {
		plate.Mount = &PlateMount{X: *x, Y: *y, Width: *width, Turn: *turn, Tilt: *tilt}
	}
	return plate, nil
}

func (m *Memory) SavePlate(_ context.Context, vin string, plate Plate) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	if m.plates == nil {
		m.plates = map[string]Plate{}
	}
	if plate.Plate == "" {
		delete(m.plates, vin)
		return nil
	}
	m.plates[vin] = copyPlate(plate)
	return nil
}

func (m *Memory) Plate(_ context.Context, vin string) (Plate, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	return copyPlate(m.plates[vin]), nil
}

// copyPlate keeps the memory store's plate apart from the caller's, as
// Postgres would.
func copyPlate(plate Plate) Plate {
	if plate.Mount != nil {
		mount := *plate.Mount
		plate.Mount = &mount
	}
	return plate
}
