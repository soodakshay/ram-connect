// Package schedule is the morning warm-up's plan and what came of it: the
// part the store keeps, apart from the scheduler that acts on it.
package schedule

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"time"
	// The phone's time zone has to load even in the distroless image,
	// which may have no zone files of its own.
	_ "time/tzdata"
)

var (
	// ErrBadTime means the time isn't HH:MM on a 24-hour clock.
	ErrBadTime = errors.New("the warm-up time must be HH:MM")

	// ErrBadDays means no day was picked, or one isn't a day name.
	ErrBadDays = errors.New("the warm-up needs at least one day, each named once")

	// ErrBadZone means the time zone isn't one the server knows.
	ErrBadZone = errors.New("the warm-up's time zone isn't one the server knows")

	// ErrBadThreshold means the temperature is outside what can be picked.
	ErrBadThreshold = errors.New("the warm-up temperature must be between -40 and 15 °C")
)

// Above 15 °C there's nothing to warm up, and below −40 °C no reading is
// believable.
const (
	coldestThreshold = -40
	mildestThreshold = 15
)

// dayNames are the days the app sends, in time.Weekday order.
var dayNames = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

var timePattern = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// dayLayout is how a local date is written down, to remember which day was
// already acted on.
const dayLayout = "2006-01-02"

// Two weeks always holds a next run: a plan's day comes twice, and the
// clocks can skip its time on only one of them.
const daysToLookAhead = 15

// Plan is the warm-up as set in the app.
type Plan struct {
	Enabled bool `json:"enabled"`
	// Time is the local time to start, "07:30".
	Time string `json:"time"`
	// Days are the days to start on: "mon", "tue" and so on.
	Days []string `json:"days"`
	// Zone is the phone's IANA time zone, which Time and Days are in.
	Zone string `json:"zone"`
	// BelowCelsius is how cold it must be outside for a warm-up.
	BelowCelsius float64 `json:"belowCelsius"`
}

// DefaultPlan is what the app shows before anything is saved: switched
// off, weekday mornings, below −5 °C.
func DefaultPlan() Plan {
	return Plan{Time: "07:00", Days: []string{"mon", "tue", "wed", "thu", "fri"}, BelowCelsius: -5}
}

// MarshalJSON writes no days as [] rather than null, so the app can always
// treat them as a list, even for a plan nobody filled in.
func (p Plan) MarshalJSON() ([]byte, error) {
	type plainPlan Plan
	if p.Days == nil {
		p.Days = []string{}
	}
	return json.Marshal(plainPlan(p))
}

// Check says what's wrong with the plan, if anything.
func (p Plan) Check() error {
	switch {
	case !timePattern.MatchString(p.Time):
		return ErrBadTime
	case !validDays(p.Days):
		return ErrBadDays
	case !knownZone(p.Zone):
		return ErrBadZone
	case p.BelowCelsius < coldestThreshold || p.BelowCelsius > mildestThreshold:
		return ErrBadThreshold
	}
	return nil
}

func validDays(days []string) bool {
	if len(days) == 0 {
		return false
	}
	for index, day := range days {
		if !slices.Contains(dayNames, day) || slices.Contains(days[:index], day) {
			return false
		}
	}
	return true
}

// knownZone turns down "" and "Local", which time.LoadLocation reads as
// the server's own zone rather than the phone's.
func knownZone(zone string) bool {
	if zone == "" || zone == "Local" {
		return false
	}
	_, err := time.LoadLocation(zone)
	return err == nil
}

// InWeekOrder is the plan with its days Sunday first, so it always reads
// the same.
func (p Plan) InWeekOrder() Plan {
	p.Days = slices.Clone(p.Days)
	slices.SortFunc(p.Days, func(a, b string) int {
		return slices.Index(dayNames, a) - slices.Index(dayNames, b)
	})
	return p
}

// DueDay reports whether now is the plan's minute on one of its days, and
// gives now's date in the plan's zone, to act on each day only once.
func (p Plan) DueDay(now time.Time) (string, bool) {
	zone, ok := p.zone()
	if !p.Enabled || !ok {
		return "", false
	}
	local := now.In(zone)
	hour, minute := p.hourAndMinute()
	due := p.includes(local.Weekday()) && local.Hour() == hour && local.Minute() == minute
	return local.Format(dayLayout), due
}

// NextRun is the next minute the plan will be acted on, from now's minute
// on. A day already acted on (lastRunDay) is passed over, and so is a day
// when the clocks skip the plan's time.
func (p Plan) NextRun(now time.Time, lastRunDay string) (time.Time, bool) {
	zone, ok := p.zone()
	if !p.Enabled || !ok {
		return time.Time{}, false
	}
	local := now.In(zone)
	thisMinute := now.Truncate(time.Minute)
	var next time.Time
	for daysAhead := range daysToLookAhead {
		start, exists := p.startOn(local.Year(), local.Month(), local.Day()+daysAhead, zone)
		upcoming := exists && !start.Before(thisMinute) && p.includes(start.Weekday()) && start.Format(dayLayout) != lastRunDay
		if upcoming && next.IsZero() {
			next = start
		}
	}
	return next, !next.IsZero()
}

// startOn is the plan's time on that date. It doesn't exist when the
// clocks spring forward past it, and then the day is skipped, just as
// DueDay never sees that minute.
func (p Plan) startOn(year int, month time.Month, day int, zone *time.Location) (time.Time, bool) {
	hour, minute := p.hourAndMinute()
	start := time.Date(year, month, day, hour, minute, 0, 0, zone)
	return start, start.Hour() == hour && start.Minute() == minute
}

func (p Plan) includes(weekday time.Weekday) bool {
	return slices.Contains(p.Days, dayNames[weekday])
}

// hourAndMinute reads Time, which Check has made sure is HH:MM.
func (p Plan) hourAndMinute() (int, int) {
	hour, _ := strconv.Atoi(p.Time[:2])
	minute, _ := strconv.Atoi(p.Time[3:])
	return hour, minute
}

// zone loads the plan's time zone. A saved plan was checked, but one that
// doesn't check out any more is simply never due.
func (p Plan) zone() (*time.Location, bool) {
	if p.Check() != nil {
		return nil, false
	}
	zone, _ := time.LoadLocation(p.Zone)
	return zone, true
}
