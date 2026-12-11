package truck

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"ram-connect/internal/store"
)

// ErrBadPlate means the plate isn't one a province would issue: 2 to 8
// letters and digits, with at most one space between them.
var ErrBadPlate = errors.New("that isn't a licence plate")

// ErrBadPlateMount means the place asked for the plate isn't on the
// picture, or is turned or sized past what could look right.
var ErrBadPlateMount = errors.New("that isn't a place for the plate")

// ErrPlatesNotKept means nothing was set up to keep the plate.
var ErrPlatesNotKept = errors.New("licence plates aren't kept")

// Personalised plates run from 2 to 8 characters.
const (
	plateShortest = 2
	plateLongest  = 8
)

// How small, large, turned and tilted a placed plate may be. Past these it
// can't look like it's on the truck, or it covers the picture.
const (
	mountNarrowest = 0.03
	mountWidest    = 0.5
	mountMostTurn  = 70.0
	mountMostTilt  = 30.0
)

// PlateStore keeps the truck's licence plate. *store.Postgres and
// *store.Memory are the real ones.
type PlateStore interface {
	SavePlate(ctx context.Context, vin string, plate store.Plate) error
	Plate(ctx context.Context, vin string) (store.Plate, error)
}

// KeepPlates lets the truck remember its licence plate in plates.
func (t *Truck) KeepPlates(plates PlateStore) {
	t.plates = plates
}

// Plate is the truck's licence plate and where it sits on Ram's picture,
// with an empty Plate when none was saved.
func (t *Truck) Plate(ctx context.Context) (store.Plate, error) {
	if t.plates == nil {
		return store.Plate{}, nil
	}
	_, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return store.Plate{}, err
	}
	return t.plates.Plate(ctx, vehicle.VIN)
}

// SetPlate tidies the plate, checks it and where it sits, and keeps both
// with the truck's VIN, returning them as kept. An empty plate forgets
// the one saved and its place; no Mount puts it back to the app's guess.
func (t *Truck) SetPlate(ctx context.Context, plate store.Plate) (store.Plate, error) {
	plate.Plate = tidyPlate(plate.Plate)
	if !isPlate(plate.Plate) {
		return store.Plate{}, ErrBadPlate
	}
	if plate.Plate == "" {
		plate.Mount = nil
	}
	if plate.Mount != nil && !isOnPicture(*plate.Mount) {
		return store.Plate{}, ErrBadPlateMount
	}
	if t.plates == nil {
		return store.Plate{}, ErrPlatesNotKept
	}
	_, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return store.Plate{}, err
	}
	if err := t.plates.SavePlate(ctx, vehicle.VIN, plate); err != nil {
		return store.Plate{}, fmt.Errorf("keeping the plate: %w", err)
	}
	return plate, nil
}

// tidyPlate writes a plate the way it's stamped: capitals, single spaces.
func tidyPlate(plate string) string {
	return strings.Join(strings.Fields(strings.ToUpper(plate)), " ")
}

// isPlate says whether a tidied plate could be real. Empty is allowed: it
// means forget the plate.
func isPlate(plate string) bool {
	if plate == "" {
		return true
	}
	groups := strings.Split(plate, " ")
	characters := strings.ReplaceAll(plate, " ", "")
	return len(groups) <= 2 &&
		len(characters) >= plateShortest && len(characters) <= plateLongest &&
		onlyLettersAndDigits(characters)
}

func onlyLettersAndDigits(characters string) bool {
	for _, character := range characters {
		isLetter := character >= 'A' && character <= 'Z'
		isDigit := character >= '0' && character <= '9'
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

// isOnPicture says whether a plate placed like this would sit on the
// picture, at a size and angle that can still look mounted.
func isOnPicture(mount store.PlateMount) bool {
	return within(mount.X, 0, 1) && within(mount.Y, 0, 1) &&
		within(mount.Width, mountNarrowest, mountWidest) &&
		within(mount.Turn, -mountMostTurn, mountMostTurn) &&
		within(mount.Tilt, -mountMostTilt, mountMostTilt)
}

// within is false for NaN, which compares false with everything.
func within(value, lowest, highest float64) bool {
	return value >= lowest && value <= highest
}
