package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing/fstest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/receipt"
	"ram-connect/internal/server"
	"ram-connect/internal/store"
	"ram-connect/internal/uconnect"
)

type scannedPhoto struct {
	photo    []byte
	fillUpID *int64
}

// fakeReceipts is the fake truck's receipt scans.
type fakeReceipts struct {
	scanned     []scannedPhoto
	scanView    receipt.ScanView
	scanError   error
	list        receipt.ScanList
	listError   error
	listAsOf    []time.Time
	forgotten   []int64
	forgetError error
}

func (f *fakeTruck) ScanReceipt(_ context.Context, photo []byte, fillUpID *int64) (receipt.ScanView, error) {
	f.receipts.scanned = append(f.receipts.scanned, scannedPhoto{photo: photo, fillUpID: fillUpID})
	return f.receipts.scanView, f.receipts.scanError
}

func (f *fakeTruck) Receipts(_ context.Context, now time.Time) (receipt.ScanList, error) {
	f.receipts.listAsOf = append(f.receipts.listAsOf, now)
	return f.receipts.list, f.receipts.listError
}

func (f *fakeTruck) ForgetReceipt(_ context.Context, id int64) error {
	f.receipts.forgotten = append(f.receipts.forgotten, id)
	return f.receipts.forgetError
}

// brokenBody fails partway, like an upload the phone gave up on.
type brokenBody struct{}

func (brokenBody) Read([]byte) (int, error) {
	return 0, errors.New("connection reset by peer")
}

