package receipt_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/receipt"
	"ram-connect/internal/store"
	"ram-connect/internal/truck"
	"ram-connect/internal/uconnect"
)

const fakeVIN = "FAKEVIN0000000001"

// fakeModel answers each Read with the next of its answers, or the last
// one again, and remembers the photos it was shown. A nil reading in an
// answer means its error.
type fakeModel struct {
	mutex   sync.Mutex
	answers []modelAnswer
	photos  [][]byte
	// waitForStop makes Read wait until its context ends.
	waitForStop bool
}

type modelAnswer struct {
	reading receipt.Reading
	err     error
}

func (m *fakeModel) Read(ctx context.Context, photo []byte) (receipt.Reading, error) {
	m.mutex.Lock()
	m.photos = append(m.photos, photo)
	answer := m.answers[min(len(m.photos), len(m.answers))-1]
	waitForStop := m.waitForStop
	m.mutex.Unlock()
	if waitForStop {
		<-ctx.Done()
		return receipt.Reading{}, ctx.Err()
	}
	return answer.reading, answer.err
}

func (m *fakeModel) answerWith(answers ...modelAnswer) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	m.answers = answers
}

func (m *fakeModel) shown() int {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	return len(m.photos)
}

type fakeTruck struct {
	vinError  error
	report    truck.FuelReport
	fuelError error
	fuelAsked []time.Time
}

func (t *fakeTruck) VIN(context.Context) (string, error) {
	return fakeVIN, t.vinError
}

func (t *fakeTruck) Fuel(_ context.Context, now time.Time) (truck.FuelReport, error) {
	t.fuelAsked = append(t.fuelAsked, now)
	return t.report, t.fuelError
}

// fakeClock stands still until moved. After hands back one channel the
// specs send on to make the queue look again, and remembers each wait.
type fakeClock struct {
	mutex sync.Mutex
	now   time.Time
	waits []time.Duration
	tick  chan time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return c.now
}

func (c *fakeClock) After(wait time.Duration) <-chan time.Time {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.waits = append(c.waits, wait)
	return c.tick
}

func (c *fakeClock) move(by time.Duration) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.now = c.now.Add(by)
}

func (c *fakeClock) waited() []time.Duration {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return append([]time.Duration{}, c.waits...)
}

// troubledStore is the memory store with errors put in where a spec wants
// them.
type troubledStore struct {
	*store.Memory
	queueError, listError, claimError, finishError error
	putBackError, requeueError, forgetError        error
	forgetOldError                                 error
}

func (s *troubledStore) QueueReceiptScan(ctx context.Context, vin string, scan store.ReceiptScan) (store.ReceiptScan, error) {
	if s.queueError != nil {
		return store.ReceiptScan{}, s.queueError
	}
	return s.Memory.QueueReceiptScan(ctx, vin, scan)
}

func (s *troubledStore) ReceiptScans(ctx context.Context, vin string) ([]store.ReceiptScan, error) {
	if s.listError != nil {
		return nil, s.listError
	}
	return s.Memory.ReceiptScans(ctx, vin)
}

func (s *troubledStore) ClaimReceiptScan(ctx context.Context, now time.Time) (store.ReceiptScan, bool, error) {
	if s.claimError != nil {
		return store.ReceiptScan{}, false, s.claimError
	}
	return s.Memory.ClaimReceiptScan(ctx, now)
}

func (s *troubledStore) FinishReceiptScan(ctx context.Context, id int64, outcome store.ReceiptOutcome) error {
	if s.finishError != nil {
		return s.finishError
	}
	return s.Memory.FinishReceiptScan(ctx, id, outcome)
}

func (s *troubledStore) PutBackReceiptScan(ctx context.Context, id int64, tryAfter time.Time) error {
	if s.putBackError != nil {
		return s.putBackError
	}
	return s.Memory.PutBackReceiptScan(ctx, id, tryAfter)
}

func (s *troubledStore) RequeueReceiptScans(ctx context.Context) error {
	if s.requeueError != nil {
		return s.requeueError
	}
	return s.Memory.RequeueReceiptScans(ctx)
}

func (s *troubledStore) ForgetReceiptScan(ctx context.Context, vin string, id int64) (bool, error) {
	if s.forgetError != nil {
		return false, s.forgetError
	}
	return s.Memory.ForgetReceiptScan(ctx, vin, id)
}

