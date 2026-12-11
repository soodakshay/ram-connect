package store

import (
	"bytes"
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// receiptStore is what both stores do with receipt scans, so the same
// specs run on each.
type receiptStore interface {
	QueueReceiptScan(ctx context.Context, vin string, scan ReceiptScan) (ReceiptScan, error)
	ReceiptScans(ctx context.Context, vin string) ([]ReceiptScan, error)
	ClaimReceiptScan(ctx context.Context, now time.Time) (ReceiptScan, bool, error)
	FinishReceiptScan(ctx context.Context, id int64, outcome ReceiptOutcome) error
	PutBackReceiptScan(ctx context.Context, id int64, tryAfter time.Time) error
	RequeueReceiptScans(ctx context.Context) error
	ForgetReceiptScan(ctx context.Context, vin string, id int64) (bool, error)
	ForgetReceiptScansBefore(ctx context.Context, before time.Time) error
}

func amount(value float64) *float64 { return &value }
func fillUpID(value int64) *int64   { return &value }

// fakeReceiptPhoto is the start of a JPEG and some made-up bytes: the store
// keeps photos as they are and never looks inside.
var fakeReceiptPhoto = []byte{0xFF, 0xD8, 0xFF, 0xE0, 'f', 'a', 'k', 'e'}

func describeReceiptScans(name string, open func(ctx context.Context) receiptStore) bool {
	return Describe(name+" receipt scans", func() {
		const (
			firstVIN  = "FAKEVIN0000000001"
			secondVIN = "FAKEVIN0000000002"
		)
		var (
			receipts receiptStore
			ctx      context.Context
		)
		scannedAt := time.Date(2026, time.December, 10, 23, 45, 0, 0, time.UTC)
		readNumbers := ReceiptNumbers{
			TotalPaid: amount(65.83), Litres: amount(45.123), PricePerLitre: amount(1.459), At: "2026-12-10T18:42",
		}

		BeforeEach(func() {
			ctx = context.Background()
			receipts = open(ctx)
		})

		queue := func(vin string, at time.Time) ReceiptScan {
			scan, err := receipts.QueueReceiptScan(ctx, vin, ReceiptScan{Photo: fakeReceiptPhoto, ScannedAt: at})
			Expect(err).NotTo(HaveOccurred())
			return scan
		}
		scansOf := func(vin string) []ReceiptScan {
			scans, err := receipts.ReceiptScans(ctx, vin)
			Expect(err).NotTo(HaveOccurred())
			return scans
		}
		claim := func(now time.Time) (ReceiptScan, bool) {
			scan, found, err := receipts.ClaimReceiptScan(ctx, now)
			Expect(err).NotTo(HaveOccurred())
			return scan, found
		}

		It("has no scans before any are queued", func() {
			Expect(scansOf(firstVIN)).To(BeEmpty())
			_, found := claim(scannedAt)
			Expect(found).To(BeFalse())
		})

		It("queues a scan waiting from when it was taken, with an ID and the fill-up it's for", func() {
			scan, err := receipts.QueueReceiptScan(ctx, firstVIN, ReceiptScan{
				Photo: fakeReceiptPhoto, ScannedAt: scannedAt, FillUpID: fillUpID(1733881320),
				Status: ScanRead, Attempts: 3, Failure: "left over",
			})
			Expect(err).NotTo(HaveOccurred())

			Expect(scan.ID).NotTo(BeZero())
			Expect(scan.Status).To(Equal(ScanWaiting))
			Expect(scan.Attempts).To(BeZero())
			Expect(scan.TryAfter).To(Equal(scannedAt))
			Expect(scan.Failure).To(BeEmpty())
			Expect(scansOf(firstVIN)).To(Equal([]ReceiptScan{{
				ID: scan.ID, FillUpID: fillUpID(1733881320), Status: ScanWaiting, TryAfter: scannedAt, ScannedAt: scannedAt,
			}}))
		})

		It("lists a truck's scans newest first, without photos, and none of another truck's", func() {
			older := queue(firstVIN, scannedAt)
			newer := queue(firstVIN, scannedAt.Add(time.Hour))
			alsoNewer := queue(firstVIN, scannedAt.Add(time.Hour))
			queue(secondVIN, scannedAt)

			scans := scansOf(firstVIN)
			Expect([]int64{scans[0].ID, scans[1].ID, scans[2].ID}).To(Equal([]int64{alsoNewer.ID, newer.ID, older.ID}))
			for _, scan := range scans {
				Expect(scan.Photo).To(BeNil())
			}
		})

		It("claims the scan that has waited longest, with its photo, and counts the attempt", func() {
			later := queue(firstVIN, scannedAt.Add(time.Minute))
			first := queue(secondVIN, scannedAt)

			scan, found := claim(scannedAt.Add(time.Hour))

			Expect(found).To(BeTrue())
			Expect(scan.ID).To(Equal(first.ID))
			Expect(scan.Status).To(Equal(ScanReading))
			Expect(scan.Attempts).To(Equal(1))
			Expect(scan.Photo).To(Equal(fakeReceiptPhoto))
			next, _ := claim(scannedAt.Add(time.Hour))
			Expect(next.ID).To(Equal(later.ID))
		})

		It("claims the first queued of two that are due together", func() {
			first := queue(firstVIN, scannedAt)
			queue(firstVIN, scannedAt)

			scan, _ := claim(scannedAt)

			Expect(scan.ID).To(Equal(first.ID))
		})

		It("claims nothing that isn't due yet, or is already being read", func() {
			queue(firstVIN, scannedAt)
			_, found := claim(scannedAt.Add(-time.Second))
			Expect(found).To(BeFalse())

			claim(scannedAt)
			_, foundAgain := claim(scannedAt.Add(time.Hour))
			Expect(foundAgain).To(BeFalse())
		})

		It("keeps what a receipt said and drops its photo", func() {
			queued := queue(firstVIN, scannedAt)
			claimed, _ := claim(scannedAt)

			Expect(receipts.FinishReceiptScan(ctx, claimed.ID, ReceiptOutcome{Status: ScanRead, Numbers: readNumbers})).To(Succeed())

			Expect(scansOf(firstVIN)).To(Equal([]ReceiptScan{{
				ID: queued.ID, Status: ScanRead, Attempts: 1, TryAfter: scannedAt, ScannedAt: scannedAt, Numbers: readNumbers,
			}}))
			_, found := claim(scannedAt.Add(time.Hour))
			Expect(found).To(BeFalse())
		})

		It("keeps why a receipt couldn't be read", func() {
			queued := queue(firstVIN, scannedAt)
			claim(scannedAt)

			Expect(receipts.FinishReceiptScan(ctx, queued.ID, ReceiptOutcome{Status: ScanFailed, Failure: "not_a_receipt"})).To(Succeed())

			scan := scansOf(firstVIN)[0]
			Expect(scan.Status).To(Equal(ScanFailed))
			Expect(scan.Failure).To(Equal("not_a_receipt"))
			Expect(scan.Numbers).To(Equal(ReceiptNumbers{}))
		})

		It("puts a scan back to be tried again later, keeping its photo", func() {
			queued := queue(firstVIN, scannedAt)
			claim(scannedAt)

			Expect(receipts.PutBackReceiptScan(ctx, queued.ID, scannedAt.Add(2*time.Minute))).To(Succeed())

			_, tooSoon := claim(scannedAt.Add(time.Minute))
			Expect(tooSoon).To(BeFalse())
			scan, found := claim(scannedAt.Add(2 * time.Minute))
			Expect(found).To(BeTrue())
			Expect(scan.Attempts).To(Equal(2))
			Expect(scan.Photo).To(Equal(fakeReceiptPhoto))
		})

		It("sets scans that were being read waiting again, and leaves finished ones", func() {
			stuck := queue(firstVIN, scannedAt)
			done := queue(firstVIN, scannedAt.Add(time.Minute))
			claim(scannedAt)
			claim(scannedAt.Add(time.Minute))
			Expect(receipts.FinishReceiptScan(ctx, done.ID, ReceiptOutcome{Status: ScanRead, Numbers: readNumbers})).To(Succeed())

			Expect(receipts.RequeueReceiptScans(ctx)).To(Succeed())

			scan, found := claim(scannedAt.Add(time.Hour))
			Expect(found).To(BeTrue())
			Expect(scan.ID).To(Equal(stuck.ID))
			Expect(scansOf(firstVIN)[0].Status).To(Equal(ScanRead))
		})

		It("forgets one of the truck's scans, but not another truck's", func() {
			kept := queue(firstVIN, scannedAt)
			forgotten := queue(firstVIN, scannedAt.Add(time.Minute))

			wasThere, err := receipts.ForgetReceiptScan(ctx, firstVIN, forgotten.ID)
			Expect(err).NotTo(HaveOccurred())
			Expect(wasThere).To(BeTrue())
			otherTruck, err := receipts.ForgetReceiptScan(ctx, secondVIN, kept.ID)
			Expect(err).NotTo(HaveOccurred())
			Expect(otherTruck).To(BeFalse())

			Expect(scansOf(firstVIN)).To(HaveLen(1))
			Expect(scansOf(firstVIN)[0].ID).To(Equal(kept.ID))
		})

		It("forgets every truck's scans taken before a time", func() {
			queue(firstVIN, scannedAt.Add(-time.Hour))
			queue(secondVIN, scannedAt.Add(-time.Minute))
			kept := queue(firstVIN, scannedAt)

			Expect(receipts.ForgetReceiptScansBefore(ctx, scannedAt)).To(Succeed())

			Expect(scansOf(firstVIN)).To(HaveLen(1))
			Expect(scansOf(firstVIN)[0].ID).To(Equal(kept.ID))
			Expect(scansOf(secondVIN)).To(BeEmpty())
		})

		It("does nothing to a scan that isn't there", func() {
			Expect(receipts.FinishReceiptScan(ctx, 404, ReceiptOutcome{Status: ScanRead})).To(Succeed())
			Expect(receipts.PutBackReceiptScan(ctx, 404, scannedAt)).To(Succeed())
			Expect(scansOf(firstVIN)).To(BeEmpty())
		})
	})
}

var _ = describeReceiptScans("Memory", func(context.Context) receiptStore {
	return NewMemory()
})

var _ = describeReceiptScans("Postgres", func(ctx context.Context) receiptStore {
	return openEmptyReceiptScans(ctx)
})

func openEmptyReceiptScans(ctx context.Context) *Postgres {
	postgres, err := OpenPostgres(ctx, testDatabaseURL, testSealingKey)
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(postgres.Close)
	_, err = postgres.pool.Exec(ctx, `TRUNCATE receipt_scans`)
	Expect(err).NotTo(HaveOccurred())
	return postgres
}

var _ = Describe("Postgres receipt photos", func() {
	var (
		ctx      context.Context
		postgres *Postgres
	)
	scannedAt := time.Date(2026, time.December, 10, 23, 45, 0, 0, time.UTC)

	BeforeEach(func() {
		ctx = context.Background()
		postgres = openEmptyReceiptScans(ctx)
	})

	sealedPhotoOf := func(id int64) []byte {
		var sealed []byte
		Expect(postgres.pool.QueryRow(ctx, `SELECT sealed_photo FROM receipt_scans WHERE id = $1`, id).Scan(&sealed)).To(Succeed())
		return sealed
	}

	It("keeps a photo sealed, never as it was taken", func() {
		scan, err := postgres.QueueReceiptScan(ctx, "FAKEVIN0000000001", ReceiptScan{Photo: fakeReceiptPhoto, ScannedAt: scannedAt})
		Expect(err).NotTo(HaveOccurred())

		sealed := sealedPhotoOf(scan.ID)
		Expect(sealed).NotTo(BeEmpty())
		Expect(bytes.Contains(sealed, fakeReceiptPhoto)).To(BeFalse())
	})

	It("drops the photo from the database once the receipt is read", func() {
		scan, err := postgres.QueueReceiptScan(ctx, "FAKEVIN0000000001", ReceiptScan{Photo: fakeReceiptPhoto, ScannedAt: scannedAt})
		Expect(err).NotTo(HaveOccurred())

		Expect(postgres.FinishReceiptScan(ctx, scan.ID, ReceiptOutcome{Status: ScanFailed, Failure: "unreadable"})).To(Succeed())

		Expect(sealedPhotoOf(scan.ID)).To(BeNil())
	})

	It("claims a scan whose photo won't open with no photo", func() {
		scan, err := postgres.QueueReceiptScan(ctx, "FAKEVIN0000000001", ReceiptScan{Photo: fakeReceiptPhoto, ScannedAt: scannedAt})
		Expect(err).NotTo(HaveOccurred())
		_, err = postgres.pool.Exec(ctx, `UPDATE receipt_scans SET sealed_photo = $1 WHERE id = $2`,
			postgres.sealer.seal(tripPurpose, fakeReceiptPhoto), scan.ID)
		Expect(err).NotTo(HaveOccurred())

		claimed, found, err := postgres.ClaimReceiptScan(ctx, scannedAt)

		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeTrue())
		Expect(claimed.Photo).To(BeNil())
	})
})

