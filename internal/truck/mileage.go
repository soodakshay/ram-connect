package truck

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ram-connect/internal/store"
	"ram-connect/internal/uconnect"
)

// ErrBadTag means the tag isn't one the mileage log knows: a purpose other
// than work or personal, or a note too long to be a short one.
var ErrBadTag = errors.New("that isn't a trip tag")

// ErrTagsNotKept means nothing was set up to keep trip tags.
var ErrTagsNotKept = errors.New("trip tags aren't kept")

// The purposes a trip can have in the mileage log.
const (
	PurposeWork     = "work"
	PurposePersonal = "personal"
)

// Who said what a trip was for: the owner, or Ram's own trip report.
const (
	TaggedByYou = "you"
	TaggedByRam = "ram"
)

// tripNoteLongest is how many characters a purpose note may have; a
// logbook wants "Fake client visit", not a paragraph.
const tripNoteLongest = 80

// TripTagStore keeps the owner's tags on trips. *store.Postgres and
// *store.Memory are the real ones.
type TripTagStore interface {
	SaveTripTag(ctx context.Context, vin string, number int, tag store.TripTag) error
	TripTags(ctx context.Context, vin string) (map[int]store.TripTag, error)
}

// KeepTripTags lets the truck remember trips' tags in tags.
func (t *Truck) KeepTripTags(tags TripTagStore) {
	t.tripTags = tags
}

// TripTags is the owner's own tags on the truck's trips, by trip number. Ram's
// own work flag isn't here: it rides on each trip (BusinessByRam).
func (t *Truck) TripTags(ctx context.Context) (map[int]store.TripTag, error) {
	if t.tripTags == nil {
		return map[int]store.TripTag{}, nil
	}
	_, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return nil, err
	}
	return t.tripTags.TripTags(ctx, vehicle.VIN)
}

// SetTripTag tidies and checks a trip's tag, keeps it, and returns it as
// kept. An empty tag clears the trip's.
func (t *Truck) SetTripTag(ctx context.Context, number int, tag store.TripTag) (store.TripTag, error) {
	tag.Note = tidyNote(tag.Note)
	if !isTripTag(tag) {
		return store.TripTag{}, ErrBadTag
	}
	if t.tripTags == nil {
		return store.TripTag{}, ErrTagsNotKept
	}
	_, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return store.TripTag{}, err
	}
	if err := t.tripTags.SaveTripTag(ctx, vehicle.VIN, number, tag); err != nil {
		return store.TripTag{}, err
	}
	return tag, nil
}

// tidyNote trims the note and squeezes any run of spaces, tabs or line
// breaks into one space, so a CSV cell stays on one line.
func tidyNote(note string) string {
	return strings.Join(strings.Fields(note), " ")
}

func isTripTag(tag store.TripTag) bool {
	knownPurpose := tag.Purpose == "" || tag.Purpose == PurposeWork || tag.Purpose == PurposePersonal
	return knownPurpose && utf8.RuneCountInString(tag.Note) <= tripNoteLongest
}

// MileageLog is the trips between two times as a logbook, oldest first,
// with the distance driven for work, personal and untagged trips. The
// totals cover every trip in the range, even when Entries holds only the
// work ones, so the share driven for work can be worked out from them.
type MileageLog struct {
	DistanceUnit string         `json:"distanceUnit"`
	Entries      []MileageEntry `json:"entries"`
	WorkDistance float64        `json:"workDistance"`
	Personal     float64        `json:"personal"`
	Untagged     float64        `json:"untagged"`
	// WorkUse is the share of the driving that was for work, and what
	// that share of the period's fuel cost.
	WorkUse *WorkUse `json:"workUse,omitempty"`
}

// WorkUse is how much of the log's driving was for work and what it cost.
// WorkShare is WorkDistance over all the driving, 0 when there was none.
// The costs are left out when no fill-up in the range was priced.
type WorkUse struct {
	Distance          float64  `json:"distance"`
	WorkDistance      float64  `json:"workDistance"`
	WorkShare         float64  `json:"workShare"`
	FuelCost          *float64 `json:"fuelCost,omitempty"`
	WorkFuelCost      *float64 `json:"workFuelCost,omitempty"`
	FuelCostEstimated bool     `json:"fuelCostEstimated,omitempty"`
}

