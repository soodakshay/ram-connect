package store

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// A receipt scan waits to be read, is being read, has been read, or
// couldn't be.
const (
	ScanWaiting = "waiting"
	ScanReading = "reading"
	ScanRead    = "read"
	ScanFailed  = "failed"
)

// ReceiptScan is a photo of a fuel receipt and what became of it. Photo is
// there only while it waits or is being read, and only when claimed for
// reading; lists leave it out. FillUpID is the spotted fill-up it was
// taken for, if any.
type ReceiptScan struct {
	ID        int64
	FillUpID  *int64
	Status    string
	Photo     []byte
	Attempts  int
	TryAfter  time.Time
	ScannedAt time.Time
	Numbers   ReceiptNumbers
	Failure   string
}

// ReceiptNumbers is what the reader found on a receipt. Any of it can be
// missing. At is the date and time printed on it (2026-12-10T18:42), a
// wall time in no zone.
type ReceiptNumbers struct {
	TotalPaid     *float64
	Litres        *float64
	PricePerLitre *float64
	At            string
}

// ReceiptOutcome is how reading a scan ended: ScanRead with its numbers,
// or ScanFailed with a reason code.
type ReceiptOutcome struct {
	Status  string
	Numbers ReceiptNumbers
	Failure string
}

// receiptPhotoPurpose binds a photo's sealing to receipt scans, so it can't
// be opened as a trip, a note or a session.
var receiptPhotoPurpose = []byte("ram-connect receipt photo v1")

