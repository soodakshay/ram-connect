package truck

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"
	"unicode/utf8"

	"ram-connect/internal/store"
	"ram-connect/internal/uconnect"
)

// ServiceStore keeps the service items the owner wants reminding of and when
// each was last done. *store.Postgres and *store.Memory are the real ones.
type ServiceStore interface {
	AddDefaultServiceItems(ctx context.Context, vin string, defaults []store.ServiceItem) error
	AddServiceItem(ctx context.Context, vin string, item store.ServiceItem) (store.ServiceItem, error)
	ServiceItems(ctx context.Context, vin string) ([]store.ServiceItem, error)
	UpdateServiceItem(ctx context.Context, vin string, item store.ServiceItem) (store.ServiceItem, bool, error)
	AddServiceRecord(ctx context.Context, vin string, record store.ServiceRecord) (store.ServiceRecord, bool, error)
	ServiceRecords(ctx context.Context, vin string) ([]store.ServiceRecord, error)
	DeleteServiceRecord(ctx context.Context, vin string, recordID int64) (bool, error)
}

var (
	// ErrBadServiceItem means a name or interval the app can't use.
	ErrBadServiceItem = errors.New("that isn't a service item the app can use")
	// ErrBadServiceRecord means a date, odometer or note the app can't use.
	ErrBadServiceRecord = errors.New("that isn't a service record the app can use")
	// ErrNoServiceItem means the truck has no item with that ID.
	ErrNoServiceItem = errors.New("there's no such service item")
	// ErrNoServiceRecord means the truck has no record with that ID.
	ErrNoServiceRecord = errors.New("there's no such service record")
	// ErrServiceNotKept means nothing was set up to keep service items.
	ErrServiceNotKept = errors.New("service reminders aren't kept")
)

// The kinds of service item. All but custom are added for every truck.
const (
	ServiceOil             = "oil"
	ServiceTireRotation    = "tire_rotation"
	ServiceEngineAirFilter = "engine_air_filter"
	ServiceCabinAirFilter  = "cabin_air_filter"
	ServiceBrakes          = "brakes"
	ServiceCustom          = "custom"
)

// The states an item can be in, from fine to late.
const (
	ServiceOff     = "off"
	ServiceNever   = "never"
	ServiceUnknown = "unknown"
	ServiceOK      = "ok"
	ServiceSoon    = "soon"
	ServiceDue     = "due"
	ServiceOverdue = "overdue"
)

// The limits keep typing slips out: no service interval is under 500 km
// or over 100,000, or longer than five years.
const (
	serviceNameLongest = 40
	serviceNoteLongest = 80
	shortestIntervalKm = 500.0
	longestIntervalKm  = 100000.0
	longestIntervalMo  = 60
)

// "Due soon" starts 10% of the interval before it, but never closer than
// 500 km or three weeks. The same window after it is still "due"; past
// that it's overdue.
const (
	soonShareOfInterval = 0.1
	soonKmAtLeast       = 500.0
	soonDaysAtLeast     = 21
)

// The pace is worked out from the last 90 days of readings, and only once
// they span a week, so one day's road trip doesn't set it.
const (
	paceWindow      = 90 * 24 * time.Hour
	paceShortestRun = 7 * 24 * time.Hour
	odometerWindow  = 365 * 24 * time.Hour
)

// A service can be dated a day and a half ahead, for a phone in a time
// zone ahead of the server's, but not into the future beyond that, and
// not before the truck could have had one.
const (
	serviceDateSlack = 36 * time.Hour
	dateLayout       = "2006-01-02"
)

var earliestServiceDate = time.Date(1990, time.January, 1, 0, 0, 0, 0, time.UTC)

// defaultServiceItems are common intervals for a gas pickup, not Ram's:
// the app says so and the owner edits them to match his owner's manual.
func defaultServiceItems() []store.ServiceItem {
	return []store.ServiceItem{
		{Kind: ServiceOil, Name: "Oil and filter", IntervalKm: floatPointer(8000), IntervalMonths: intPointer(6), Enabled: true},
		{Kind: ServiceTireRotation, Name: "Tire rotation", IntervalKm: floatPointer(10000), Enabled: true},
		{Kind: ServiceEngineAirFilter, Name: "Engine air filter", IntervalKm: floatPointer(30000), IntervalMonths: intPointer(24), Enabled: true},
		{Kind: ServiceCabinAirFilter, Name: "Cabin air filter", IntervalKm: floatPointer(20000), IntervalMonths: intPointer(12), Enabled: true},
		{Kind: ServiceBrakes, Name: "Brake check", IntervalKm: floatPointer(20000), IntervalMonths: intPointer(12), Enabled: true},
	}
}