var _ = Describe("Postgres receipt scans when the database has gone away", func() {
	It("says what it was doing", func() {
		ctx := context.Background()
		postgres := openEmptyReceiptScans(ctx)
		postgres.Close()
		const vin = "FAKEVIN0000000001"
		now := time.Now()

		_, queueErr := postgres.QueueReceiptScan(ctx, vin, ReceiptScan{Photo: fakeReceiptPhoto, ScannedAt: now})
		_, listErr := postgres.ReceiptScans(ctx, vin)
		_, _, claimErr := postgres.ClaimReceiptScan(ctx, now)
		finishErr := postgres.FinishReceiptScan(ctx, 1, ReceiptOutcome{Status: ScanRead})
		putBackErr := postgres.PutBackReceiptScan(ctx, 1, now)
		requeueErr := postgres.RequeueReceiptScans(ctx)
		_, forgetErr := postgres.ForgetReceiptScan(ctx, vin, 1)
		forgetOldErr := postgres.ForgetReceiptScansBefore(ctx, now)

		Expect(queueErr).To(MatchError(ContainSubstring("queueing a receipt")))
		Expect(listErr).To(MatchError(ContainSubstring("reading the receipt scans")))
		Expect(claimErr).To(MatchError(ContainSubstring("claiming a receipt to read")))
		Expect(finishErr).To(MatchError(ContainSubstring("keeping what a receipt said")))
		Expect(putBackErr).To(MatchError(ContainSubstring("putting a receipt back in the queue")))
		Expect(requeueErr).To(MatchError(ContainSubstring("putting unfinished receipts back in the queue")))
		Expect(forgetErr).To(MatchError(ContainSubstring("forgetting a receipt")))
		Expect(forgetOldErr).To(MatchError(ContainSubstring("forgetting old receipts")))
		for _, err := range []error{queueErr, listErr, claimErr, finishErr, putBackErr, requeueErr, forgetErr, forgetOldErr} {
			Expect(err).To(MatchError(ErrUnavailable))
		}
	})
})