// MileageEntry is one trip in the logbook. Purpose is "work", "personal"
// or "" and TaggedBy says whose word that is ("you", "ram", or "" when
// nobody said). Distance is nil when Ram didn't record it.
// SuggestedPurpose is a guess from the places the owner has tagged before,
// and is only set for a trip he hasn't tagged and Ram didn't call work.
type MileageEntry struct {
	Number           int       `json:"number"`
	StartedAt        time.Time `json:"startedAt"`
	EndedAt          time.Time `json:"endedAt"`
	From             string    `json:"from"`
	To               string    `json:"to"`
	Purpose          string    `json:"purpose"`
	TaggedBy         string    `json:"taggedBy"`
	Note             string    `json:"note"`
	Distance         *float64  `json:"distance"`
	SuggestedPurpose string    `json:"suggestedPurpose,omitempty"`
}

// MileageLog builds the logbook for trips that started from from until
// to, from saved trips only; it asks Ram nothing. With onlyWork it lists
// just the work trips.
func (t *Truck) MileageLog(ctx context.Context, from, to time.Time, onlyWork bool) (MileageLog, error) {
	_, vehicle, err := t.accessAndVehicle(ctx)
	if err != nil {
		return MileageLog{}, err
	}
	trips, err := t.tripStore.SavedTripsSince(ctx, vehicle.VIN, from)
	if err != nil {
		return MileageLog{}, err
	}
	tags, err := t.tagsFor(ctx, vehicle.VIN)
	if err != nil {
		return MileageLog{}, err
	}

	entries := []MileageEntry{}
	for _, trip := range oldestFirst(trips) {
		if !trip.StartedAt.Before(to) {
			continue
		}
		entries = append(entries, mileageEntry(trip, tags))
	}

	history := destinationHistory(entries)
	log := MileageLog{DistanceUnit: unitOf(trips, distanceOf, "km"), Entries: []MileageEntry{}}
	for _, entry := range entries {
		entry.SuggestedPurpose = suggestPurpose(entry, history)
		log.count(entry)
		if !onlyWork || entry.Purpose == PurposeWork {
			log.Entries = append(log.Entries, entry)
		}
	}
	workUse, err := t.workUse(ctx, vehicle.VIN, from, to, log.WorkDistance, log.Personal, log.Untagged)
	if err != nil {
		return MileageLog{}, err
	}
	log.WorkUse = workUse
	return log, nil
}

// destinationHistory counts the purposes the owner has given trips that
// ended at each place, so a new trip to a familiar place can be guessed.
func destinationHistory(entries []MileageEntry) map[string]map[string]int {
	history := map[string]map[string]int{}
	for _, entry := range entries {
		if entry.TaggedBy != TaggedByYou || entry.Purpose == "" || entry.To == "" {
			continue
		}
		if history[entry.To] == nil {
			history[entry.To] = map[string]int{}
		}
		history[entry.To][entry.Purpose]++
	}
	return history
}

// suggestPurpose guesses a trip's purpose from the trips the owner has tagged
// to the same place: at least two unanimous, or at least three at 2:1 or
// better. A trip he tagged, or Ram called work, is left alone.
func suggestPurpose(entry MileageEntry, history map[string]map[string]int) string {
	if entry.Purpose != "" || entry.To == "" {
		return ""
	}
	counts := history[entry.To]
	work, personal := counts[PurposeWork], counts[PurposePersonal]
	switch {
	case work+personal < 2:
		return ""
	case work >= 2*personal:
		return PurposeWork
	case personal >= 2*work:
		return PurposePersonal
	}
	return ""
}