// ServiceChange is what the owner can set on an item: its name, how often,
// and whether it reminds him at all.
type ServiceChange struct {
	Name           string   `json:"name"`
	IntervalKm     *float64 `json:"intervalKm"`
	IntervalMonths *int     `json:"intervalMonths"`
	Enabled        bool     `json:"enabled"`
}

// ServiceDone is a time an item was done, as the app sends and shows it:
// the date as YYYY-MM-DD.
type ServiceDone struct {
	ID       int64    `json:"id,omitempty"`
	Date     string   `json:"date"`
	Odometer *float64 `json:"odometer,omitempty"`
	Note     string   `json:"note,omitempty"`
}

// ServiceReport is every item and where it stands, with the odometer and
// pace it was worked out from, and the one most worth telling the owner about.
type ServiceReport struct {
	Items      []ServiceStatus `json:"items"`
	Next       *ServiceNext    `json:"next,omitempty"`
	Odometer   *float64        `json:"odometer,omitempty"`
	OdometerAt *time.Time      `json:"odometerAt,omitempty"`
	KmPerDay   *float64        `json:"kmPerDay,omitempty"`
	Today      string          `json:"today"`
}

// ServiceNext is the item coming up next: overdue first, then due, then
// soon, else whichever is nearest. It carries only what the forecast card
// needs.
type ServiceNext struct {
	Name          string   `json:"name"`
	State         string   `json:"state"`
	KmLeft        *float64 `json:"kmLeft,omitempty"`
	DaysLeft      *int     `json:"daysLeft,omitempty"`
	DueDate       string   `json:"dueDate,omitempty"`
	EstimatedDate string   `json:"estimatedDate,omitempty"`
}

// ServiceStatus is one item and when it's next due. The km side needs a
// service with an odometer and a known odometer now; EstimatedDate needs a
// pace too. Progress is how far along the item is, 1 being due, by
// whichever side is further.
type ServiceStatus struct {
	store.ServiceItem
	State         string        `json:"state"`
	LastDone      *ServiceDone  `json:"lastDone,omitempty"`
	KmLeft        *float64      `json:"kmLeft,omitempty"`
	DueOdometer   *float64      `json:"dueOdometer,omitempty"`
	DueDate       string        `json:"dueDate,omitempty"`
	DaysLeft      *int          `json:"daysLeft,omitempty"`
	EstimatedDate string        `json:"estimatedDate,omitempty"`
	Progress      *float64      `json:"progress,omitempty"`
	History       []ServiceDone `json:"history"`
}

// serviceKeeper keeps the service items.
type serviceKeeper struct {
	service ServiceStore
	clock   uconnect.Clock
}

// KeepService keeps service items and records. Without it the app has no
// service reminders.
func (t *Truck) KeepService(service ServiceStore, clock uconnect.Clock) {
	t.service = &serviceKeeper{service: service, clock: clock}
}

// Service is every item and where it stands on now's date, adding the
// usual items the first time. It's worked out from saved services and
// fuel readings, so it never asks Ram for anything but the vehicle.
func (t *Truck) Service(ctx context.Context, now time.Time) (ServiceReport, error) {
	if t.service == nil {
		return ServiceReport{}, ErrServiceNotKept
	}
	_, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return ServiceReport{}, err
	}
	items, err := t.service.itemsWithDefaults(ctx, vehicle.VIN)
	if err != nil {
		return ServiceReport{}, err
	}
	records, err := t.service.service.ServiceRecords(ctx, vehicle.VIN)
	if err != nil {
		return ServiceReport{}, err
	}
	readings, err := t.odometerReadings(ctx, vehicle.VIN, now)
	if err != nil {
		return ServiceReport{}, err
	}
	return buildServiceReport(now, items, records, readings), nil
}