var _ = Describe("Receipts", func() {
	var (
		ramTruck     *fakeTruck
		handler      http.Handler
		deviceCookie *http.Cookie
		photo        = []byte("\xff\xd8\xff\xe0 a fake JPEG")
	)

	BeforeEach(func() {
		ramTruck = &fakeTruck{}
		devices := &fakeDeviceStore{Memory: store.NewMemory()}
		webFiles := fstest.MapFS{"index.html": {Data: []byte("<h1>ram-connect</h1>")}}
		logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
		handler = server.New(&fakeRamSession{}, ramTruck, devices, nil, webFiles, logger)

		signIn := httptest.NewRequest(http.MethodPost, "/api/session", strings.NewReader(goodSignIn))
		signIn.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, signIn)
		deviceCookie = recorder.Result().Cookies()[0]
	})

	ask := func(method, path, contentType string, body io.Reader, withCookie bool) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, body)
		if contentType != "" {
			request.Header.Set("Content-Type", contentType)
		}
		if withCookie {
			request.AddCookie(deviceCookie)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
	sendPhoto := func(path string, body []byte) *httptest.ResponseRecorder {
		return ask(http.MethodPost, path, "image/jpeg", bytes.NewReader(body), true)
	}
	errorIn := func(recorder *httptest.ResponseRecorder) string {
		var answer struct{ Error string }
		Expect(json.Unmarshal(recorder.Body.Bytes(), &answer)).To(Succeed())
		return answer.Error
	}

	Describe("scanning a receipt", func() {
		It("queues the photo and answers that it's waiting", func() {
			ramTruck.receipts.scanView = receipt.ScanView{ID: 7, Status: store.ScanWaiting}

			recorder := sendPhoto("/api/truck/fuel/receipts", photo)

			Expect(recorder.Code).To(Equal(http.StatusAccepted))
			Expect(recorder.Body.String()).To(ContainSubstring(`"status":"waiting"`))
			Expect(recorder.Header().Get("Cache-Control")).To(Equal("no-store"))
			Expect(ramTruck.receipts.scanned).To(Equal([]scannedPhoto{{photo: photo}}))
		})

		It("passes on the fill-up it was taken for", func() {
			recorder := sendPhoto("/api/truck/fuel/receipts?fillUp=1733881320", photo)

			Expect(recorder.Code).To(Equal(http.StatusAccepted))
			fillUpID := int64(1733881320)
			Expect(ramTruck.receipts.scanned).To(Equal([]scannedPhoto{{photo: photo, fillUpID: &fillUpID}}))
		})

		DescribeTable("turns down a fill-up that isn't a time",
			func(fillUp string) {
				recorder := sendPhoto("/api/truck/fuel/receipts?fillUp="+fillUp, photo)

				Expect(recorder.Code).To(Equal(http.StatusBadRequest))
				Expect(errorIn(recorder)).To(Equal("bad_fill_up"))
				Expect(ramTruck.receipts.scanned).To(BeEmpty())
			},
			Entry("letters", "abc"),
			Entry("a sign", "-12"),
			Entry("too long", "1234567890123"),
		)

		DescribeTable("needs a JPEG, so other sites can't send one without asking",
			func(contentType string) {
				recorder := ask(http.MethodPost, "/api/truck/fuel/receipts", contentType, bytes.NewReader(photo), true)

				Expect(recorder.Code).To(Equal(http.StatusUnsupportedMediaType))
				Expect(errorIn(recorder)).To(Equal("photo_required"))
				Expect(ramTruck.receipts.scanned).To(BeEmpty())
			},
			Entry("a form", "multipart/form-data; boundary=fake"),
			Entry("plain text", "text/plain"),
			Entry("nothing said", ""),
		)

		It("takes a JPEG with parameters on its type", func() {
			recorder := ask(http.MethodPost, "/api/truck/fuel/receipts", "image/jpeg; q=0.85", bytes.NewReader(photo), true)

			Expect(recorder.Code).To(Equal(http.StatusAccepted))
		})

		It("turns down a photo bigger than a phone would send", func() {
			recorder := sendPhoto("/api/truck/fuel/receipts", bytes.Repeat([]byte{0xff}, 8<<20+1))

			Expect(recorder.Code).To(Equal(http.StatusRequestEntityTooLarge))
			Expect(errorIn(recorder)).To(Equal("photo_too_big"))
			Expect(ramTruck.receipts.scanned).To(BeEmpty())
		})

		It("turns down an upload that broke off", func() {
			recorder := ask(http.MethodPost, "/api/truck/fuel/receipts", "image/jpeg", brokenBody{}, true)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorIn(recorder)).To(Equal("bad_photo"))
		})

		DescribeTable("answers each kind of trouble",
			func(trouble error, status int, code string) {
				ramTruck.receipts.scanError = trouble

				recorder := sendPhoto("/api/truck/fuel/receipts", photo)

				Expect(recorder.Code).To(Equal(status))
				Expect(errorIn(recorder)).To(Equal(code))
			},
			Entry("no reader set up", receipt.ErrUnavailable, http.StatusServiceUnavailable, "receipts_unavailable"),
			Entry("not a photo it can read", receipt.ErrBadPhoto, http.StatusBadRequest, "bad_photo"),
			Entry("the database is down", store.ErrUnavailable, http.StatusServiceUnavailable, "storage_unavailable"),
			Entry("signed out of Ram", uconnect.ErrSessionExpired, http.StatusUnauthorized, "session_expired"),
		)
	})

	Describe("listing the scans", func() {
		It("answers the truck's scans, matched in the app's time zone", func() {
			ramTruck.receipts.list = receipt.ScanList{Available: true, Scans: []receipt.ScanView{{ID: 7, Status: store.ScanRead}}}

			recorder := ask(http.MethodGet, "/api/truck/fuel/receipts?zone=America/Toronto", "", nil, true)

			Expect(recorder.Code).To(Equal(http.StatusOK))
			Expect(recorder.Body.String()).To(ContainSubstring(`"available":true`))
			Expect(recorder.Body.String()).To(ContainSubstring(`"status":"read"`))
			Expect(recorder.Header().Get("Cache-Control")).To(Equal("no-store"))
			Expect(ramTruck.receipts.listAsOf).To(HaveLen(1))
			Expect(ramTruck.receipts.listAsOf[0].Location().String()).To(Equal("America/Toronto"))
		})

		It("turns down a time zone it doesn't know", func() {
			recorder := ask(http.MethodGet, "/api/truck/fuel/receipts?zone=Nowhere/Fake", "", nil, true)

			Expect(recorder.Code).To(Equal(http.StatusBadRequest))
			Expect(errorIn(recorder)).To(Equal("bad_zone"))
		})

		It("reports trouble like any Ram call", func() {
			ramTruck.receipts.listError = uconnect.ErrSessionExpired

			Expect(ask(http.MethodGet, "/api/truck/fuel/receipts", "", nil, true).Code).To(Equal(http.StatusUnauthorized))
		})
	})

	Describe("forgetting a scan", func() {
		It("passes the ID on", func() {
			recorder := ask(http.MethodDelete, "/api/truck/fuel/receipts/42", "", nil, true)

			Expect(recorder.Code).To(Equal(http.StatusNoContent))
			Expect(ramTruck.receipts.forgotten).To(Equal([]int64{42}))
		})

		DescribeTable("turns down an ID that isn't a number",
			func(id string) {
				recorder := ask(http.MethodDelete, "/api/truck/fuel/receipts/"+id, "", nil, true)

				Expect(recorder.Code).To(Equal(http.StatusBadRequest))
				Expect(errorIn(recorder)).To(Equal("bad_receipt"))
				Expect(ramTruck.receipts.forgotten).To(BeEmpty())
			},
			Entry("letters", "abc"),
			Entry("a sign", "-1"),
			Entry("too long", "1234567890123456"),
		)

		It("says when there's no such scan", func() {
			ramTruck.receipts.forgetError = receipt.ErrNoScan

			recorder := ask(http.MethodDelete, "/api/truck/fuel/receipts/42", "", nil, true)

			Expect(recorder.Code).To(Equal(http.StatusNotFound))
			Expect(errorIn(recorder)).To(Equal("no_receipt"))
		})
	})

	DescribeTable("needs the device cookie",
		func(method, path, contentType string) {
			recorder := ask(method, path, contentType, bytes.NewReader(photo), false)

			Expect(recorder.Code).To(Equal(http.StatusUnauthorized))
			Expect(ramTruck.receipts.scanned).To(BeEmpty())
			Expect(ramTruck.receipts.listAsOf).To(BeEmpty())
			Expect(ramTruck.receipts.forgotten).To(BeEmpty())
		},
		Entry("scanning", http.MethodPost, "/api/truck/fuel/receipts", "image/jpeg"),
		Entry("listing", http.MethodGet, "/api/truck/fuel/receipts", ""),
		Entry("forgetting", http.MethodDelete, "/api/truck/fuel/receipts/42", ""),
	)
})
