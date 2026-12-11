package receipt

import (
	"context"
	"math"
	"slices"
	"time"

	"ram-connect/internal/store"
	"ram-connect/internal/truck"
)

const (
	// A price per litre over this is in cents or pence (pumps show 145.9),
	// except in rupees, where a litre costs about a hundred.
	centsFrom = 20.0
	// Litres times price may miss the total by half a percent (rounding,
	// the odd cent) and still be the same fill-up.
	agreement   = 0.005
	smallestGap = 0.02
	// The truck shows the fuller tank in its next report, which can come
	// the next day; a report a little before the receipt's time allows for
	// a receipt printer's clock.
	matchBefore = 2 * time.Hour
	matchAfter  = 36 * time.Hour
	// A printed date outside this isn't the fill-up just scanned.
	printedDaysBack = 366
	printedAhead    = 24 * time.Hour
)

// ScanList is the truck's receipt scans for the app, and whether scanning
// is set up at all.
type ScanList struct {
	Available bool       `json:"available"`
	Scans     []ScanView `json:"scans"`
}

// ScanView is one scan as the app shows it. FillUpID is the spotted fill-up
// its numbers are for: the one it was scanned for, else an unpriced one from
// around the receipt's time. At is the time printed on the receipt, a wall
// time; it's left out when it can't be this fill-up's.
type ScanView struct {
	ID            int64     `json:"id"`
	Status        string    `json:"status"`
	ScannedAt     time.Time `json:"scannedAt"`
	FillUpID      *int64    `json:"fillUpId,omitempty"`
	TotalPaid     *float64  `json:"totalPaid,omitempty"`
	Litres        *float64  `json:"litres,omitempty"`
	PricePerLitre *float64  `json:"pricePerLitre,omitempty"`
	At            string    `json:"at,omitempty"`
	AddsUp        bool      `json:"addsUp"`
	Failure       string    `json:"failure,omitempty"`
}

// Receipts lists the truck's scans, newest first. now is in the app's time
// zone, which receipts print their times in.
func (q *Queue) Receipts(ctx context.Context, now time.Time) (ScanList, error) {
	if q.model == nil {
		return ScanList{Scans: []ScanView{}}, nil
	}
	vin, err := q.truck.VIN(ctx)
	if err != nil {
		return ScanList{}, err
	}
	scans, err := q.store.ReceiptScans(ctx, vin)
	if err != nil {
		return ScanList{}, err
	}
	report, err := q.fuelFor(ctx, scans, now)
	if err != nil {
		return ScanList{}, err
	}
	views := make([]ScanView, 0, len(scans))
	for _, scan := range scans {
		views = append(views, readView(scan, report, now))
	}
	return ScanList{Available: true, Scans: views}, nil
}

// fuelFor reads the fill-ups and currency only when a read scan needs them.
func (q *Queue) fuelFor(ctx context.Context, scans []store.ReceiptScan, now time.Time) (truck.FuelReport, error) {
	if !slices.ContainsFunc(scans, func(scan store.ReceiptScan) bool { return scan.Status == store.ScanRead }) {
		return truck.FuelReport{}, nil
	}
	return q.truck.Fuel(ctx, now)
}

func viewOf(scan store.ReceiptScan) ScanView {
	return ScanView{
		ID: scan.ID, Status: scan.Status, ScannedAt: scan.ScannedAt, FillUpID: scan.FillUpID, Failure: scan.Failure,
	}
}

func readView(scan store.ReceiptScan, report truck.FuelReport, now time.Time) ScanView {
	view := viewOf(scan)
	if scan.Status != store.ScanRead {
		return view
	}
	numbers := scan.Numbers
	view.TotalPaid, view.Litres = numbers.TotalPaid, numbers.Litres
	view.PricePerLitre = inWholeMoney(numbers.PricePerLitre, report.Currency)
	view.AddsUp = addsUp(view)
	matchTime := scan.ScannedAt
	if printed, plausible := printedTime(numbers.At, now); plausible {
		view.At, matchTime = numbers.At, printed
	}
	view.FillUpID = matchingFillUp(scan.FillUpID, matchTime, report.FillUps)
	return view
}

// inWholeMoney turns a pump's cents or pence a litre into whole money, for
// a model that didn't say they were cents. Rupees are left alone.
func inWholeMoney(price *float64, currency string) *float64 {
	if price == nil || currency == "INR" || *price <= centsFrom {
		return price
	}
	whole := math.Round(*price*10) / 1000
	return &whole
}

func addsUp(view ScanView) bool {
	if view.TotalPaid == nil || view.Litres == nil || view.PricePerLitre == nil {
		return false
	}
	total := *view.TotalPaid
	return math.Abs(*view.Litres**view.PricePerLitre-total) <= max(smallestGap, total*agreement)
}

// printedTime is the receipt's printed wall time in now's zone, and
// whether it's within a year before now.
func printedTime(at string, now time.Time) (time.Time, bool) {
	printed, err := time.ParseInLocation("2006-01-02T15:04", at, now.Location())
	if err != nil {
		return time.Time{}, false
	}
	plausible := !printed.After(now.Add(printedAhead)) && !printed.Before(now.AddDate(0, 0, -printedDaysBack))
	return printed, plausible
}

// matchingFillUp is the fill-up the scan was taken for while it's still
// counted, else the unpriced spotted one nearest the receipt's time,
// within a couple of hours before it and a day and a half after.
func matchingFillUp(asked *int64, at time.Time, fillUps []truck.FillUpView) *int64 {
	if asked != nil && slices.ContainsFunc(fillUps, func(fillUp truck.FillUpView) bool {
		return fillUp.ID == *asked && !fillUp.Dismissed
	}) {
		return asked
	}
	var nearest *truck.FillUpView
	for index := range fillUps {
		fillUp := &fillUps[index]
		if !isUnpricedSpotted(*fillUp) || !isNear(fillUp.At, at) {
			continue
		}
		if nearest == nil || distance(fillUp.At, at) < distance(nearest.At, at) {
			nearest = fillUp
		}
	}
	if nearest == nil {
		return nil
	}
	id := nearest.ID
	return &id
}

func isUnpricedSpotted(fillUp truck.FillUpView) bool {
	return !fillUp.Manual && !fillUp.Dismissed && fillUp.PricePerLitre == nil && fillUp.TotalPaid == nil
}

func isNear(fillUpAt, receiptAt time.Time) bool {
	gap := fillUpAt.Sub(receiptAt)
	return gap >= -matchBefore && gap <= matchAfter
}

func distance(a, b time.Time) time.Duration {
	return a.Sub(b).Abs()
}