// itemsWithDefaults is the truck's items, adding any usual one it doesn't
// have yet.
func (k *serviceKeeper) itemsWithDefaults(ctx context.Context, vin string) ([]store.ServiceItem, error) {
	items, err := k.service.ServiceItems(ctx, vin)
	if err != nil || hasEveryDefault(items) {
		return items, err
	}
	if err := k.service.AddDefaultServiceItems(ctx, vin, defaultServiceItems()); err != nil {
		return nil, err
	}
	return k.service.ServiceItems(ctx, vin)
}

func hasEveryDefault(items []store.ServiceItem) bool {
	for _, usual := range defaultServiceItems() {
		if !slices.ContainsFunc(items, func(item store.ServiceItem) bool { return item.Kind == usual.Kind }) {
			return false
		}
	}
	return true
}

// odometerReadings is the last year's fuel readings that have an odometer,
// oldest first. Without fuel readings there are none.
func (t *Truck) odometerReadings(ctx context.Context, vin string, now time.Time) ([]store.FuelReading, error) {
	if t.fuel == nil {
		return nil, nil
	}
	readings, err := t.fuel.fuel.FuelReadingsSince(ctx, vin, now.Add(-odometerWindow))
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(readings, func(reading store.FuelReading) bool { return reading.Odometer == nil }), nil
}

func buildServiceReport(now time.Time, items []store.ServiceItem, records []store.ServiceRecord, readings []store.FuelReading) ServiceReport {
	today := calendarDay(now)
	report := ServiceReport{Items: []ServiceStatus{}, Today: today.Format(dateLayout)}
	if len(readings) > 0 {
		newest := readings[len(readings)-1]
		report.Odometer, report.OdometerAt = newest.Odometer, &newest.ReportedAt
	}
	report.KmPerDay = paceFrom(readings, now)
	for _, item := range items {
		report.Items = append(report.Items, statusOf(item, recordsFor(item.ID, records), today, report.Odometer, report.KmPerDay))
	}
	report.Next = nextService(report.Items)
	return report
}

// nextService picks the item worth showing as next: the worst state wins,
// and within a state the one furthest along, so an overdue item comes
// before a due one, a due one before a soon one, and the nearest otherwise.
func nextService(items []ServiceStatus) *ServiceNext {
	var best *ServiceStatus
	for index := range items {
		item := &items[index]
		if !item.Enabled || serviceStateRank(item.State) < serviceStateRank(ServiceOK) {
			continue
		}
		if best == nil || morePressing(*item, *best) {
			best = item
		}
	}
	if best == nil {
		return nil
	}
	return &ServiceNext{
		Name:          best.Name,
		State:         best.State,
		KmLeft:        best.KmLeft,
		DaysLeft:      best.DaysLeft,
		DueDate:       best.DueDate,
		EstimatedDate: best.EstimatedDate,
	}
}

// morePressing says whether candidate comes before current. Progress is
// set whenever an item has a forecast state, so it's safe to read here.
func morePressing(candidate, current ServiceStatus) bool {
	candidateRank, currentRank := serviceStateRank(candidate.State), serviceStateRank(current.State)
	if candidateRank != currentRank {
		return candidateRank > currentRank
	}
	if *candidate.Progress != *current.Progress {
		return *candidate.Progress > *current.Progress
	}
	return candidate.ID < current.ID
}

// paceFrom is the km driven a day over the last 90 days of readings, once
// they span a week.
func paceFrom(readings []store.FuelReading, now time.Time) *float64 {
	recent := slices.DeleteFunc(slices.Clone(readings), func(reading store.FuelReading) bool {
		return reading.ReportedAt.Before(now.Add(-paceWindow))
	})
	if len(recent) < 2 {
		return nil
	}
	first, last := recent[0], recent[len(recent)-1]
	span := last.ReportedAt.Sub(first.ReportedAt)
	if span < paceShortestRun {
		return nil
	}
	kmPerDay := max(0, *last.Odometer-*first.Odometer) / span.Hours() * 24
	return &kmPerDay
}

// recordsFor is the item's records, newest first.
func recordsFor(itemID int64, records []store.ServiceRecord) []store.ServiceRecord {
	mine := []store.ServiceRecord{}
	for _, record := range records {
		if record.ItemID == itemID {
			mine = append(mine, record)
		}
	}
	slices.Reverse(mine)
	return mine
}

