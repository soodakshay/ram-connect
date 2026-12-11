package truck

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"ram-connect/internal/uconnect"
)

// ExtrasAPI reads what Ram knows about the truck besides its status.
// *uconnect.VehicleAPI is the real one.
type ExtrasAPI interface {
	Recalls(ctx context.Context, access uconnect.Access, vin string) ([]uconnect.Recall, error)
	TheftAlarm(ctx context.Context, access uconnect.Access, vin string) (uconnect.TheftAlarm, error)
	StolenVehicleTracking(ctx context.Context, access uconnect.Access, vin string) (uconnect.StolenVehicleTracking, error)
	HealthReport(ctx context.Context, access uconnect.Access, vin string) (uconnect.HealthReport, error)
}

// Extras is what the home screen shows besides the status. A part Ram
// doesn't offer for the truck, or couldn't give, is left out.
type Extras struct {
	Recalls      *Recalls                        `json:"recalls,omitempty"`
	Alarm        *uconnect.TheftAlarm            `json:"alarm,omitempty"`
	Tracking     *uconnect.StolenVehicleTracking `json:"tracking,omitempty"`
	HealthReport *uconnect.HealthReport          `json:"healthReport,omitempty"`

	// LeftOut names the parts Ram just failed to give, for the log. A part
	// that failed earlier and is still kept isn't named again.
	LeftOut []LeftOutPart `json:"-"`
}

// Recalls are Ram's recalls for the truck, split by whether they still
// need a repair. One dismissed in Ram's app is still open.
type Recalls struct {
	Open  []uconnect.Recall `json:"open"`
	Fixed []uconnect.Recall `json:"fixed"`
}

// LeftOutPart is a part of the extras Ram didn't give, and why.
type LeftOutPart struct {
	Part string
	Err  error
}

// Recalls rarely change, so Ram's answers are kept for hours. The health
// report carries the check engine light, so it's kept for less. Trouble
// is kept for a while too, so a flaky Ram isn't asked on every home load,
// but not so long that a fix goes unseen.
const (
	extrasKeptFor        = 6 * time.Hour
	healthReportKeptFor  = 30 * time.Minute
	extrasTroubleKeptFor = 15 * time.Minute
)

// extrasReader keeps the latest answer for each part of the extras.
type extrasReader struct {
	api   ExtrasAPI
	clock uconnect.Clock

	mutex sync.Mutex
	kept  keptExtras
}

// keptExtras are the latest answers for one truck.
type keptExtras struct {
	vin      string
	recalls  keptAnswer[[]uconnect.Recall]
	alarm    keptAnswer[uconnect.TheftAlarm]
	tracking keptAnswer[uconnect.StolenVehicleTracking]
	health   keptAnswer[uconnect.HealthReport]
}

type keptAnswer[T any] struct {
	value  T
	err    error
	readAt time.Time
	read   bool
}

// ReadExtrasWith lets the truck answer Extras, reading them with api.
// Without it, Extras is empty.
func (t *Truck) ReadExtrasWith(api ExtrasAPI, clock uconnect.Clock) {
	t.extras = &extrasReader{api: api, clock: clock}
}

// Extras reads the truck's recalls, theft alarm, stolen vehicle tracking
// and health report, from Ram or from what was kept. It's only an error when no
// part could be read and Ram had trouble, not just nothing to offer.
func (t *Truck) Extras(ctx context.Context) (Extras, error) {
	if t.extras == nil {
		return Extras{}, nil
	}
	access, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return Extras{}, err
	}
	return t.extras.read(ctx, access, vehicle.VIN)
}

func (r *extrasReader) read(ctx context.Context, access uconnect.Access, vin string) (Extras, error) {
	r.mutex.Lock()
	defer r.mutex.Unlock()

	if vin != r.kept.vin {
		r.kept = keptExtras{vin: vin}
	}
	leftOut := r.refresh(ctx, access, vin)
	// The browser gave up partway; what was read is kept, the rest isn't.
	if err := ctx.Err(); err != nil {
		return Extras{}, err
	}
	if err := r.kept.troubleWithEveryPart(); err != nil {
		return Extras{}, err
	}
	return r.kept.extras(leftOut), nil
}