func (s *troubledStore) ForgetReceiptScansBefore(ctx context.Context, before time.Time) error {
	if s.forgetOldError != nil {
		return s.forgetOldError
	}
	return s.Memory.ForgetReceiptScansBefore(ctx, before)
}

// syncBuffer is a log that the queue's goroutine writes while a spec reads.
type syncBuffer struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (b *syncBuffer) Write(data []byte) (int, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.buffer.Write(data)
}

func (b *syncBuffer) String() string {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.buffer.String()
}

func number(value float64) *float64 { return &value }
func id(value int64) *int64         { return &value }

var errReaderDown = errors.New("dial tcp 10.0.2.2:1234: connect: connection refused")

var receiptOnThePump = receipt.Reading{
	IsFuelReceipt: true, TotalPaid: 65.83, Volume: 45.123, VolumeUnit: "litres",
	PricePerUnit: 1.459, Date: "2026-12-10", Time: "18:42",
}

var _ = Describe("The receipt queue", func() {
	var (
		memory    *troubledStore
		model     *fakeModel
		ramTruck  *fakeTruck
		clock     *fakeClock
		logs      *syncBuffer
		queue     *receipt.Queue
		ctx       context.Context
		photo     []byte
		scannedAt time.Time
	)

	newQueue := func(withModel bool) *receipt.Queue {
		parts := receipt.Parts{
			Store: memory, Truck: ramTruck, Clock: clock, Logger: slog.New(slog.NewTextHandler(logs, nil)),
		}
		if withModel {
			parts.Model = model
		}
		return receipt.New(parts)
	}

	BeforeEach(func() {
		memory = &troubledStore{Memory: store.NewMemory()}
		model = &fakeModel{answers: []modelAnswer{{reading: receiptOnThePump}}}
		ramTruck = &fakeTruck{report: truck.FuelReport{Currency: "CAD"}}
		scannedAt = time.Date(2026, time.December, 10, 23, 45, 30, 0, time.UTC)
		clock = &fakeClock{now: scannedAt, tick: make(chan time.Time)}
		logs = &syncBuffer{}
		queue = newQueue(true)
		ctx = context.Background()
		photo = fakePhoto(40, 60)
	})

	scansOf := func() []store.ReceiptScan {
		scans, err := memory.Memory.ReceiptScans(ctx, fakeVIN)
		Expect(err).NotTo(HaveOccurred())
		return scans
	}
	scan := func(fillUp *int64) receipt.ScanView {
		view, err := queue.ScanReceipt(ctx, photo, fillUp)
		Expect(err).NotTo(HaveOccurred())
		return view
	}
	listed := func() receipt.ScanList {
		list, err := queue.Receipts(ctx, clock.Now())
		Expect(err).NotTo(HaveOccurred())
		return list
	}
	statusOf := func(scanID int64) func() string {
		return func() string {
			for _, saved := range scansOf() {
				if saved.ID == scanID {
					return saved.Status
				}
			}
			return "gone"
		}
	}
	run := func() {
		running, stop := context.WithCancel(ctx)
		stopped := make(chan struct{})
		go func() {
			queue.Run(running)
			close(stopped)
		}()
		DeferCleanup(func() {
			stop()
			Eventually(stopped).Should(BeClosed())
		})
	}
	lookAgain := func() {
		Eventually(clock.tick).Should(BeSent(scannedAt))
	}

	Describe("taking a photo", func() {
		It("queues it for the truck, waiting, with the fill-up it's for", func() {
			view := scan(id(1733881320))

			Expect(view).To(Equal(receipt.ScanView{
				ID: view.ID, Status: store.ScanWaiting, ScannedAt: scannedAt.Truncate(time.Second), FillUpID: id(1733881320),
			}))
			Expect(scansOf()).To(HaveLen(1))
			Expect(scansOf()[0].FillUpID).To(Equal(id(1733881320)))
		})

		DescribeTable("turns down a photo that isn't a JPEG of a sensible size",
			func(badPhoto func() []byte) {
				_, err := queue.ScanReceipt(ctx, badPhoto(), nil)

				Expect(err).To(MatchError(receipt.ErrBadPhoto))
				Expect(scansOf()).To(BeEmpty())
			},
			Entry("a PNG", fakePNG),
			Entry("not a picture", func() []byte { return []byte("not a photo") }),
			Entry("far wider than the phone sends", func() []byte { return fakePhoto(6001, 1) }),
			Entry("far taller than the phone sends", func() []byte { return fakePhoto(1, 6001) }),
		)

		It("takes nothing when no reader is set up", func() {
			queue = newQueue(false)

			_, err := queue.ScanReceipt(ctx, photo, nil)

			Expect(err).To(MatchError(receipt.ErrUnavailable))
		})

		It("passes on why the truck isn't known", func() {
			ramTruck.vinError = uconnect.ErrSessionExpired

			_, err := queue.ScanReceipt(ctx, photo, nil)

			Expect(err).To(MatchError(uconnect.ErrSessionExpired))
		})

		It("passes on trouble keeping it", func() {
			memory.queueError = store.ErrUnavailable

			_, err := queue.ScanReceipt(ctx, photo, nil)

			Expect(err).To(MatchError(store.ErrUnavailable))
		})
	})

	Describe("reading in the background", func() {
		It("reads a photo as soon as it's taken, keeps the numbers and drops the photo", func() {
			run()
			view := scan(nil)

			Eventually(statusOf(view.ID)).Should(Equal(store.ScanRead))
			Expect(model.photos).To(Equal([][]byte{photo}))
			Expect(scansOf()[0].Numbers).To(Equal(store.ReceiptNumbers{
				TotalPaid: number(65.83), Litres: number(45.123), PricePerLitre: number(1.459), At: "2026-12-10T18:42",
			}))
			Eventually(logs.String).Should(ContainSubstring("Read a receipt"))
		})

		It("reads photos queued while it was stopped", func() {
			waiting := scan(nil)

			run()

			Eventually(statusOf(waiting.ID)).Should(Equal(store.ScanRead))
		})

		It("turns gallons into litres and cents into whole money", func() {
			model.answers = []modelAnswer{{reading: receipt.Reading{
				IsFuelReceipt: true, TotalPaid: 42.70, Volume: 12.345, VolumeUnit: "gallons", PricePerUnit: 345.9, PriceInCents: true,
			}}}
			view := scan(nil)

			run()

			Eventually(statusOf(view.ID)).Should(Equal(store.ScanRead))
			Expect(scansOf()[0].Numbers).To(Equal(store.ReceiptNumbers{
				TotalPaid: number(42.70), Litres: number(46.731), PricePerLitre: number(0.914),
			}))
		})

		It("works out the price per litre from the total and litres when only those are shown", func() {
			model.answers = []modelAnswer{{reading: receipt.Reading{
				IsFuelReceipt: true, TotalPaid: 88.03, Volume: 53.712, VolumeUnit: "litres",
			}}}
			view := scan(nil)

			run()

			Eventually(statusOf(view.ID)).Should(Equal(store.ScanRead))
			Expect(scansOf()[0].Numbers).To(Equal(store.ReceiptNumbers{
				TotalPaid: number(88.03), Litres: number(53.712), PricePerLitre: number(1.639),
			}))
		})

		It("leaves out numbers no fill-up could have, and takes a date with no time at noon", func() {
			model.answers = []modelAnswer{{reading: receipt.Reading{
				IsFuelReceipt: true, TotalPaid: 150000, Volume: 0.5, PricePerUnit: 1.459, Date: "2026-12-10", Time: "6pm",
			}}}
			view := scan(nil)

			run()

			Eventually(statusOf(view.ID)).Should(Equal(store.ScanRead))
			Expect(scansOf()[0].Numbers).To(Equal(store.ReceiptNumbers{PricePerLitre: number(1.459), At: "2026-12-10T12:00"}))
		})

		It("keeps no time when the date isn't a real one", func() {
			model.answers = []modelAnswer{{reading: receipt.Reading{
				IsFuelReceipt: true, TotalPaid: 65.83, Date: "2026-02-31", Time: "18:42",
			}}}
			view := scan(nil)

			run()

			Eventually(statusOf(view.ID)).Should(Equal(store.ScanRead))
			Expect(scansOf()[0].Numbers.At).To(BeEmpty())
		})

		DescribeTable("gives up on a photo that isn't a fill-up",
			func(reading receipt.Reading) {
				model.answers = []modelAnswer{{reading: reading}}
				view := scan(nil)

				run()

				Eventually(statusOf(view.ID)).Should(Equal(store.ScanFailed))
				Expect(scansOf()[0].Failure).To(Equal("not_a_receipt"))
			},
			Entry("one the model says isn't a receipt", receipt.Reading{TotalPaid: 12.50}),
			Entry("a receipt with nothing usable on it", receipt.Reading{IsFuelReceipt: true, Date: "2026-12-10"}),
		)

		It("gives up on a photo the model answered about with something that isn't a reading", func() {
			model.answers = []modelAnswer{{err: receipt.ErrUnreadable}}
			view := scan(nil)

			run()

			Eventually(statusOf(view.ID)).Should(Equal(store.ScanFailed))
			Expect(scansOf()[0].Failure).To(Equal("unreadable"))
		})

		It("gives up on a photo that won't open", func() {
			_, err := memory.Memory.QueueReceiptScan(ctx, fakeVIN, store.ReceiptScan{ScannedAt: scannedAt})
			Expect(err).NotTo(HaveOccurred())

			run()

			Eventually(func() string { return scansOf()[0].Failure }).Should(Equal("photo_lost"))
			Expect(model.shown()).To(BeZero())
		})

		It("tries an unreachable reader again after a minute, then twice as long each time up to half an hour", func() {
			model.answers = []modelAnswer{{err: errReaderDown}}
			view := scan(nil)
			run()

			var tryAfters []time.Duration
			for attempt := 1; attempt <= 7; attempt++ {
				Eventually(model.shown).Should(Equal(attempt))
				Eventually(func() time.Time { return scansOf()[0].TryAfter }).ShouldNot(Equal(clock.Now()))
				tryAfter := scansOf()[0].TryAfter
				tryAfters = append(tryAfters, tryAfter.Sub(clock.Now()))
				Expect(statusOf(view.ID)()).To(Equal(store.ScanWaiting))
				clock.move(tryAfter.Sub(clock.Now()))
				lookAgain()
			}

			Expect(tryAfters).To(Equal([]time.Duration{
				time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 30 * time.Minute, 30 * time.Minute,
			}))
			Eventually(statusOf(view.ID)).Should(Equal(store.ScanFailed))
			Expect(model.shown()).To(Equal(8))
			Expect(scansOf()[0].Failure).To(Equal("reader_unreachable"))
			Expect(logs.String()).To(ContainSubstring("trying again later"))
		})

		It("reads a photo that's due when it looks again on its own, every half minute", func() {
			model.answers = []modelAnswer{{err: errReaderDown}, {reading: receiptOnThePump}}
			view := scan(nil)
			run()
			// The retry is written after the model answers; moving the clock
			// before then would put it a minute later.
			Eventually(logs.String).Should(ContainSubstring("trying again later"))

			clock.move(time.Minute)
			lookAgain()

			Eventually(statusOf(view.ID)).Should(Equal(store.ScanRead))
			Expect(clock.waited()).To(ContainElement(30 * time.Second))
		})

		It("leaves a photo it was reading when it stops, and reads it again on the next start", func() {
			model.waitForStop = true
			view := scan(nil)
			running, stop := context.WithCancel(ctx)
			stopped := make(chan struct{})
			go func() {
				queue.Run(running)
				close(stopped)
			}()
			Eventually(model.shown).Should(Equal(1))

			stop()
			Eventually(stopped).Should(BeClosed())
			Expect(statusOf(view.ID)()).To(Equal(store.ScanReading))

			model.mutex.Lock()
			model.waitForStop = false
			model.mutex.Unlock()
			run()
			Eventually(statusOf(view.ID)).Should(Equal(store.ScanRead))
		})

		It("forgets scans more than two weeks old", func() {
			old := scan(nil)
			clock.move(15 * 24 * time.Hour)

			run()

			Eventually(statusOf(old.ID)).Should(Equal("gone"))
		})

		It("does nothing without a reader", func() {
			_, err := memory.Memory.QueueReceiptScan(ctx, fakeVIN, store.ReceiptScan{Photo: photo, ScannedAt: scannedAt})
			Expect(err).NotTo(HaveOccurred())
			queue = newQueue(false)

			queue.Run(ctx)

			Expect(scansOf()[0].Status).To(Equal(store.ScanWaiting))
		})

		It("notes trouble with the store and carries on", func() {
			memory.requeueError = store.ErrUnavailable
			memory.forgetOldError = store.ErrUnavailable
			memory.claimError = store.ErrUnavailable

			run()

			Eventually(logs.String).Should(ContainSubstring("Couldn't put receipts left half-read back in the queue"))
			Eventually(logs.String).Should(ContainSubstring("Couldn't take a receipt from the queue"))
			Eventually(logs.String).Should(ContainSubstring("Couldn't forget old receipts"))
		})

		It("notes when it can't keep what a receipt said", func() {
			memory.finishError = store.ErrUnavailable
			scan(nil)

			run()

			Eventually(logs.String).Should(ContainSubstring("Couldn't keep what a receipt said"))
		})

		It("notes when it can't put a receipt back in the queue", func() {
			memory.putBackError = store.ErrUnavailable
			model.answers = []modelAnswer{{err: errReaderDown}}
			scan(nil)

			run()

			Eventually(logs.String).Should(ContainSubstring("Couldn't put a receipt back in the queue"))
		})

		It("never logs what was on a receipt", func() {
			model.answers = []modelAnswer{{reading: receiptOnThePump}}
			view := scan(nil)

			run()

			Eventually(statusOf(view.ID)).Should(Equal(store.ScanRead))
			Expect(logs.String()).NotTo(ContainSubstring("65.83"))
			Expect(logs.String()).NotTo(ContainSubstring("45.123"))
		})
	})

	Describe("listing the scans", func() {
		var running bool
		// readScan has the one background reader read a photo into reading.
		readScan := func(reading receipt.Reading, fillUp *int64) receipt.ScanView {
			model.answerWith(modelAnswer{reading: reading})
			view := scan(fillUp)
			if !running {
				run()
				running = true
			}
			Eventually(statusOf(view.ID)).Should(Equal(store.ScanRead))
			return view
		}
		spotted := func(fillUpID int64, at time.Time) truck.FillUpView {
			return truck.FillUpView{ID: fillUpID, At: at}
		}
		local := func(text string) time.Time {
			at, err := time.ParseInLocation("2006-01-02T15:04", text, time.Local)
			Expect(err).NotTo(HaveOccurred())
			return at
		}

		BeforeEach(func() {
			running = false
			clock.now = local("2026-12-10T23:45")
		})

		It("says scanning is off, and asks nothing, without a reader", func() {
			queue = newQueue(false)

			Expect(listed()).To(Equal(receipt.ScanList{Scans: []receipt.ScanView{}}))
			Expect(ramTruck.fuelAsked).To(BeEmpty())
		})

		It("lists scans still waiting, without reading the fill-ups", func() {
			waiting := scan(nil)

			Expect(listed()).To(Equal(receipt.ScanList{Available: true, Scans: []receipt.ScanView{waiting}}))
			Expect(ramTruck.fuelAsked).To(BeEmpty())
		})

		It("lists a scan that couldn't be read with why", func() {
			model.answerWith(modelAnswer{err: receipt.ErrUnreadable})
			view := scan(nil)
			run()
			Eventually(statusOf(view.ID)).Should(Equal(store.ScanFailed))

			Expect(listed().Scans[0].Failure).To(Equal("unreadable"))
		})

		It("lists a read scan's numbers, its printed time, and whether they add up", func() {
			view := readScan(receiptOnThePump, nil)

			Expect(listed().Scans).To(Equal([]receipt.ScanView{{
				ID: view.ID, Status: store.ScanRead, ScannedAt: view.ScannedAt,
				TotalPaid: number(65.83), Litres: number(45.123), PricePerLitre: number(1.459),
				At: "2026-12-10T18:42", AddsUp: true,
			}}))
			Expect(ramTruck.fuelAsked).To(Equal([]time.Time{clock.Now()}))
		})

		It("doesn't say numbers add up when they don't, or when one is missing", func() {
			discounted := receiptOnThePump
			discounted.TotalPaid = 63.57
			readScan(discounted, nil)
			noLitres := receiptOnThePump
			noLitres.Volume = 0
			readScan(noLitres, nil)

			for _, view := range listed().Scans {
				Expect(view.AddsUp).To(BeFalse())
			}
		})

		DescribeTable("turns a pump's cents a litre into whole money, except in rupees",
			func(currency string, printed float64, expected *float64) {
				ramTruck.report.Currency = currency
				pumpScreen := receiptOnThePump
				pumpScreen.PricePerUnit = printed
				readScan(pumpScreen, nil)

				Expect(listed().Scans[0].PricePerLitre).To(Equal(expected))
			},
			Entry("cents in dollars", "CAD", 145.9, number(1.459)),
			Entry("pence in pounds", "GBP", 139.9, number(1.399)),
			Entry("a price already in dollars", "CAD", 1.459, number(1.459)),
			Entry("rupees", "INR", 104.5, number(104.5)),
		)

		It("leaves out a printed time that can't be this fill-up's", func() {
			lastYear := receiptOnThePump
			lastYear.Date = "2025-11-01"
			readScan(lastYear, nil)
			nextWeek := receiptOnThePump
			nextWeek.Date = "2026-12-17"
			readScan(nextWeek, nil)

			for _, view := range listed().Scans {
				Expect(view.At).To(BeEmpty())
			}
		})

		Context("matching a read receipt with a fill-up", func() {
			It("matches the fill-up it was scanned for", func() {
				ramTruck.report.FillUps = []truck.FillUpView{spotted(1733881320, local("2026-12-01T09:00"))}
				readScan(receiptOnThePump, id(1733881320))

				Expect(listed().Scans[0].FillUpID).To(Equal(id(1733881320)))
			})

			It("matches the unpriced spotted fill-up nearest the receipt's time instead of one that's hidden", func() {
				ramTruck.report.FillUps = []truck.FillUpView{
					{ID: 1, At: local("2026-12-10T18:30"), Dismissed: true},
					spotted(2, local("2026-12-11T08:00")),
					spotted(3, local("2026-12-10T19:10")),
				}
				readScan(receiptOnThePump, id(1))

				Expect(listed().Scans[0].FillUpID).To(Equal(id(3)))
			})

			It("matches none that's priced, added by hand, hidden or too far from the receipt", func() {
				ramTruck.report.FillUps = []truck.FillUpView{
					{ID: 1, At: local("2026-12-10T18:50"), TotalPaid: number(70)},
					{ID: 2, At: local("2026-12-10T18:50"), PricePerLitre: number(1.5)},
					{ID: 3, At: local("2026-12-10T18:42"), Manual: true},
					{ID: 4, At: local("2026-12-10T18:50"), Dismissed: true},
					spotted(5, local("2026-12-10T16:00")),
					spotted(6, local("2026-12-12T08:00")),
				}
				readScan(receiptOnThePump, nil)

				Expect(listed().Scans[0].FillUpID).To(BeNil())
			})

			It("goes by when the photo was taken when the receipt has no time on it", func() {
				noDate := receiptOnThePump
				noDate.Date = ""
				ramTruck.report.FillUps = []truck.FillUpView{
					spotted(1, local("2026-12-10T19:00")),
					spotted(2, clock.Now().Add(30*time.Minute)),
				}
				readScan(noDate, nil)

				Expect(listed().Scans[0].FillUpID).To(Equal(id(2)))
			})
		})

		It("passes on why the truck isn't known", func() {
			ramTruck.vinError = uconnect.ErrSessionExpired

			_, err := queue.Receipts(ctx, clock.Now())

			Expect(err).To(MatchError(uconnect.ErrSessionExpired))
		})

		It("passes on trouble reading the scans", func() {
			memory.listError = store.ErrUnavailable

			_, err := queue.Receipts(ctx, clock.Now())

			Expect(err).To(MatchError(store.ErrUnavailable))
		})

		It("passes on trouble reading the fill-ups", func() {
			readScan(receiptOnThePump, nil)
			ramTruck.fuelError = store.ErrUnavailable

			_, err := queue.Receipts(ctx, clock.Now())

			Expect(err).To(MatchError(store.ErrUnavailable))
		})
	})

	Describe("forgetting a scan", func() {
		It("deletes it", func() {
			view := scan(nil)

			Expect(queue.ForgetReceipt(ctx, view.ID)).To(Succeed())

			Expect(scansOf()).To(BeEmpty())
		})

		It("says when there's no such scan", func() {
			Expect(queue.ForgetReceipt(ctx, 404)).To(MatchError(receipt.ErrNoScan))
		})

		It("passes on why the truck isn't known", func() {
			ramTruck.vinError = uconnect.ErrSessionExpired

			Expect(queue.ForgetReceipt(ctx, 1)).To(MatchError(uconnect.ErrSessionExpired))
		})

		It("passes on trouble forgetting it", func() {
			memory.forgetError = store.ErrUnavailable

			Expect(queue.ForgetReceipt(ctx, 1)).To(MatchError(store.ErrUnavailable))
		})
	})

	It("tells the real time and waits", func() {
		Expect(receipt.SystemClock{}.Now()).To(BeTemporally("~", time.Now(), time.Second))
		Eventually(receipt.SystemClock{}.After(time.Millisecond)).Should(Receive())
	})
})
