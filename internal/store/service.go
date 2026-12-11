package store

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// ServiceItem is something the owner wants reminding of, like an oil change,
// and how often: every IntervalKm, every IntervalMonths, or whichever comes
// first. Either can be missing. Kind is one of the built-in kinds or
// "custom"; only custom ones are added by hand.
type ServiceItem struct {
	ID             int64    `json:"id"`
	Kind           string   `json:"kind"`
	Name           string   `json:"name"`
	IntervalKm     *float64 `json:"intervalKm"`
	IntervalMonths *int     `json:"intervalMonths"`
	Enabled        bool     `json:"enabled"`
}

// ServiceRecord is one time an item was done: the day (midnight UTC, as a
// calendar date), the odometer when known, and a short note.
type ServiceRecord struct {
	ID       int64
	ItemID   int64
	Date     time.Time
	Odometer *float64
	Note     string
}

// serviceNotePurpose binds the note's sealing to service records, so a
// note can't be opened as a trip, a trip tag or a session.
var serviceNotePurpose = []byte("ram-connect service note v1")

// AddDefaultServiceItems adds each built-in item the truck doesn't have
// yet. One the truck already has, even turned off, is left as it is.
func (p *Postgres) AddDefaultServiceItems(ctx context.Context, vin string, defaults []ServiceItem) error {
	for _, item := range defaults {
		_, err := p.pool.Exec(ctx, `INSERT INTO service_items (vin, kind, name, interval_km, interval_months, enabled)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (vin, kind) WHERE kind <> 'custom' DO NOTHING`,
			vin, item.Kind, item.Name, item.IntervalKm, item.IntervalMonths, item.Enabled)
		if err != nil {
			return databaseTrouble("adding the usual service items", err)
		}
	}
	return nil
}