// workUse is the work share of the log's driving and what that share of
// the range's fuel cost. Without kept fuel there's no cost.
func (t *Truck) workUse(ctx context.Context, vin string, from, to time.Time,
	workDistance, personal, untagged float64) (*WorkUse, error) {
	use := &WorkUse{Distance: workDistance + personal + untagged, WorkDistance: workDistance}
	if use.Distance > 0 {
		use.WorkShare = workDistance / use.Distance
	}
	if t.fuel == nil {
		return use, nil
	}
	// Read back a year so a fill-up on the first day can still be seen
	// against the reading before it.
	fuel, err := t.fuel.load(ctx, vin, from.Add(-fillUpsShown))
	if err != nil {
		return nil, fmt.Errorf("reading fuel for work use: %w", err)
	}
	cost, priced, estimated := fuelCostBetween(fuel, from, to)
	if !priced {
		return use, nil
	}
	use.FuelCost = &cost
	use.FuelCostEstimated = estimated
	workCost := cost * use.WorkShare
	use.WorkFuelCost = &workCost
	return use, nil
}

// fuelCostBetween adds up what the fill-ups in the range cost, leaving out
// hidden ones. estimated says at least one cost came from price times
// litres rather than a total paid.
func fuelCostBetween(fuel keptFuel, from, to time.Time) (total float64, priced, estimated bool) {
	for _, fillUp := range fillUpViews(detectFillUps(fuel.readings, fuel.settings.TankLitres), fuel.saved) {
		if fillUp.Dismissed || !happenedBetween(fillUp.At, from, to) || fillUp.Cost == nil {
			continue
		}
		total += *fillUp.Cost
		priced = true
		if fillUp.TotalPaid == nil {
			estimated = true
		}
	}
	return total, priced, estimated
}

// tagsFor is the truck's tags, or none when tags aren't kept.
func (t *Truck) tagsFor(ctx context.Context, vin string) (map[int]store.TripTag, error) {
	if t.tripTags == nil {
		return map[int]store.TripTag{}, nil
	}
	return t.tripTags.TripTags(ctx, vin)
}

func oldestFirst(trips []uconnect.Trip) []uconnect.Trip {
	sorted := slices.Clone(trips)
	slices.SortFunc(sorted, func(a, b uconnect.Trip) int { return a.StartedAt.Compare(b.StartedAt) })
	return sorted
}

// count adds the trip's distance to its purpose's total.
func (log *MileageLog) count(entry MileageEntry) {
	if entry.Distance == nil {
		return
	}
	switch entry.Purpose {
	case PurposeWork:
		log.WorkDistance += *entry.Distance
	case PurposePersonal:
		log.Personal += *entry.Distance
	default:
		log.Untagged += *entry.Distance
	}
}

// mileageEntry is the trip as a logbook line. the owner's own purpose wins;
// without one, Ram's work flag counts, but Ram's "not work" doesn't make a
// trip personal: the report says it for every trip nobody marked.
func mileageEntry(trip uconnect.Trip, tags map[int]store.TripTag) MileageEntry {
	number, _ := strconv.Atoi(trip.ID)
	tag := tags[number]
	entry := MileageEntry{
		Number:    number,
		StartedAt: trip.StartedAt,
		EndedAt:   trip.EndedAt,
		From:      placeText(trip.Start),
		To:        placeText(trip.End),
		Note:      tag.Note,
		Distance:  distanceNumber(trip),
	}
	switch {
	case tag.Purpose != "":
		entry.Purpose, entry.TaggedBy = tag.Purpose, TaggedByYou
	case trip.BusinessByRam != nil && *trip.BusinessByRam:
		entry.Purpose, entry.TaggedBy = PurposeWork, TaggedByRam
	}
	return entry
}

// distanceNumber is the trip's distance, nil when Ram didn't record it.
func distanceNumber(trip uconnect.Trip) *float64 {
	if trip.Distance == nil {
		return nil
	}
	distance := trip.Distance.Value
	return &distance
}

// placeText is a place's name and address together, or whichever Ram has.
func placeText(place *uconnect.TripPlace) string {
	if place == nil {
		return ""
	}
	if place.Name != "" && place.Address != "" && place.Name != place.Address {
		return place.Name + " · " + place.Address
	}
	return cmp.Or(place.Name, place.Address)
}
