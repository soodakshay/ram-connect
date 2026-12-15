package truck

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"ram-connect/internal/uconnect"
)

var (
	// ErrNoVehicle means the Ram account lists no vehicle.
	ErrNoVehicle = errors.New("no vehicle on the ram account")

	// ErrUnknownAction means the action isn't one the app offers.
	ErrUnknownAction = errors.New("unknown action")
)

// Keeper is the signed-in Ram session. *uconnect.SessionKeeper is the real
// one.
type Keeper interface {
	Access(ctx context.Context) (uconnect.Access, error)
	SetPIN(ctx context.Context, pin string) error
	ForgetRejectedPIN(ctx context.Context)
}

// TripStore keeps finished trips. *store.Postgres and *store.Memory are the
// real ones.
type TripStore interface {
	SaveTrip(ctx context.Context, vin string, number int, trip uconnect.Trip) error
	SavedTrip(ctx context.Context, vin string, number int) (uconnect.Trip, bool, error)
	SavedTripsBelow(ctx context.Context, vin string, below, count int) ([]uconnect.Trip, error)
	SavedTripNumbers(ctx context.Context, vin string) ([]int, error)
	SavedTripsSince(ctx context.Context, vin string, since time.Time) ([]uconnect.Trip, error)
}

// RamAPI is Ram's vehicle API. *uconnect.VehicleAPI is the real one.
type RamAPI interface {
	Vehicles(ctx context.Context, access uconnect.Access) ([]uconnect.Vehicle, error)
	Status(ctx context.Context, access uconnect.Access, vin string) (uconnect.Status, error)
	SendCommand(ctx context.Context, access uconnect.Access, vehicle uconnect.Vehicle, command uconnect.Command) (string, error)
	CheckPIN(ctx context.Context, access uconnect.Access, vehicle uconnect.Vehicle, pin string) error
	CommandProgress(ctx context.Context, access uconnect.Access, vin, commandID string) (uconnect.CommandProgress, error)
	VehicleImage(ctx context.Context, access uconnect.Access, vin string, width, height int) (uconnect.Image, error)
	LastTrip(ctx context.Context, access uconnect.Access, vin string) (uconnect.Trip, error)
	Trip(ctx context.Context, access uconnect.Access, vin string, tripNumber int) (uconnect.Trip, error)
}

// The picture's size, enough to stay sharp across the hero card on a
// phone's high-density screen.
const (
	imageWidth  = 1200
	imageHeight = 680
)

// Overview is what the home screen shows. The VIN is shown on it at
// the owner's request (Dec 8); it still never goes in logs or errors.
type Overview struct {
	Name   string          `json:"name"`
	Year   int             `json:"year,omitempty"`
	VIN    string          `json:"vin"`
	Status uconnect.Status `json:"status"`
	// DoorState is the newest word on the locks (door_state.go).
	DoorState *DoorState `json:"doorState,omitempty"`
	// EngineState is the newest word on the engine (engine_state.go).
	EngineState *EngineState `json:"engineState,omitempty"`
}

// Truck is the first vehicle on the signed-in account.
type Truck struct {
	keeper    Keeper
	ramAPI    RamAPI
	tripStore TripStore
	mapMaker  MapMaker

	mutex sync.Mutex
	// The vehicle list rarely changes, so it's read once per account.
	vehicle      uconnect.Vehicle
	vehicleOwner string

	// The picture never changes, so it's downloaded once per vehicle.
	imageMutex sync.Mutex
	image      uconnect.Image
	imageVIN   string

	lastSeen lastSeen

	// Set by WatchBattery (battery.go); nil keeps no readings.
	battery *batteryWatch

	// Set by WatchFuel (fuel.go); nil keeps no fuel readings or fill-ups.
	fuel *fuelWatch

	extras *extrasReader

	// Set by KeepActivity (activity.go); nil keeps no command log.
	activity *activityKeeper

	// Set by KeepPlates (plate.go); nil keeps no plate.
	plates PlateStore

	// Set by KeepTripTags (mileage.go); nil keeps no trip tags.
	tripTags TripTagStore

	// Set by KeepService (service.go); nil keeps no service reminders.
	service *serviceKeeper

	// Set by SyncTrips (trip_sync.go); nil saves no trips.
	tripSync *tripSync

	// Counts wrong PINs (pin.go).
	pins *pinGuard
}

func New(keeper Keeper, ramAPI RamAPI, tripStore TripStore, mapMaker MapMaker) *Truck {
	return &Truck{keeper: keeper, ramAPI: ramAPI, tripStore: tripStore, mapMaker: mapMaker,
		pins: newPINGuard(uconnect.SystemClock{})}
}

