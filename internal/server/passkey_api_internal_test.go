package server

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/go-webauthn/webauthn/protocol"

	"ram-connect/internal/auth"
	"ram-connect/internal/truck"
)

// admittedPasskeyService is only there so the handlers get past their nil
// check; none of its methods are reached without a device hash.
type admittedPasskeyService struct{}

func (admittedPasskeyService) Available() bool { return true }

func (admittedPasskeyService) Origin() string { return "" }

func (admittedPasskeyService) BeginRegistration(context.Context, []byte) (*protocol.CredentialCreation, error) {
	return nil, nil
}

func (admittedPasskeyService) FinishRegistration(context.Context, []byte, *http.Request) error {
	return nil
}

func (admittedPasskeyService) BeginAssertion(context.Context, []byte, string) (*protocol.CredentialAssertion, error) {
	return nil, nil
}

func (admittedPasskeyService) FinishAssertion(context.Context, []byte, string, *http.Request) (string, time.Time, error) {
	return "", time.Time{}, nil
}

func (admittedPasskeyService) ConsumeToken(string, []byte, string) error { return nil }

func (admittedPasskeyService) List(context.Context, []byte) ([]auth.PasskeyView, error) {
	return nil, nil
}

func (admittedPasskeyService) Delete(context.Context, []byte, string) error { return nil }

func (admittedPasskeyService) DeleteForDevice(context.Context, []byte) error { return nil }

var _ = Describe("Passkey handlers without an admitted device", func() {
	var (
		calls      passkeyAPI
		truckCalls truckAPI
		recorder   *httptest.ResponseRecorder
		logger     *slog.Logger
	)

	BeforeEach(func() {
		logger = slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
		service := admittedPasskeyService{}
		calls = passkeyAPI{passkeys: service, logger: logger}
		truckCalls = truckAPI{passkeys: service, logger: logger}
		recorder = httptest.NewRecorder()
	})

	request := func(method, target string) *http.Request {
		return httptest.NewRequest(method, target, nil)
	}

	It("refuses to list without a device hash", func() {
		calls.list(recorder, request(http.MethodGet, "/api/passkeys"))

		Expect(recorder.Code).To(Equal(http.StatusBadRequest))
		Expect(recorder.Body.String()).To(MatchJSON(`{"error": "passkey_unavailable"}`))
	})

	It("refuses to start registration without a device hash", func() {
		calls.registrationOptions(recorder, request(http.MethodPost, "/api/passkeys/options"))

		Expect(recorder.Code).To(Equal(http.StatusBadRequest))
		Expect(recorder.Body.String()).To(MatchJSON(`{"error": "passkey_unavailable"}`))
	})

	It("refuses to finish registration without a device hash", func() {
		calls.finishRegistration(recorder, request(http.MethodPost, "/api/passkeys"))

		Expect(recorder.Code).To(Equal(http.StatusBadRequest))
		Expect(recorder.Body.String()).To(MatchJSON(`{"error": "passkey_unavailable"}`))
	})

	It("refuses to remove a passkey without a device hash", func() {
		calls.delete(recorder, request(http.MethodDelete, "/api/passkeys/fake-id"))

		Expect(recorder.Code).To(Equal(http.StatusBadRequest))
		Expect(recorder.Body.String()).To(MatchJSON(`{"error": "passkey_unavailable"}`))
	})

	It("refuses to start an assertion without a device hash", func() {
		calls.assertionOptions(recorder, request(http.MethodPost, "/api/passkeys/assert/options?action=lock"))

		Expect(recorder.Code).To(Equal(http.StatusBadRequest))
		Expect(recorder.Body.String()).To(MatchJSON(`{"error": "passkey_unavailable"}`))
	})

	It("refuses to finish an assertion without a device hash", func() {
		calls.finishAssertion(recorder, request(http.MethodPost, "/api/passkeys/assert?action=lock"))

		Expect(recorder.Code).To(Equal(http.StatusBadRequest))
		Expect(recorder.Body.String()).To(MatchJSON(`{"error": "passkey_unavailable"}`))
	})

	It("refuses to spend a token without a device hash", func() {
		spent := truckCalls.consumePasskey(recorder, request(http.MethodPost, "/api/truck/commands"),
			"fake-token", truck.Lock)

		Expect(spent).To(BeFalse())
		Expect(recorder.Code).To(Equal(http.StatusBadRequest))
		Expect(recorder.Body.String()).To(MatchJSON(`{"error": "passkey_unavailable"}`))
	})

	It("refuses to remove a passkey with no ID", func() {
		request := request(http.MethodDelete, "/api/passkeys/")
		request = request.WithContext(context.WithValue(request.Context(), deviceHashKey{}, []byte("fake-hash")))

		calls.delete(recorder, request)

		Expect(recorder.Code).To(Equal(http.StatusBadRequest))
		Expect(recorder.Body.String()).To(MatchJSON(`{"error": "bad_passkey"}`))
	})

	It("does nothing when a sign-out has no device hash", func() {
		sessions := sessionAPI{passkeys: admittedPasskeyService{}, logger: logger}

		sessions.forgetDevicePasskeys(request(http.MethodDelete, "/api/session"))
	})
})
