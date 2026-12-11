package receipt

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/jpeg" // Photos come from the phone as JPEG.
	"log/slog"
	"time"

	"ram-connect/internal/store"
	"ram-connect/internal/truck"
)

var (
	// ErrUnavailable means no receipt reader is set up.
	ErrUnavailable = errors.New("no receipt reader is set up")
	// ErrBadPhoto means the photo isn't a JPEG the reader can take.
	ErrBadPhoto = errors.New("that isn't a JPEG photo of a sensible size")
	// ErrNoScan means the truck has no scan with that ID.
	ErrNoScan = errors.New("there's no such receipt scan")
)

const (
	// The phone shrinks photos to 1600 pixels; one far bigger isn't from it.
	largestPhotoSide = 6000
	// A vision model on the home server takes seconds, and longer to load
	// itself for the first photo; one taking this long isn't answering.
	readTimeout = 4 * time.Minute
	// How often the queue looks for photos it was told nothing about: ones
	// put back to try again later.
	checkEvery = 30 * time.Second
	// A reader that can't be reached is tried again after a minute, then
	// twice as long each time up to half an hour; after this many tries
	// (about an hour and a half) the scan is given up on.
	firstRetry   = time.Minute
	longestRetry = 30 * time.Minute
	mostAttempts = 8
	// Scans the owner hasn't used or thrown away go after two weeks.
	scansKept = 14 * 24 * time.Hour
)

// Why a scan couldn't be read, for the app to say.
const (
	failureNotAReceipt = "not_a_receipt"
	failureUnreadable  = "unreadable"
	failureUnreachable = "reader_unreachable"
	failurePhotoLost   = "photo_lost"
)

// Model reads a receipt's photo. *VisionModel is the real one.
type Model interface {
	Read(ctx context.Context, photo []byte) (Reading, error)
}

// Store keeps the scans. *store.Postgres and *store.Memory are the real ones.
type Store interface {
	QueueReceiptScan(ctx context.Context, vin string, scan store.ReceiptScan) (store.ReceiptScan, error)
	ReceiptScans(ctx context.Context, vin string) ([]store.ReceiptScan, error)
	ClaimReceiptScan(ctx context.Context, now time.Time) (store.ReceiptScan, bool, error)
	FinishReceiptScan(ctx context.Context, id int64, outcome store.ReceiptOutcome) error
	PutBackReceiptScan(ctx context.Context, id int64, tryAfter time.Time) error
	RequeueReceiptScans(ctx context.Context) error
	ForgetReceiptScan(ctx context.Context, vin string, id int64) (bool, error)
	ForgetReceiptScansBefore(ctx context.Context, before time.Time) error
}

// Truck is what scans need from the truck: which one it is, and its
// fill-ups to match a receipt with. *truck.Truck is the real one.
type Truck interface {
	VIN(ctx context.Context) (string, error)
	Fuel(ctx context.Context, now time.Time) (truck.FuelReport, error)
}

// Clock tells the time and waits. SystemClock is the real one.
type Clock interface {
	Now() time.Time
	After(wait time.Duration) <-chan time.Time
}

type SystemClock struct{}

func (SystemClock) Now() time.Time {
	return time.Now()
}

func (SystemClock) After(wait time.Duration) <-chan time.Time {
	return time.After(wait)
}

// Parts are what a Queue is built from. Model is nil when no reader is set
// up, which turns scanning off.
type Parts struct {
	Store  Store
	Truck  Truck
	Model  Model
	Clock  Clock
	Logger *slog.Logger
}

// Queue takes photos from the app, reads them one at a time in the
// background, and lists what they said.
type Queue struct {
	store  Store
	truck  Truck
	model  Model
	clock  Clock
	logger *slog.Logger
	wake   chan struct{}
}

func New(parts Parts) *Queue {
	return &Queue{
		store: parts.Store, truck: parts.Truck, model: parts.Model, clock: parts.Clock, logger: parts.Logger,
		wake: make(chan struct{}, 1),
	}
}

// ScanReceipt queues a photo to be read, for the spotted fill-up with
// fillUpID when the owner scanned it for one, and wakes the reader.
func (q *Queue) ScanReceipt(ctx context.Context, photo []byte, fillUpID *int64) (ScanView, error) {
	if q.model == nil {
		return ScanView{}, ErrUnavailable
	}
	if !isUsablePhoto(photo) {
		return ScanView{}, ErrBadPhoto
	}
	vin, err := q.truck.VIN(ctx)
	if err != nil {
		return ScanView{}, err
	}
	scan, err := q.store.QueueReceiptScan(ctx, vin, store.ReceiptScan{
		FillUpID: fillUpID, Photo: photo, ScannedAt: q.clock.Now().UTC().Truncate(time.Second),
	})
	if err != nil {
		return ScanView{}, err
	}
	q.wakeReader()
	return viewOf(scan), nil
}