// Overview reads the truck's name, VIN and latest status, and remembers
// where the truck is for the map.
func (t *Truck) Overview(ctx context.Context) (Overview, error) {
	access, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return Overview{}, err
	}
	status, err := t.ramAPI.Status(ctx, access, vehicle.VIN)
	if err != nil {
		return Overview{}, err
	}
	t.rememberPlace(vehicle.VIN, status.Location)
	t.recordBattery(ctx, vehicle.VIN, status)
	t.recordFuel(ctx, vehicle.VIN, status)
	commands := t.recentCommands(ctx, vehicle.VIN)
	return Overview{
		Name: vehicle.DisplayName(), Year: vehicle.Year, VIN: vehicle.VIN, Status: status,
		DoorState:   doorState(status, commands),
		EngineState: engineState(status, commands, t.now()),
	}, nil
}

// Send sends the action's command with the saved PIN and returns the ID to
// follow it with. Without a PIN nothing goes to Ram. If Ram turns the PIN
// down, it's forgotten so the same wrong PIN isn't tried again, and it
// counts as a wrong try.
func (t *Truck) Send(ctx context.Context, action Action) (string, error) {
	return t.send(ctx, action, "")
}

// SendWithPIN sends the action's command with a PIN the user just typed.
// It's used for that command only and never saved; a PIN Ram turns down
// leaves the saved one alone.
func (t *Truck) SendWithPIN(ctx context.Context, action Action, pin string) (string, error) {
	if pin == "" {
		return "", uconnect.ErrPINRequired
	}
	return t.send(ctx, action, pin)
}

func (t *Truck) send(ctx context.Context, action Action, typedPIN string) (string, error) {
	command, known := commandsByAction[action]
	if !known {
		return "", fmt.Errorf("%w: %q", ErrUnknownAction, action)
	}
	typed := typedPIN != ""
	if typed && !t.pins.allowsAnotherTry() {
		return "", ErrPINAttempts
	}
	access, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return "", err
	}
	if typed {
		access.PIN = typedPIN
	}
	if access.PIN == "" {
		return "", uconnect.ErrPINRequired
	}

	commandID, err := t.ramAPI.SendCommand(ctx, access, vehicle, command)
	if errors.Is(err, uconnect.ErrPINRejected) {
		t.pins.noteWrongPIN()
		if !typed {
			t.keeper.ForgetRejectedPIN(ctx)
		}
	}
	if err == nil {
		if typed {
			t.pins.noteRightPIN()
		}
		t.noteSent(ctx, vehicle.VIN, action, commandID)
	}
	return commandID, err
}

// CommandProgress says how a sent command is going.
func (t *Truck) CommandProgress(ctx context.Context, commandID string) (uconnect.CommandProgress, error) {
	access, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return uconnect.CommandProgress{}, err
	}
	progress, err := t.ramAPI.CommandProgress(ctx, access, vehicle.VIN, commandID)
	if err == nil {
		t.noteProgress(ctx, vehicle.VIN, commandID, progress)
	}
	return progress, err
}

// LastTrip returns the truck's most recent finished trip.
func (t *Truck) LastTrip(ctx context.Context) (uconnect.Trip, error) {
	access, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return uconnect.Trip{}, err
	}
	if t.tripSync != nil {
		t.tripSync.nudge()
	}
	return t.ramAPI.LastTrip(ctx, access, vehicle.VIN)
}

// Image returns the picture of the truck the official app shows.
func (t *Truck) Image(ctx context.Context) (uconnect.Image, error) {
	access, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return uconnect.Image{}, err
	}

	t.imageMutex.Lock()
	defer t.imageMutex.Unlock()
	if t.imageVIN == vehicle.VIN {
		return t.image, nil
	}
	image, err := t.ramAPI.VehicleImage(ctx, access, vehicle.VIN, imageWidth, imageHeight)
	if err != nil {
		return uconnect.Image{}, err
	}
	t.image = image
	t.imageVIN = vehicle.VIN
	return image, nil
}

// VIN is the account's first vehicle's, for things kept by truck outside
// this package, like receipt scans. Ram is asked only for the vehicle list,
// and only when the account changed.
func (t *Truck) VIN(ctx context.Context) (string, error) {
	_, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return "", err
	}
	return vehicle.VIN, nil
}

func (t *Truck) accessAndVehicle(ctx context.Context) (uconnect.Access, uconnect.Vehicle, error) {
	access, err := t.keeper.Access(ctx)
	if err != nil {
		return uconnect.Access{}, uconnect.Vehicle{}, err
	}
	vehicle, err := t.vehicleFor(ctx, access)
	if err != nil {
		return uconnect.Access{}, uconnect.Vehicle{}, err
	}
	return access, vehicle, nil
}

// vehicleFor returns the account's first vehicle, reading the list only
// when the account changed since last time.
func (t *Truck) vehicleFor(ctx context.Context, access uconnect.Access) (uconnect.Vehicle, error) {
	t.mutex.Lock()
	defer t.mutex.Unlock()

	if t.vehicleOwner == access.UID {
		return t.vehicle, nil
	}
	vehicles, err := t.ramAPI.Vehicles(ctx, access)
	if err != nil {
		return uconnect.Vehicle{}, err
	}
	if len(vehicles) == 0 {
		return uconnect.Vehicle{}, ErrNoVehicle
	}
	t.vehicle = vehicles[0]
	t.vehicleOwner = access.UID
	return t.vehicle, nil
}
