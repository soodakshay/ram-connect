package server_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing/fstest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/server"
	"ram-connect/internal/store"
	"ram-connect/internal/uconnect"
)

// fakeTimeout is a network error that says it timed out, like the HTTP
// client's own timeout.
type fakeTimeout struct{}

func (fakeTimeout) Error() string   { return "Client.Timeout exceeded while awaiting headers" }
func (fakeTimeout) Timeout() bool   { return true }
func (fakeTimeout) Temporary() bool { return true }

var _ = Describe("Saying why Ram let the app down", func() {
	var (
		ramTruck     *fakeTruck
		devices      *fakeDeviceStore
		logs         *bytes.Buffer
		handler      http.Handler
		deviceCookie *http.Cookie
	)

	BeforeEach(func() {
		ramTruck = &fakeTruck{}
		logs = &bytes.Buffer{}
		webFiles := fstest.MapFS{"index.html": {Data: []byte("<h1>ram-connect</h1>")}}
		devices = &fakeDeviceStore{Memory: store.NewMemory()}
		handler = server.New(&fakeRamSession{}, ramTruck, devices, nil, webFiles, slog.New(slog.NewTextHandler(logs, nil)))

		signIn := httptest.NewRequest(http.MethodPost, "/api/session", strings.NewReader(goodSignIn))
		signIn.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, signIn)
		deviceCookie = recorder.Result().Cookies()[0]
	})

	readTruck := func() *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, "/api/truck", nil)
		request.AddCookie(deviceCookie)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}

	ramAnswered := func(status int) error {
		return fmt.Errorf("reading the status: GET fake-ram.example: %w", &uconnect.HTTPError{StatusCode: status})
	}

	DescribeTable("answers with a reason the app can explain",
		func(err error, wantedStatus int, wantedBody string) {
			ramTruck.overviewError = err

			recorder := readTruck()

			Expect(recorder.Code).To(Equal(wantedStatus))
			Expect(recorder.Body.String()).To(MatchJSON(wantedBody))
		},
		Entry("too many requests", ramAnswered(http.StatusTooManyRequests),
			http.StatusServiceUnavailable, `{"error": "ram_busy", "ramStatus": 429}`),
		Entry("Ram's own servers failing", ramAnswered(http.StatusBadGateway),
			http.StatusBadGateway, `{"error": "ram_trouble", "ramStatus": 502}`),
		Entry("Ram turning the request down", ramAnswered(http.StatusForbidden),
			http.StatusBadGateway, `{"error": "ram_refused", "ramStatus": 403}`),
		Entry("the request running out of time", fmt.Errorf("reading the status: %w", context.DeadlineExceeded),
			http.StatusGatewayTimeout, `{"error": "ram_slow"}`),
		Entry("the HTTP client timing out", fmt.Errorf("reading the status: GET fake-ram.example: %w", fakeTimeout{}),
			http.StatusGatewayTimeout, `{"error": "ram_slow"}`),
		Entry("a refused connection", fmt.Errorf("reading the status: GET fake-ram.example: %w",
			&net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}),
			http.StatusBadGateway, `{"error": "ram_unreachable"}`),
		Entry("a name that doesn't resolve", fmt.Errorf("reading the status: GET fake-ram.example: %w",
			&net.DNSError{Err: "no such host", Name: "fake-ram.example"}),
			http.StatusBadGateway, `{"error": "ram_unreachable"}`),
		Entry("an odd status that isn't a failure", ramAnswered(http.StatusNotModified),
			http.StatusBadGateway, `{"error": "ram_unavailable", "ramStatus": 304}`),
		Entry("anything else", errors.New("ram answered without a vehicle list"),
			http.StatusBadGateway, `{"error": "ram_unavailable"}`),
	)

	It("logs the reason and Ram's error in plain words", func() {
		ramTruck.overviewError = ramAnswered(http.StatusTooManyRequests)

		readTruck()

		Expect(logs.String()).To(ContainSubstring("A request from the app failed"))
		Expect(logs.String()).To(ContainSubstring("answer=ram_busy"))
		Expect(logs.String()).To(ContainSubstring("HTTP 429"))
		Expect(logs.String()).NotTo(ContainSubstring("Ram said no"))
	})

	It("says nothing, and logs no warning, when the browser stopped waiting", func() {
		ramTruck.overviewError = fmt.Errorf("reading a saved trip: %w", context.Canceled)

		recorder := readTruck()

		Expect(recorder.Body.String()).To(BeEmpty())
		Expect(logs.String()).To(BeEmpty())
	})

	It("says nothing either when the browser stopped waiting for the device check", func() {
		devices.hasError = fmt.Errorf("checking a device: %w", context.Canceled)

		recorder := readTruck()

		Expect(recorder.Body.String()).To(BeEmpty())
		Expect(logs.String()).To(BeEmpty())
	})

	It("keeps Ram's status on answers that already have a reason", func() {
		ramTruck.overviewError = fmt.Errorf("sending RDL: %w: %w", uconnect.ErrCommandRefused, &uconnect.HTTPError{StatusCode: 400})

		recorder := readTruck()

		Expect(recorder.Code).To(Equal(http.StatusBadGateway))
		Expect(recorder.Body.String()).To(MatchJSON(`{"error": "command_refused", "ramStatus": 400}`))
	})

	It("says only that a PIN was turned down, not how Ram answered", func() {
		ramTruck.overviewError = fmt.Errorf("checking the PIN: %w: %w", uconnect.ErrPINRejected, &uconnect.HTTPError{StatusCode: 400})

		recorder := readTruck()

		Expect(recorder.Code).To(Equal(http.StatusUnprocessableEntity))
		Expect(recorder.Body.String()).To(MatchJSON(`{"error": "pin_rejected"}`))
	})
})