// QueueReceiptScan keeps a new scan, waiting to be read from when it was
// taken, with its photo sealed. It returns the scan with its ID.
func (p *Postgres) QueueReceiptScan(ctx context.Context, vin string, scan ReceiptScan) (ReceiptScan, error) {
	scan = waitingScan(scan)
	err := p.pool.QueryRow(ctx, `INSERT INTO receipt_scans (vin, fill_up_id, status, sealed_photo, try_after, scanned_at)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
		vin, scan.FillUpID, scan.Status, p.sealer.seal(receiptPhotoPurpose, scan.Photo), scan.TryAfter, scan.ScannedAt,
	).Scan(&scan.ID)
	if err != nil {
		return ReceiptScan{}, databaseTrouble("queueing a receipt", err)
	}
	return scan, nil
}

func waitingScan(scan ReceiptScan) ReceiptScan {
	scan.Status, scan.Attempts, scan.TryAfter = ScanWaiting, 0, scan.ScannedAt
	scan.Numbers, scan.Failure = ReceiptNumbers{}, ""
	return scan
}

// ReceiptScans returns the truck's scans, newest first, without photos.
func (p *Postgres) ReceiptScans(ctx context.Context, vin string) ([]ReceiptScan, error) {
	rows, _ := p.pool.Query(ctx, `SELECT id, fill_up_id, status, attempts, try_after, scanned_at,
			total_paid, litres, price_per_litre, receipt_time, failure
		FROM receipt_scans WHERE vin = $1 ORDER BY scanned_at DESC, id DESC`, vin)
	saved, err := pgx.CollectRows(rows, pgx.RowToStructByPos[savedReceiptScan])
	if err != nil {
		return nil, databaseTrouble("reading the receipt scans", err)
	}
	scans := make([]ReceiptScan, 0, len(saved))
	for _, row := range saved {
		scans = append(scans, row.scan())
	}
	return scans, nil
}

// savedReceiptScan is one row of receipt_scans as listed.
type savedReceiptScan struct {
	ID            int64
	FillUpID      *int64
	Status        string
	Attempts      int
	TryAfter      time.Time
	ScannedAt     time.Time
	TotalPaid     *float64
	Litres        *float64
	PricePerLitre *float64
	ReceiptTime   *string
	Failure       *string
}

func (row savedReceiptScan) scan() ReceiptScan {
	return ReceiptScan{
		ID: row.ID, FillUpID: row.FillUpID, Status: row.Status, Attempts: row.Attempts,
		TryAfter: row.TryAfter.UTC(), ScannedAt: row.ScannedAt.UTC(),
		Numbers: ReceiptNumbers{
			TotalPaid: row.TotalPaid, Litres: row.Litres, PricePerLitre: row.PricePerLitre, At: textOrEmpty(row.ReceiptTime),
		},
		Failure: textOrEmpty(row.Failure),
	}
}

func textOrEmpty(text *string) string {
	if text == nil {
		return ""
	}
	return *text
}

// ClaimReceiptScan takes the scan that has waited longest and is due by
// now, marks it being read and counts the attempt. Its photo comes back
// opened, or nil when it won't open (another key, or changed). It says
// whether any scan was due.
func (p *Postgres) ClaimReceiptScan(ctx context.Context, now time.Time) (ReceiptScan, bool, error) {
	var claimed savedReceiptScan
	var sealedPhoto []byte
	err := p.pool.QueryRow(ctx, `UPDATE receipt_scans SET status = $2, attempts = attempts + 1
		WHERE id = (SELECT id FROM receipt_scans WHERE status = $3 AND try_after <= $1
			ORDER BY try_after, id LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING id, fill_up_id, status, attempts, try_after, scanned_at, sealed_photo`,
		now, ScanReading, ScanWaiting,
	).Scan(&claimed.ID, &claimed.FillUpID, &claimed.Status, &claimed.Attempts, &claimed.TryAfter, &claimed.ScannedAt, &sealedPhoto)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ReceiptScan{}, false, nil
	case err != nil:
		return ReceiptScan{}, false, databaseTrouble("claiming a receipt to read", err)
	}
	scan := claimed.scan()
	scan.Photo, _ = p.sealer.open(receiptPhotoPurpose, sealedPhoto)
	return scan, true, nil
}

// FinishReceiptScan keeps how reading a scan ended and drops its photo.
func (p *Postgres) FinishReceiptScan(ctx context.Context, id int64, outcome ReceiptOutcome) error {
	numbers := outcome.Numbers
	_, err := p.pool.Exec(ctx, `UPDATE receipt_scans SET status = $2, sealed_photo = NULL,
			total_paid = $3, litres = $4, price_per_litre = $5, receipt_time = NULLIF($6, ''), failure = NULLIF($7, '')
		WHERE id = $1`,
		id, outcome.Status, numbers.TotalPaid, numbers.Litres, numbers.PricePerLitre, numbers.At, outcome.Failure)
	if err != nil {
		return databaseTrouble("keeping what a receipt said", err)
	}
	return nil
}

// PutBackReceiptScan sets a scan waiting again, to be tried after tryAfter.
func (p *Postgres) PutBackReceiptScan(ctx context.Context, id int64, tryAfter time.Time) error {
	_, err := p.pool.Exec(ctx, `UPDATE receipt_scans SET status = $2, try_after = $3 WHERE id = $1`,
		id, ScanWaiting, tryAfter)
	if err != nil {
		return databaseTrouble("putting a receipt back in the queue", err)
	}
	return nil
}

// RequeueReceiptScans sets every scan that was being read waiting again,
// for a server that stopped in the middle of reading one.
func (p *Postgres) RequeueReceiptScans(ctx context.Context) error {
	_, err := p.pool.Exec(ctx, `UPDATE receipt_scans SET status = $1 WHERE status = $2`, ScanWaiting, ScanReading)
	if err != nil {
		return databaseTrouble("putting unfinished receipts back in the queue", err)
	}
	return nil
}

// ForgetReceiptScan deletes one of the truck's scans, photo and all. It
// says whether the truck had such a scan.
func (p *Postgres) ForgetReceiptScan(ctx context.Context, vin string, id int64) (bool, error) {
	deleted, err := p.pool.Exec(ctx, `DELETE FROM receipt_scans WHERE vin = $1 AND id = $2`, vin, id)
	if err != nil {
		return false, databaseTrouble("forgetting a receipt", err)
	}
	return deleted.RowsAffected() == 1, nil
}

// ForgetReceiptScansBefore deletes every scan taken before before.
func (p *Postgres) ForgetReceiptScansBefore(ctx context.Context, before time.Time) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM receipt_scans WHERE scanned_at < $1`, before)
	if err != nil {
		return databaseTrouble("forgetting old receipts", err)
	}
	return nil
}

// keptReceiptScan is a scan in the memory store with the truck it's for.
type keptReceiptScan struct {
	vin  string
	scan ReceiptScan
}

func (m *Memory) QueueReceiptScan(_ context.Context, vin string, scan ReceiptScan) (ReceiptScan, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	m.lastReceiptScanID++
	scan = waitingScan(scan)
	scan.ID = m.lastReceiptScanID
	scan.Photo = slices.Clone(scan.Photo)
	m.receiptScans = append(m.receiptScans, keptReceiptScan{vin: vin, scan: scan})
	return scan, nil
}

func (m *Memory) ReceiptScans(_ context.Context, vin string) ([]ReceiptScan, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	scans := []ReceiptScan{}
	for _, kept := range m.receiptScans {
		if kept.vin == vin {
			listed := kept.scan
			listed.Photo = nil
			scans = append(scans, listed)
		}
	}
	slices.SortStableFunc(scans, newestScanFirst)
	return scans, nil
}

func newestScanFirst(a, b ReceiptScan) int {
	if byTime := b.ScannedAt.Compare(a.ScannedAt); byTime != 0 {
		return byTime
	}
	return cmp.Compare(b.ID, a.ID)
}

func (m *Memory) ClaimReceiptScan(_ context.Context, now time.Time) (ReceiptScan, bool, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	due := -1
	for index, kept := range m.receiptScans {
		if kept.scan.Status == ScanWaiting && !kept.scan.TryAfter.After(now) &&
			(due < 0 || kept.scan.TryAfter.Before(m.receiptScans[due].scan.TryAfter)) {
			due = index
		}
	}
	if due < 0 {
		return ReceiptScan{}, false, nil
	}
	claimed := &m.receiptScans[due].scan
	claimed.Status = ScanReading
	claimed.Attempts++
	scan := *claimed
	scan.Photo = slices.Clone(claimed.Photo)
	return scan, true, nil
}

func (m *Memory) FinishReceiptScan(_ context.Context, id int64, outcome ReceiptOutcome) error {
	m.changeReceiptScan(id, func(scan *ReceiptScan) {
		scan.Status, scan.Numbers, scan.Failure, scan.Photo = outcome.Status, outcome.Numbers, outcome.Failure, nil
	})
	return nil
}

func (m *Memory) PutBackReceiptScan(_ context.Context, id int64, tryAfter time.Time) error {
	m.changeReceiptScan(id, func(scan *ReceiptScan) {
		scan.Status, scan.TryAfter = ScanWaiting, tryAfter
	})
	return nil
}

func (m *Memory) RequeueReceiptScans(_ context.Context) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	for index := range m.receiptScans {
		if m.receiptScans[index].scan.Status == ScanReading {
			m.receiptScans[index].scan.Status = ScanWaiting
		}
	}
	return nil
}

func (m *Memory) ForgetReceiptScan(_ context.Context, vin string, id int64) (bool, error) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	before := len(m.receiptScans)
	m.receiptScans = slices.DeleteFunc(m.receiptScans, func(kept keptReceiptScan) bool {
		return kept.vin == vin && kept.scan.ID == id
	})
	return len(m.receiptScans) < before, nil
}

func (m *Memory) ForgetReceiptScansBefore(_ context.Context, before time.Time) error {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	m.receiptScans = slices.DeleteFunc(m.receiptScans, func(kept keptReceiptScan) bool {
		return kept.scan.ScannedAt.Before(before)
	})
	return nil
}

// changeReceiptScan changes the scan with that ID, if there is one.
func (m *Memory) changeReceiptScan(id int64, change func(scan *ReceiptScan)) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	for index := range m.receiptScans {
		if m.receiptScans[index].scan.ID == id {
			change(&m.receiptScans[index].scan)
		}
	}
}
