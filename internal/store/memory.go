package store

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"ram-connect/internal/uconnect"
)

// Memory keeps the same things as Postgres, in memory only, so everything
// is gone after a restart.
type Memory struct {
	mutex   sync.Mutex
	devices map[string]time.Time
	session *uconnect.SavedSession
	trips   map[string]map[int]uconnect.Trip

	// Made on the first save (battery.go).
	batteryReadings map[string][]BatteryReading

	// Made on the first command kept (command_log.go). Newest last.
	commands map[string][]CommandRecord

	// The warm-up plan (warmup.go).
	warmup warmupMemory

	// Made on the first plate saved (plate.go), by VIN.
	plates map[string]Plate
	// Made on the first passkey saved (passkeys.go), by credential ID.
	passkeys map[string]Passkey
	// Made on the first trip tagged (trip_tags.go), by VIN then trip number.
	tripTags map[string]map[int]TripTag
	// Made on first use (fuel.go), by VIN.
	fuel map[string]*fuelMemory
	// Made on first use (service.go), by VIN. Items and records take IDs
	// from one counter; nothing compares an item's ID with a record's.
	service       map[string]*serviceMemory
	lastServiceID int64
	// Receipt scans (receipts.go), oldest first.
	receiptScans      []keptReceiptScan
	lastReceiptScanID int64
}

func NewMemory() *Memory {
	return &Memory{
		devices:  map[string]time.Time{},
		trips:    map[string]map[int]uconnect.Trip{},
		passkeys: map[string]Passkey{},
	}
}

func (m *Memory) AddDevice(_ context.Context, tokenHash []byte, expiresAt time.Time) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	m.devices[string(tokenHash)] = expiresAt
	return nil
}

func (m *Memory) HasDevice(_ context.Context, tokenHash []byte, now time.Time) (bool, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	expiresAt, known := m.devices[string(tokenHash)]
	return known && expiresAt.After(now), nil
}

func (m *Memory) ForgetDevices(context.Context) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	clear(m.devices)
	return nil
}

func (m *Memory) SaveSession(_ context.Context, saved uconnect.SavedSession) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	m.session = &saved
	return nil
}

func (m *Memory) LoadSession(context.Context) (uconnect.SavedSession, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	if m.session == nil {
		return uconnect.SavedSession{}, uconnect.ErrNoSavedSession
	}
	return *m.session, nil
}

func (m *Memory) DeleteSession(context.Context) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	m.session = nil
	return nil
}

func (m *Memory) SaveTrip(_ context.Context, vin string, number int, trip uconnect.Trip) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	if m.trips[vin] == nil {
		m.trips[vin] = map[int]uconnect.Trip{}
	}
	m.trips[vin][number] = trip
	return nil
}

func (m *Memory) SavedTrip(_ context.Context, vin string, number int) (uconnect.Trip, bool, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	trip, saved := m.trips[vin][number]
	return trip, saved, nil
}

func (m *Memory) SavedTripsBelow(_ context.Context, vin string, below, count int) ([]uconnect.Trip, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	numbers := slices.DeleteFunc(m.tripNumbers(vin), func(number int) bool { return below != 0 && number >= below })
	trips := []uconnect.Trip{}
	for _, number := range numbers[:min(count, len(numbers))] {
		trips = append(trips, m.trips[vin][number])
	}
	return trips, nil
}

func (m *Memory) SavedTripNumbers(_ context.Context, vin string) ([]int, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	return m.tripNumbers(vin), nil
}

// tripNumbers are the saved trips' numbers, highest first. The caller holds
// the lock.
func (m *Memory) tripNumbers(vin string) []int {
	numbers := make([]int, 0, len(m.trips[vin]))
	for number := range m.trips[vin] {
		numbers = append(numbers, number)
	}
	slices.SortFunc(numbers, func(a, b int) int { return cmp.Compare(b, a) })
	return numbers
}