// isUsablePhoto reads only the JPEG's header: the model reads the rest.
func isUsablePhoto(photo []byte) bool {
	config, format, err := image.DecodeConfig(bytes.NewReader(photo))
	return err == nil && format == "jpeg" &&
		config.Width > 0 && config.Height > 0 && config.Width <= largestPhotoSide && config.Height <= largestPhotoSide
}

func (q *Queue) wakeReader() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// ForgetReceipt deletes one of the truck's scans, once its numbers are in
// a fill-up or the owner threw it away.
func (q *Queue) ForgetReceipt(ctx context.Context, id int64) error {
	vin, err := q.truck.VIN(ctx)
	if err != nil {
		return err
	}
	found, err := q.store.ForgetReceiptScan(ctx, vin, id)
	if err != nil {
		return err
	}
	if !found {
		return ErrNoScan
	}
	return nil
}

// Run reads queued photos until ctx ends: when the app queues one, and
// every half minute for ones put back to try again. Without a model it
// does nothing.
func (q *Queue) Run(ctx context.Context) {
	if q.model == nil {
		return
	}
	if err := q.store.RequeueReceiptScans(ctx); err != nil {
		q.logger.Warn("Couldn't put receipts left half-read back in the queue", "error", err)
	}
	for {
		q.readDue(ctx)
		q.forgetOld(ctx)
		select {
		case <-ctx.Done():
			return
		case <-q.wake:
		case <-q.clock.After(checkEvery):
		}
	}
}

// readDue reads every scan that's due, one at a time: the model reads one
// photo at a time anyway.
func (q *Queue) readDue(ctx context.Context) {
	for ctx.Err() == nil {
		scan, found, err := q.store.ClaimReceiptScan(ctx, q.clock.Now())
		if err != nil {
			q.logger.Warn("Couldn't take a receipt from the queue", "error", err)
			return
		}
		if !found {
			return
		}
		q.read(ctx, scan)
	}
}

// read asks the model about one scan and keeps how it went. A reader that
// can't be reached or is in trouble is tried again later; an answer that
// isn't a reading isn't. A stop in the middle leaves the scan being read,
// and the next start puts it back.
func (q *Queue) read(ctx context.Context, scan store.ReceiptScan) {
	if scan.Photo == nil {
		q.fail(ctx, scan, failurePhotoLost, errors.New("the photo doesn't open with this sealing key"))
		return
	}
	readContext, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	reading, err := q.model.Read(readContext, scan.Photo)
	switch {
	case ctx.Err() != nil:
		return
	case errors.Is(err, ErrUnreadable):
		q.fail(ctx, scan, failureUnreadable, err)
	case err != nil && scan.Attempts >= mostAttempts:
		q.fail(ctx, scan, failureUnreachable, err)
	case err != nil:
		q.tryLater(ctx, scan, err)
	default:
		q.keepReading(ctx, scan, reading)
	}
}

func (q *Queue) keepReading(ctx context.Context, scan store.ReceiptScan, reading Reading) {
	numbers, found := reading.numbers()
	if !found {
		q.fail(ctx, scan, failureNotAReceipt, errors.New("no total, litres or price on it"))
		return
	}
	q.finish(ctx, scan, store.ReceiptOutcome{Status: store.ScanRead, Numbers: numbers})
	q.logger.Info("Read a receipt", "scan", scan.ID)
}

func (q *Queue) fail(ctx context.Context, scan store.ReceiptScan, failure string, cause error) {
	q.finish(ctx, scan, store.ReceiptOutcome{Status: store.ScanFailed, Failure: failure})
	q.logger.Warn("Couldn't read a receipt", "scan", scan.ID, "failure", failure, "error", cause)
}

func (q *Queue) finish(ctx context.Context, scan store.ReceiptScan, outcome store.ReceiptOutcome) {
	if err := q.store.FinishReceiptScan(ctx, scan.ID, outcome); err != nil {
		q.logger.Warn("Couldn't keep what a receipt said; it'll be read again", "scan", scan.ID, "error", err)
	}
}

func (q *Queue) tryLater(ctx context.Context, scan store.ReceiptScan, cause error) {
	wait := retryWait(scan.Attempts)
	q.logger.Warn("The receipt reader didn't answer; trying again later",
		"scan", scan.ID, "attempt", scan.Attempts, "wait", wait, "error", cause)
	if err := q.store.PutBackReceiptScan(ctx, scan.ID, q.clock.Now().Add(wait)); err != nil {
		q.logger.Warn("Couldn't put a receipt back in the queue", "scan", scan.ID, "error", err)
	}
}

// retryWait doubles from a minute with each attempt, up to half an hour.
func retryWait(attempts int) time.Duration {
	wait := firstRetry
	for try := 1; try < attempts && wait < longestRetry; try++ {
		wait *= 2
	}
	return min(wait, longestRetry)
}

func (q *Queue) forgetOld(ctx context.Context) {
	if err := q.store.ForgetReceiptScansBefore(ctx, q.clock.Now().Add(-scansKept)); err != nil {
		q.logger.Warn("Couldn't forget old receipts", "error", err)
	}
}