func statusOf(item store.ServiceItem, records []store.ServiceRecord, today time.Time, odometer, kmPerDay *float64) ServiceStatus {
	status := ServiceStatus{ServiceItem: item, History: []ServiceDone{}}
	for _, record := range records {
		status.History = append(status.History, doneFrom(record))
	}
	switch {
	case !item.Enabled:
		status.State = ServiceOff
	case len(records) == 0:
		status.State = ServiceNever
	default:
		status.LastDone = &status.History[0]
		status.State = ServiceUnknown
		status.fillKmSide(records[0], odometer, kmPerDay, today)
		status.fillTimeSide(records[0], today)
	}
	return status
}

func doneFrom(record store.ServiceRecord) ServiceDone {
	return ServiceDone{ID: record.ID, Date: record.Date.Format(dateLayout), Odometer: record.Odometer, Note: record.Note}
}

// fillKmSide works out the km left, when the last service and now both
// have an odometer, and when that many km should take, given a pace. A
// service typed in with a higher odometer than the last saved reading
// means the reading is older than the service, so the count starts there.
func (s *ServiceStatus) fillKmSide(last store.ServiceRecord, odometer, kmPerDay *float64, today time.Time) {
	if s.IntervalKm == nil || last.Odometer == nil || odometer == nil {
		return
	}
	interval := *s.IntervalKm
	dueOdometer := *last.Odometer + interval
	kmLeft := dueOdometer - max(*odometer, *last.Odometer)
	s.DueOdometer, s.KmLeft = &dueOdometer, &kmLeft
	if kmPerDay != nil && *kmPerDay > 0 && kmLeft > 0 {
		s.EstimatedDate = today.AddDate(0, 0, int(math.Ceil(kmLeft / *kmPerDay))).Format(dateLayout)
	}
	window := max(soonKmAtLeast, interval*soonShareOfInterval)
	s.takeWorse(stateFor(kmLeft, window), (interval-kmLeft)/interval)
}

// fillTimeSide works out the date the item is due by months, and the days
// left until it.
func (s *ServiceStatus) fillTimeSide(last store.ServiceRecord, today time.Time) {
	if s.IntervalMonths == nil {
		return
	}
	dueDate := addMonths(last.Date, *s.IntervalMonths)
	daysLeft := wholeDaysBetween(today, dueDate)
	s.DueDate, s.DaysLeft = dueDate.Format(dateLayout), &daysLeft
	intervalDays := wholeDaysBetween(last.Date, dueDate)
	window := max(soonDaysAtLeast, int(math.Round(float64(intervalDays)*soonShareOfInterval)))
	s.takeWorse(stateFor(float64(daysLeft), float64(window)), float64(intervalDays-daysLeft)/float64(intervalDays))
}

// takeWorse keeps the later of the item's state and this side's, and the
// further along of the two.
func (s *ServiceStatus) takeWorse(state string, progress float64) {
	if serviceStateRank(state) > serviceStateRank(s.State) {
		s.State = state
	}
	if s.Progress == nil || progress > *s.Progress {
		s.Progress = &progress
	}
}

// stateFor says where an item stands with left to go, by a window of the
// same unit: due soon inside it before, due inside it after, overdue past.
func stateFor(left, window float64) string {
	switch {
	case left > window:
		return ServiceOK
	case left > 0:
		return ServiceSoon
	case left >= -window:
		return ServiceDue
	default:
		return ServiceOverdue
	}
}

func serviceStateRank(state string) int {
	return slices.Index([]string{ServiceUnknown, ServiceOK, ServiceSoon, ServiceDue, ServiceOverdue}, state)
}

// calendarDay is now's date where now is, as midnight UTC, the way
// service dates are kept.
func calendarDay(now time.Time) time.Time {
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
}

// addMonths moves a date on by whole months, landing on the month's last
// day rather than spilling into the next (Aug 31 plus six is Feb 28).
func addMonths(date time.Time, months int) time.Time {
	firstOfMonth := time.Date(date.Year(), date.Month()+time.Month(months), 1, 0, 0, 0, 0, time.UTC)
	lastDay := firstOfMonth.AddDate(0, 1, -1).Day()
	return time.Date(firstOfMonth.Year(), firstOfMonth.Month(), min(date.Day(), lastDay), 0, 0, 0, 0, time.UTC)
}

// wholeDaysBetween counts the calendar days from one service date to
// another, both kept as midnight UTC.
func wholeDaysBetween(from, to time.Time) int {
	return int(math.Round(daysBetween(from, to)))
}