// AddServiceItem keeps a new item and returns it with its ID.
func (p *Postgres) AddServiceItem(ctx context.Context, vin string, item ServiceItem) (ServiceItem, error) {
	err := p.pool.QueryRow(ctx, `INSERT INTO service_items (vin, kind, name, interval_km, interval_months, enabled)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
		vin, item.Kind, item.Name, item.IntervalKm, item.IntervalMonths, item.Enabled).Scan(&item.ID)
	if err != nil {
		return ServiceItem{}, databaseTrouble("adding a service item", err)
	}
	return item, nil
}

// ServiceItems returns the truck's items in the order they were added.
func (p *Postgres) ServiceItems(ctx context.Context, vin string) ([]ServiceItem, error) {
	rows, _ := p.pool.Query(ctx, `SELECT id, kind, name, interval_km, interval_months, enabled
		FROM service_items WHERE vin = $1 ORDER BY id`, vin)
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ServiceItem])
	if err != nil {
		return nil, databaseTrouble("reading the service items", err)
	}
	return items, nil
}

// UpdateServiceItem changes an item's name, intervals and whether it's on,
// and returns it as kept. Its kind stays. It says whether the truck had
// such an item.
func (p *Postgres) UpdateServiceItem(ctx context.Context, vin string, item ServiceItem) (ServiceItem, bool, error) {
	err := p.pool.QueryRow(ctx, `UPDATE service_items
		SET name = $3, interval_km = $4, interval_months = $5, enabled = $6
		WHERE vin = $1 AND id = $2 RETURNING kind`,
		vin, item.ID, item.Name, item.IntervalKm, item.IntervalMonths, item.Enabled).Scan(&item.Kind)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ServiceItem{}, false, nil
	case err != nil:
		return ServiceItem{}, false, databaseTrouble("changing a service item", err)
	}
	return item, true, nil
}

// AddServiceRecord keeps a time an item was done, sealing its note, and
// returns it with its ID. It says whether the truck had such an item.
func (p *Postgres) AddServiceRecord(ctx context.Context, vin string, record ServiceRecord) (ServiceRecord, bool, error) {
	err := p.pool.QueryRow(ctx, `INSERT INTO service_records (item_id, done_on, odometer, sealed_note)
		SELECT id, $3, $4, $5 FROM service_items WHERE vin = $1 AND id = $2
		RETURNING id`,
		vin, record.ItemID, record.Date, record.Odometer, p.sealedServiceNote(record.Note)).Scan(&record.ID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ServiceRecord{}, false, nil
	case err != nil:
		return ServiceRecord{}, false, databaseTrouble("keeping a service", err)
	}
	return record, true, nil
}

// ServiceRecords returns every time any of the truck's items was done,
// oldest first. A note that won't open (another key, or changed) is
// dropped and the record kept.
func (p *Postgres) ServiceRecords(ctx context.Context, vin string) ([]ServiceRecord, error) {
	rows, _ := p.pool.Query(ctx, `SELECT records.id, records.item_id, records.done_on, records.odometer,
			records.sealed_note
		FROM service_records records JOIN service_items items ON items.id = records.item_id
		WHERE items.vin = $1 ORDER BY records.done_on, records.id`, vin)
	saved, err := pgx.CollectRows(rows, pgx.RowToStructByPos[savedServiceRecord])
	if err != nil {
		return nil, databaseTrouble("reading the services", err)
	}
	records := []ServiceRecord{}
	for _, row := range saved {
		records = append(records, ServiceRecord{
			ID: row.ID, ItemID: row.ItemID, Date: row.DoneOn.UTC(), Odometer: row.Odometer,
			Note: p.openServiceNote(row.SealedNote),
		})
	}
	return records, nil
}

// savedServiceRecord is one row of service_records as read.
type savedServiceRecord struct {
	ID         int64
	ItemID     int64
	DoneOn     time.Time
	Odometer   *float64
	SealedNote []byte
}

// DeleteServiceRecord forgets a time an item was done, for one kept by
// mistake. It says whether the truck had such a record.
func (p *Postgres) DeleteServiceRecord(ctx context.Context, vin string, recordID int64) (bool, error) {
	deleted, err := p.pool.Exec(ctx, `DELETE FROM service_records records USING service_items items
		WHERE records.item_id = items.id AND items.vin = $1 AND records.id = $2`, vin, recordID)
	if err != nil {
		return false, databaseTrouble("forgetting a service", err)
	}
	return deleted.RowsAffected() == 1, nil
}

// sealedServiceNote is nil for no note, so an empty one isn't sealed.
func (p *Postgres) sealedServiceNote(note string) []byte {
	if note == "" {
		return nil
	}
	return p.sealer.seal(serviceNotePurpose, []byte(note))
}

func (p *Postgres) openServiceNote(sealedNote []byte) string {
	if sealedNote == nil {
		return ""
	}
	note, err := p.sealer.open(serviceNotePurpose, sealedNote)
	if err != nil {
		return ""
	}
	return string(note)
}

func (m *Memory) AddDefaultServiceItems(_ context.Context, vin string, defaults []ServiceItem) error {
	for _, item := range defaults {
		m.addServiceItemOnce(vin, item)
	}
	return nil
}

func (m *Memory) addServiceItemOnce(vin string, item ServiceItem) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	kept := m.serviceFor(vin)
	if slices.ContainsFunc(kept.items, func(saved ServiceItem) bool { return saved.Kind == item.Kind }) {
		return
	}
	m.keepServiceItem(kept, item)
}

func (m *Memory) AddServiceItem(_ context.Context, vin string, item ServiceItem) (ServiceItem, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	return m.keepServiceItem(m.serviceFor(vin), item), nil
}

// keepServiceItem gives the item the next ID and keeps it. The caller holds
// the mutex.
func (m *Memory) keepServiceItem(kept *serviceMemory, item ServiceItem) ServiceItem {
	m.lastServiceID++
	item.ID = m.lastServiceID
	kept.items = append(kept.items, item)
	return item
}

func (m *Memory) ServiceItems(_ context.Context, vin string) ([]ServiceItem, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	return slices.Clone(m.serviceFor(vin).items), nil
}

func (m *Memory) UpdateServiceItem(_ context.Context, vin string, item ServiceItem) (ServiceItem, bool, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	kept := m.serviceFor(vin)
	index := slices.IndexFunc(kept.items, func(saved ServiceItem) bool { return saved.ID == item.ID })
	if index < 0 {
		return ServiceItem{}, false, nil
	}
	item.Kind = kept.items[index].Kind
	kept.items[index] = item
	return item, true, nil
}

func (m *Memory) AddServiceRecord(_ context.Context, vin string, record ServiceRecord) (ServiceRecord, bool, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	kept := m.serviceFor(vin)
	if !slices.ContainsFunc(kept.items, func(saved ServiceItem) bool { return saved.ID == record.ItemID }) {
		return ServiceRecord{}, false, nil
	}
	m.lastServiceID++
	record.ID = m.lastServiceID
	kept.records = append(kept.records, record)
	return record, true, nil
}

func (m *Memory) ServiceRecords(_ context.Context, vin string) ([]ServiceRecord, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	records := append([]ServiceRecord{}, m.serviceFor(vin).records...)
	slices.SortStableFunc(records, func(a, b ServiceRecord) int { return a.Date.Compare(b.Date) })
	return records, nil
}

func (m *Memory) DeleteServiceRecord(_ context.Context, vin string, recordID int64) (bool, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	kept := m.serviceFor(vin)
	before := len(kept.records)
	kept.records = slices.DeleteFunc(kept.records, func(saved ServiceRecord) bool { return saved.ID == recordID })
	return len(kept.records) < before, nil
}

// serviceMemory is one truck's service items and records in the memory
// store.
type serviceMemory struct {
	items   []ServiceItem
	records []ServiceRecord
}

// serviceFor is the truck's service items and records, made on first use.
// The caller holds the mutex.
func (m *Memory) serviceFor(vin string) *serviceMemory {
	if m.service == nil {
		m.service = map[string]*serviceMemory{}
	}
	if m.service[vin] == nil {
		m.service[vin] = &serviceMemory{}
	}
	return m.service[vin]
}