// refresh asks Ram again for each part whose kept answer is too old, one
// after another so Ram isn't asked in a burst, and names the parts that
// just failed.
func (r *extrasReader) refresh(ctx context.Context, access uconnect.Access, vin string) []LeftOutPart {
	now := r.clock.Now()
	var leftOut []LeftOutPart
	noteTrouble := func(part string, err error) {
		if err != nil {
			leftOut = append(leftOut, LeftOutPart{Part: part, Err: err})
		}
	}
	noteTrouble("recalls", refreshAnswer(ctx, &r.kept.recalls, now, extrasKeptFor, func() ([]uconnect.Recall, error) {
		return r.api.Recalls(ctx, access, vin)
	}))
	noteTrouble("alarm", refreshAnswer(ctx, &r.kept.alarm, now, extrasKeptFor, func() (uconnect.TheftAlarm, error) {
		return r.api.TheftAlarm(ctx, access, vin)
	}))
	noteTrouble("tracking", refreshAnswer(ctx, &r.kept.tracking, now, extrasKeptFor, func() (uconnect.StolenVehicleTracking, error) {
		return r.api.StolenVehicleTracking(ctx, access, vin)
	}))
	noteTrouble("health report", refreshAnswer(ctx, &r.kept.health, now, healthReportKeptFor, func() (uconnect.HealthReport, error) {
		return r.api.HealthReport(ctx, access, vin)
	}))
	return leftOut
}

// refreshAnswer reads the part again unless the kept answer is still good,
// and returns the error of a read it just made. A read the browser gave
// up on teaches nothing, so it isn't kept.
func refreshAnswer[T any](ctx context.Context, kept *keptAnswer[T], now time.Time, answerKeptFor time.Duration, read func() (T, error)) error {
	if kept.stillGood(now, answerKeptFor) {
		return nil
	}
	value, err := read()
	if ctx.Err() != nil {
		return nil
	}
	*kept = keptAnswer[T]{value: value, err: err, readAt: now, read: true}
	return err
}

func (k keptAnswer[T]) stillGood(now time.Time, answerKeptFor time.Duration) bool {
	return k.read && now.Sub(k.readAt) < keptFor(k.err, answerKeptFor)
}

// keptFor keeps "not offered" as long as recalls: a truck doesn't gain a
// service within hours.
func keptFor(err error, answerKeptFor time.Duration) time.Duration {
	switch {
	case err == nil:
		return answerKeptFor
	case errors.Is(err, uconnect.ErrNotOffered):
		return extrasKeptFor
	default:
		return extrasTroubleKeptFor
	}
}

// troubleWithEveryPart is the first trouble when no part could be read and
// at least one failure was Ram's trouble rather than nothing to offer.
func (k keptExtras) troubleWithEveryPart() error {
	failures := []error{k.recalls.err, k.alarm.err, k.tracking.err, k.health.err}
	if slices.Contains(failures, nil) {
		return nil
	}
	for _, err := range failures {
		if !errors.Is(err, uconnect.ErrNotOffered) {
			return err
		}
	}
	return nil
}

func (k keptExtras) extras(leftOut []LeftOutPart) Extras {
	extras := Extras{LeftOut: leftOut}
	if k.recalls.err == nil {
		extras.Recalls = splitRecalls(k.recalls.value)
	}
	if k.alarm.err == nil {
		alarm := k.alarm.value
		extras.Alarm = &alarm
	}
	if k.tracking.err == nil {
		tracking := k.tracking.value
		extras.Tracking = &tracking
	}
	if k.health.err == nil {
		health := k.health.value
		extras.HealthReport = &health
	}
	return extras
}

func splitRecalls(recalls []uconnect.Recall) *Recalls {
	split := &Recalls{Open: []uconnect.Recall{}, Fixed: []uconnect.Recall{}}
	for _, recall := range recalls {
		if recall.Open() {
			split.Open = append(split.Open, recall)
		} else {
			split.Fixed = append(split.Fixed, recall)
		}
	}
	return split
}