// SetServiceItem changes an item's name, intervals and whether it's on.
func (t *Truck) SetServiceItem(ctx context.Context, id int64, change ServiceChange) (store.ServiceItem, error) {
	item, valid := serviceItemFrom(change)
	if !valid {
		return store.ServiceItem{}, ErrBadServiceItem
	}
	if t.service == nil {
		return store.ServiceItem{}, ErrServiceNotKept
	}
	_, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return store.ServiceItem{}, err
	}
	item.ID = id
	kept, found, err := t.service.service.UpdateServiceItem(ctx, vehicle.VIN, item)
	if err != nil {
		return store.ServiceItem{}, err
	}
	if !found {
		return store.ServiceItem{}, ErrNoServiceItem
	}
	return kept, nil
}

// AddServiceItem keeps a custom item of the owner's own, turned on.
func (t *Truck) AddServiceItem(ctx context.Context, change ServiceChange) (store.ServiceItem, error) {
	change.Enabled = true
	item, valid := serviceItemFrom(change)
	if !valid {
		return store.ServiceItem{}, ErrBadServiceItem
	}
	if t.service == nil {
		return store.ServiceItem{}, ErrServiceNotKept
	}
	_, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return store.ServiceItem{}, err
	}
	item.Kind = ServiceCustom
	return t.service.service.AddServiceItem(ctx, vehicle.VIN, item)
}

// serviceItemFrom tidies the name and checks the change: a name, sane
// intervals, and at least one interval for an item that's on.
func serviceItemFrom(change ServiceChange) (store.ServiceItem, bool) {
	name := tidyNote(change.Name)
	validName := name != "" && utf8.RuneCountInString(name) <= serviceNameLongest
	validKm := change.IntervalKm == nil || (*change.IntervalKm >= shortestIntervalKm && *change.IntervalKm <= longestIntervalKm)
	validMonths := change.IntervalMonths == nil || (*change.IntervalMonths >= 1 && *change.IntervalMonths <= longestIntervalMo)
	hasInterval := change.IntervalKm != nil || change.IntervalMonths != nil
	item := store.ServiceItem{Name: name, IntervalKm: change.IntervalKm, IntervalMonths: change.IntervalMonths, Enabled: change.Enabled}
	return item, validName && validKm && validMonths && (hasInterval || !change.Enabled)
}

// RecordService keeps a time an item was done.
func (t *Truck) RecordService(ctx context.Context, itemID int64, done ServiceDone) (ServiceDone, error) {
	if t.service == nil {
		return ServiceDone{}, ErrServiceNotKept
	}
	record, valid := t.service.recordFrom(itemID, done)
	if !valid {
		return ServiceDone{}, ErrBadServiceRecord
	}
	_, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return ServiceDone{}, err
	}
	kept, found, err := t.service.service.AddServiceRecord(ctx, vehicle.VIN, record)
	if err != nil {
		return ServiceDone{}, err
	}
	if !found {
		return ServiceDone{}, ErrNoServiceItem
	}
	return doneFrom(kept), nil
}

// recordFrom checks and tidies a service: a real date not ahead of today,
// an odometer in range, and a short one-line note.
func (k *serviceKeeper) recordFrom(itemID int64, done ServiceDone) (store.ServiceRecord, bool) {
	date, err := time.Parse(dateLayout, done.Date)
	note := tidyNote(done.Note)
	validDate := err == nil && !date.Before(earliestServiceDate) && !date.After(k.clock.Now().Add(serviceDateSlack))
	validNote := utf8.RuneCountInString(note) <= serviceNoteLongest
	record := store.ServiceRecord{ItemID: itemID, Date: date, Odometer: done.Odometer, Note: note}
	return record, validDate && validNote && isWithin(done.Odometer, 0, highestOdometer)
}

// ForgetServiceRecord forgets a time an item was done, for one kept by
// mistake.
func (t *Truck) ForgetServiceRecord(ctx context.Context, recordID int64) error {
	if t.service == nil {
		return ErrServiceNotKept
	}
	_, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return err
	}
	found, err := t.service.service.DeleteServiceRecord(ctx, vehicle.VIN, recordID)
	if err != nil {
		return err
	}
	if !found {
		return ErrNoServiceRecord
	}
	return nil
}

func floatPointer(value float64) *float64 { return &value }
func intPointer(value int) *int           { return &value }
