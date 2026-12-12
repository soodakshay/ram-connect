package receipt

import (
	"math"
	"time"

	"ram-connect/internal/store"
)

// Reading is what the vision model found on a receipt or a pump's screen,
// as printed. The model is asked for nothing worked out, since models are
// poor at sums: gallons and cents are turned into litres and whole money
// here. Zero and empty mean it wasn't there.
type Reading struct {
	IsFuelReceipt bool    `json:"is_fuel_receipt"`
	TotalPaid     float64 `json:"total_paid"`
	Volume        float64 `json:"volume"`
	VolumeUnit    string  `json:"volume_unit"`
	PricePerUnit  float64 `json:"price_per_unit"`
	PriceInCents  bool    `json:"price_in_cents"`
	Date          string  `json:"date"`
	Time          string  `json:"time"`
}

const litresPerGallon = 3.785411784

// The server's own limits for a fill-up (truck/fuel.go). A number outside
// them is a misread, not a fill-up.
const (
	highestTotalPaid     = 100000.0
	highestPricePerLitre = 1000.0
	fewestLitres         = 1.0
	mostLitres           = 300.0
)

// A date with no time printed beside it is taken at noon.
const noon = "12:00"

// numbers turns a reading into what a fill-up keeps, leaving out anything
// no fill-up could have. found is false when nothing usable was on it.
// A pump's screen shows only the total and litres, so a missing price is
// worked out from them here, never by the model.
func (r Reading) numbers() (store.ReceiptNumbers, bool) {
	if !r.IsFuelReceipt {
		return store.ReceiptNumbers{}, false
	}
	numbers := store.ReceiptNumbers{
		TotalPaid:     within(r.TotalPaid, 0, highestTotalPaid, 2),
		Litres:        within(r.Volume*r.litresPerUnit(), fewestLitres, mostLitres, 3),
		PricePerLitre: within(r.pricePerLitre(), 0, highestPricePerLitre, 3),
		At:            r.printedAt(),
	}
	if numbers.PricePerLitre == nil && numbers.TotalPaid != nil && numbers.Litres != nil {
		numbers.PricePerLitre = within(*numbers.TotalPaid / *numbers.Litres, 0, highestPricePerLitre, 3)
	}
	found := numbers.TotalPaid != nil || numbers.Litres != nil || numbers.PricePerLitre != nil
	return numbers, found
}

func (r Reading) litresPerUnit() float64 {
	if r.VolumeUnit == "gallons" {
		return litresPerGallon
	}
	return 1
}

func (r Reading) pricePerLitre() float64 {
	price := r.PricePerUnit / r.litresPerUnit()
	if r.PriceInCents {
		return price / 100
	}
	return price
}

// printedAt is the receipt's date and time as a wall time, or empty when
// the date isn't a real one.
func (r Reading) printedAt() string {
	day, err := time.Parse(time.DateOnly, r.Date)
	if err != nil {
		return ""
	}
	clock := noon
	if _, err := time.Parse("15:04", r.Time); err == nil {
		clock = r.Time
	}
	return day.Format(time.DateOnly) + "T" + clock
}

// within is the value rounded to places, or nil when it's nothing or
// outside lowest to highest.
func within(value, lowest, highest float64, places int) *float64 {
	if value <= 0 || value < lowest || value > highest {
		return nil
	}
	scale := math.Pow(10, float64(places))
	rounded := math.Round(value*scale) / scale
	return &rounded
}
