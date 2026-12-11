package auth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var (
	firstDevice      = []byte("fake-device-hash-first--!")
	secondDevice     = []byte("fake-device-hash-second-!")
	fakeCredentialID = []byte("fake-credential-id-first")
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func pointerTo[T any](value T) *T {
	return &value
}

func fakeCredential(id []byte, signCount uint32) webauthn.Credential {
	return webauthn.Credential{
		ID:            id,
		PublicKey:     []byte("fake-public-key"),
		Authenticator: webauthn.Authenticator{SignCount: signCount},
	}
}

func storedPasskey(deviceHash, credentialID []byte, name string, createdAt time.Time) Passkey {
	raw, err := json.Marshal(fakeCredential(credentialID, 1))
	Expect(err).NotTo(HaveOccurred())
	return Passkey{
		CredentialID: credentialID,
		DeviceHash:   deviceHash,
		Name:         name,
		Credential:   raw,
		CreatedAt:    createdAt,
	}
}

type fakeClock struct {
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	return c.now
}

func (c *fakeClock) advance(by time.Duration) {
	c.now = c.now.Add(by)
}

type passkeyUse struct {
	credentialID []byte
	signCount    uint32
	usedAt       time.Time
}

type passkeyDelete struct {
	credentialID []byte
	deviceHash   []byte
}

type fakePasskeyStore struct {
	passkeys        map[string]Passkey
	saved           []Passkey
	updates         []passkeyUse
	deletes         []passkeyDelete
	deletedDevices  [][]byte
	saveErr         error
	listErr         error
	updateErr       error
	deleteErr       error
	deleteDeviceErr error
}

func newFakePasskeyStore() *fakePasskeyStore {
	return &fakePasskeyStore{passkeys: map[string]Passkey{}}
}

func (s *fakePasskeyStore) SavePasskey(_ context.Context, passkey Passkey) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	s.saved = append(s.saved, passkey)
	s.passkeys[string(passkey.CredentialID)] = passkey
	return nil
}

func (s *fakePasskeyStore) PasskeysForDevice(_ context.Context, deviceHash []byte) ([]Passkey, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	found := []Passkey{}
	for _, passkey := range s.passkeys {
		if bytes.Equal(passkey.DeviceHash, deviceHash) {
			found = append(found, passkey)
		}
	}
	slices.SortFunc(found, func(a, b Passkey) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return found, nil
}

func (s *fakePasskeyStore) UpdatePasskeyUse(_ context.Context, credentialID []byte, signCount uint32, usedAt time.Time) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	s.updates = append(s.updates, passkeyUse{credentialID: credentialID, signCount: signCount, usedAt: usedAt})
	return nil
}

func (s *fakePasskeyStore) DeletePasskey(_ context.Context, credentialID, deviceHash []byte) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	s.deletes = append(s.deletes, passkeyDelete{credentialID: credentialID, deviceHash: deviceHash})
	delete(s.passkeys, string(credentialID))
	return nil
}

func (s *fakePasskeyStore) DeletePasskeysForDevice(_ context.Context, deviceHash []byte) error {
	if s.deleteDeviceErr != nil {
		return s.deleteDeviceErr
	}
	s.deletedDevices = append(s.deletedDevices, deviceHash)
	for credentialID, passkey := range s.passkeys {
		if bytes.Equal(passkey.DeviceHash, deviceHash) {
			delete(s.passkeys, credentialID)
		}
	}
	return nil
}

type fakeCeremony struct {
	creation                     *protocol.CredentialCreation
	registrationSession          *webauthn.SessionData
	beginRegistrationErr         error
	finishRegistrationCredential *webauthn.Credential
	finishRegistrationErr        error

	assertion             *protocol.CredentialAssertion
	assertionSession      *webauthn.SessionData
	beginLoginErr         error
	finishLoginCredential *webauthn.Credential
	finishLoginErr        error

	lastUser         webauthn.User
	lastLoginOptions []webauthn.LoginOption
}

func (f *fakeCeremony) BeginRegistration(user webauthn.User, _ ...webauthn.RegistrationOption) (*protocol.CredentialCreation, *webauthn.SessionData, error) {
	f.lastUser = user
	if f.beginRegistrationErr != nil {
		return nil, nil, f.beginRegistrationErr
	}
	return f.creation, f.registrationSession, nil
}

func (f *fakeCeremony) FinishRegistration(user webauthn.User, _ webauthn.SessionData, _ *http.Request) (*webauthn.Credential, error) {
	f.lastUser = user
	if f.finishRegistrationErr != nil {
		return nil, f.finishRegistrationErr
	}
	return f.finishRegistrationCredential, nil
}

func (f *fakeCeremony) BeginLogin(user webauthn.User, opts ...webauthn.LoginOption) (*protocol.CredentialAssertion, *webauthn.SessionData, error) {
	f.lastUser = user
	f.lastLoginOptions = opts
	if f.beginLoginErr != nil {
		return nil, nil, f.beginLoginErr
	}
	return f.assertion, f.assertionSession, nil
}

func (f *fakeCeremony) FinishLogin(user webauthn.User, _ webauthn.SessionData, _ *http.Request) (*webauthn.Credential, error) {
	f.lastUser = user
	if f.finishLoginErr != nil {
		return nil, f.finishLoginErr
	}
	return f.finishLoginCredential, nil
}

func newAvailableService(store PasskeyStore) (*Service, *fakeCeremony, *fakeClock) {
	service, err := New(store, "https://ram-connect.example.ts.net", discardLogger())
	Expect(err).NotTo(HaveOccurred())
	clock := &fakeClock{now: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)}
	ceremony := &fakeCeremony{
		creation:                     &protocol.CredentialCreation{},
		registrationSession:          &webauthn.SessionData{},
		assertion:                    &protocol.CredentialAssertion{},
		assertionSession:             &webauthn.SessionData{},
		finishRegistrationCredential: pointerTo(fakeCredential(fakeCredentialID, 0)),
		finishLoginCredential:        pointerTo(fakeCredential(fakeCredentialID, 4)),
	}
	service.ceremony = ceremony
	service.now = clock.Now
	return service, ceremony, clock
}

func fakeRequest() *http.Request {
	return httptest.NewRequest(http.MethodPost, "/api/passkeys", nil)
}

func beginRegistration(service *Service, deviceHash []byte) {
	_, err := service.BeginRegistration(context.Background(), deviceHash)
	Expect(err).NotTo(HaveOccurred())
}

func beginAssertion(service *Service, deviceHash []byte, action string) {
	_, err := service.BeginAssertion(context.Background(), deviceHash, action)
	Expect(err).NotTo(HaveOccurred())
}

var _ = Describe("New", func() {
	It("leaves passkeys off without a public URL", func() {
		service, err := New(newFakePasskeyStore(), "", discardLogger())

		Expect(err).NotTo(HaveOccurred())
		Expect(service.Available()).To(BeFalse())
	})

	It("sets up a relying party from the public URL", func() {
		service, err := New(newFakePasskeyStore(), "https://ram-connect.example.ts.net/ignored/path", discardLogger())

		Expect(err).NotTo(HaveOccurred())
		Expect(service.Available()).To(BeTrue())
		Expect(service.ceremony).NotTo(BeNil())
	})

	It("works without a logger", func() {
		service, err := New(newFakePasskeyStore(), "https://example.test", nil)

		Expect(err).NotTo(HaveOccurred())
		Expect(service.Available()).To(BeTrue())
	})

	It("builds the real library's relying party and registration options", func() {
		store := newFakePasskeyStore()
		store.passkeys[string(fakeCredentialID)] = storedPasskey(firstDevice, fakeCredentialID, "This device", time.Now())
		service, err := New(store, "https://example.test", discardLogger())
		Expect(err).NotTo(HaveOccurred())

		library, ok := service.ceremony.(*webauthn.WebAuthn)
		Expect(ok).To(BeTrue())
		Expect(library.Config.RPID).To(Equal("example.test"))
		Expect(library.Config.RPOrigins).To(Equal([]string{"https://example.test"}))
		Expect(service.Origin()).To(Equal("https://example.test"))
		Expect(library.Config.RPDisplayName).To(Equal("ram-connect"))

		creation, err := service.BeginRegistration(context.Background(), firstDevice)
		Expect(err).NotTo(HaveOccurred())
		Expect(creation.Response.RelyingParty.ID).To(Equal("example.test"))
		Expect(creation.Response.RelyingParty.Name).To(Equal("ram-connect"))
		Expect(creation.Response.User.ID).To(Equal(protocol.URLEncodedBase64(firstDevice)))
		Expect(creation.Response.AuthenticatorSelection.AuthenticatorAttachment).To(Equal(protocol.Platform))
		Expect(creation.Response.AuthenticatorSelection.UserVerification).To(Equal(protocol.VerificationRequired))
		Expect(creation.Response.CredentialExcludeList).To(HaveLen(1))
		Expect(creation.Response.CredentialExcludeList[0].CredentialID).To(Equal(protocol.URLEncodedBase64(fakeCredentialID)))
	})

	It("refuses a public URL it can't read", func() {
		_, err := New(newFakePasskeyStore(), "https://example.com/%zz", discardLogger())

		Expect(err).To(MatchError(ContainSubstring("reading the public URL")))
	})

	DescribeTable("refuses a public URL that isn't an https origin",
		func(publicURL string) {
			_, err := New(newFakePasskeyStore(), publicURL, discardLogger())

			Expect(err).To(MatchError(ContainSubstring("https URL with a host")))
		},
		Entry("plain http", "http://example.com"),
		Entry("no host", "https:///path"),
	)

	It("reports a relying party the library refuses", func() {
		_, err := New(newFakePasskeyStore(), "https://nodot", discardLogger())

		Expect(err).To(MatchError(ContainSubstring("setting up passkeys")))
	})
})

var _ = Describe("when passkeys are off", func() {
	It("says so from every method", func() {
		service, err := New(newFakePasskeyStore(), "", discardLogger())
		Expect(err).NotTo(HaveOccurred())
		ctx := context.Background()

		_, err = service.BeginRegistration(ctx, firstDevice)
		Expect(err).To(MatchError(ErrUnavailable))
		Expect(service.FinishRegistration(ctx, firstDevice, fakeRequest())).To(MatchError(ErrUnavailable))
		_, err = service.BeginAssertion(ctx, firstDevice, "unlock")
		Expect(err).To(MatchError(ErrUnavailable))
		_, _, err = service.FinishAssertion(ctx, firstDevice, "unlock", fakeRequest())
		Expect(err).To(MatchError(ErrUnavailable))
		Expect(service.ConsumeToken("fake-token", firstDevice, "unlock")).To(MatchError(ErrUnavailable))
		_, err = service.List(ctx, firstDevice)
		Expect(err).To(MatchError(ErrUnavailable))
		Expect(service.Delete(ctx, firstDevice, "fake-id")).To(MatchError(ErrUnavailable))
		Expect(service.DeleteForDevice(ctx, firstDevice)).To(MatchError(ErrUnavailable))
	})
})

var _ = Describe("registration", func() {
	It("starts a ceremony for the device and keeps the credential it finishes", func() {
		store := newFakePasskeyStore()
		service, ceremony, clock := newAvailableService(store)

		creation, err := service.BeginRegistration(context.Background(), firstDevice)
		Expect(err).NotTo(HaveOccurred())
		Expect(creation).To(BeIdenticalTo(ceremony.creation))
		Expect(service.registrations).To(HaveLen(1))
		Expect(ceremony.lastUser.WebAuthnID()).To(Equal(firstDevice))

		Expect(service.FinishRegistration(context.Background(), firstDevice, fakeRequest())).To(Succeed())

		Expect(store.saved).To(HaveLen(1))
		saved := store.saved[0]
		Expect(saved.CredentialID).To(Equal(fakeCredentialID))
		Expect(saved.DeviceHash).To(Equal(firstDevice))
		Expect(saved.Name).To(Equal("This device"))
		Expect(saved.CreatedAt).To(BeTemporally("==", clock.now))
		var credential webauthn.Credential
		Expect(json.Unmarshal(saved.Credential, &credential)).To(Succeed())
		Expect(credential.ID).To(Equal(fakeCredentialID))
	})

	It("gives the library the device's existing passkeys to exclude", func() {
		store := newFakePasskeyStore()
		store.passkeys[string(fakeCredentialID)] = storedPasskey(firstDevice, fakeCredentialID, "This device", time.Now())
		service, ceremony, _ := newAvailableService(store)

		beginRegistration(service, firstDevice)

		credentials := ceremony.lastUser.WebAuthnCredentials()
		Expect(credentials).To(HaveLen(1))
		Expect(credentials[0].ID).To(Equal(fakeCredentialID))
	})

	It("reports a store that can't list the device's passkeys", func() {
		store := newFakePasskeyStore()
		store.listErr = errors.New("fake store trouble")
		service, _, _ := newAvailableService(store)

		_, err := service.BeginRegistration(context.Background(), firstDevice)
		Expect(err).To(MatchError(ContainSubstring("reading the device's passkeys")))
		Expect(err).To(MatchError(store.listErr))
	})

	It("reports a saved credential it can't read", func() {
		store := newFakePasskeyStore()
		store.passkeys[string(fakeCredentialID)] = Passkey{
			CredentialID: fakeCredentialID,
			DeviceHash:   firstDevice,
			Credential:   []byte("not json"),
		}
		service, _, _ := newAvailableService(store)

		_, err := service.BeginRegistration(context.Background(), firstDevice)
		Expect(err).To(MatchError(ContainSubstring("reading a saved passkey")))
	})

	It("uses a registration only once", func() {
		service, _, _ := newAvailableService(newFakePasskeyStore())
		beginRegistration(service, firstDevice)
		Expect(service.FinishRegistration(context.Background(), firstDevice, fakeRequest())).To(Succeed())

		Expect(service.FinishRegistration(context.Background(), firstDevice, fakeRequest())).To(MatchError(ErrExpired))
	})

	It("won't finish a registration that was never begun", func() {
		service, _, _ := newAvailableService(newFakePasskeyStore())

		Expect(service.FinishRegistration(context.Background(), firstDevice, fakeRequest())).To(MatchError(ErrExpired))
	})

	It("won't finish a registration that has expired", func() {
		service, _, clock := newAvailableService(newFakePasskeyStore())
		beginRegistration(service, firstDevice)
		clock.advance(6 * time.Minute)

		Expect(service.FinishRegistration(context.Background(), firstDevice, fakeRequest())).To(MatchError(ErrExpired))
		Expect(service.registrations).To(BeEmpty())
	})

	It("reports a registration the ceremony refuses", func() {
		service, ceremony, _ := newAvailableService(newFakePasskeyStore())
		ceremony.beginRegistrationErr = errors.New("fake ceremony trouble")

		_, err := service.BeginRegistration(context.Background(), firstDevice)
		Expect(err).To(MatchError(ErrRejected))
		Expect(err).To(MatchError(ContainSubstring("fake ceremony trouble")))
	})

	It("reports a finish the ceremony refuses", func() {
		service, ceremony, _ := newAvailableService(newFakePasskeyStore())
		beginRegistration(service, firstDevice)
		ceremony.finishRegistrationErr = errors.New("fake ceremony trouble")

		Expect(service.FinishRegistration(context.Background(), firstDevice, fakeRequest())).To(MatchError(ErrRejected))
	})

	It("reports when the new passkey can't be kept", func() {
		store := newFakePasskeyStore()
		store.saveErr = errors.New("fake store trouble")
		service, _, _ := newAvailableService(store)
		beginRegistration(service, firstDevice)

		err := service.FinishRegistration(context.Background(), firstDevice, fakeRequest())
		Expect(err).To(MatchError(ContainSubstring("keeping the new passkey")))
		Expect(err).To(MatchError(store.saveErr))
	})
})

var _ = Describe("assertion", func() {
	action := "unlock"

	It("starts with the device's credentials and user verification required", func() {
		store := newFakePasskeyStore()
		store.passkeys[string(fakeCredentialID)] = storedPasskey(firstDevice, fakeCredentialID, "This device", time.Now())
		service, ceremony, _ := newAvailableService(store)

		assertion, err := service.BeginAssertion(context.Background(), firstDevice, action)

		Expect(err).NotTo(HaveOccurred())
		Expect(assertion).To(BeIdenticalTo(ceremony.assertion))
		Expect(ceremony.lastUser.WebAuthnCredentials()).To(HaveLen(1))
		Expect(ceremony.lastLoginOptions).To(HaveLen(2))
		Expect(service.assertions).To(HaveLen(1))
	})

	It("says when the device has no passkeys", func() {
		service, _, _ := newAvailableService(newFakePasskeyStore())

		_, err := service.BeginAssertion(context.Background(), firstDevice, action)
		Expect(err).To(MatchError(ErrNoPasskeys))
	})

	It("reports a store that can't list the device's passkeys", func() {
		store := newFakePasskeyStore()
		store.listErr = errors.New("fake store trouble")
		service, _, _ := newAvailableService(store)

		_, err := service.BeginAssertion(context.Background(), firstDevice, action)
		Expect(err).To(MatchError(ContainSubstring("reading the device's passkeys")))
		Expect(err).To(MatchError(store.listErr))
	})

	It("reports a saved credential it can't read", func() {
		store := newFakePasskeyStore()
		store.passkeys[string(fakeCredentialID)] = Passkey{
			CredentialID: fakeCredentialID,
			DeviceHash:   firstDevice,
			Credential:   []byte("not json"),
		}
		service, _, _ := newAvailableService(store)

		_, err := service.BeginAssertion(context.Background(), firstDevice, action)
		Expect(err).To(MatchError(ContainSubstring("reading a saved passkey")))
	})

	It("reports a ceremony the library refuses", func() {
		store := newFakePasskeyStore()
		store.passkeys[string(fakeCredentialID)] = storedPasskey(firstDevice, fakeCredentialID, "This device", time.Now())
		service, ceremony, _ := newAvailableService(store)
		ceremony.beginLoginErr = errors.New("fake ceremony trouble")

		_, err := service.BeginAssertion(context.Background(), firstDevice, action)
		Expect(err).To(MatchError(ErrRejected))
	})

	It("won't finish an assertion that was never begun", func() {
		service, _, _ := newAvailableService(newFakePasskeyStore())

		_, _, err := service.FinishAssertion(context.Background(), firstDevice, action, fakeRequest())
		Expect(err).To(MatchError(ErrExpired))
	})

	It("won't finish an assertion that has expired", func() {
		store := newFakePasskeyStore()
		store.passkeys[string(fakeCredentialID)] = storedPasskey(firstDevice, fakeCredentialID, "This device", time.Now())
		service, _, clock := newAvailableService(store)
		beginAssertion(service, firstDevice, action)
		clock.advance(6 * time.Minute)

		_, _, err := service.FinishAssertion(context.Background(), firstDevice, action, fakeRequest())
		Expect(err).To(MatchError(ErrExpired))
		Expect(service.assertions).To(BeEmpty())
	})

	It("reports a store that can't list the passkeys at the finish", func() {
		store := newFakePasskeyStore()
		store.passkeys[string(fakeCredentialID)] = storedPasskey(firstDevice, fakeCredentialID, "This device", time.Now())
		service, _, _ := newAvailableService(store)
		beginAssertion(service, firstDevice, action)
		store.listErr = errors.New("fake store trouble")

		_, _, err := service.FinishAssertion(context.Background(), firstDevice, action, fakeRequest())
		Expect(err).To(MatchError(ContainSubstring("reading the device's passkeys")))
	})

	It("says when the passkeys vanished before the finish", func() {
		store := newFakePasskeyStore()
		store.passkeys[string(fakeCredentialID)] = storedPasskey(firstDevice, fakeCredentialID, "This device", time.Now())
		service, _, _ := newAvailableService(store)
		beginAssertion(service, firstDevice, action)
		clear(store.passkeys)

		_, _, err := service.FinishAssertion(context.Background(), firstDevice, action, fakeRequest())
		Expect(err).To(MatchError(ErrNoPasskeys))
	})

	It("reports a saved credential it can't read at the finish", func() {
		store := newFakePasskeyStore()
		store.passkeys[string(fakeCredentialID)] = storedPasskey(firstDevice, fakeCredentialID, "This device", time.Now())
		service, _, _ := newAvailableService(store)
		beginAssertion(service, firstDevice, action)
		broken := store.passkeys[string(fakeCredentialID)]
		broken.Credential = []byte("not json")
		store.passkeys[string(fakeCredentialID)] = broken

		_, _, err := service.FinishAssertion(context.Background(), firstDevice, action, fakeRequest())
		Expect(err).To(MatchError(ContainSubstring("reading a saved passkey")))
	})

	It("reports an assertion the ceremony refuses", func() {
		store := newFakePasskeyStore()
		store.passkeys[string(fakeCredentialID)] = storedPasskey(firstDevice, fakeCredentialID, "This device", time.Now())
		service, ceremony, _ := newAvailableService(store)
		beginAssertion(service, firstDevice, action)
		ceremony.finishLoginErr = errors.New("fake ceremony trouble")

		_, _, err := service.FinishAssertion(context.Background(), firstDevice, action, fakeRequest())
		Expect(err).To(MatchError(ErrRejected))
	})

	It("reports when the passkey's use can't be noted", func() {
		store := newFakePasskeyStore()
		store.passkeys[string(fakeCredentialID)] = storedPasskey(firstDevice, fakeCredentialID, "This device", time.Now())
		service, _, _ := newAvailableService(store)
		beginAssertion(service, firstDevice, action)
		store.updateErr = errors.New("fake store trouble")

		_, _, err := service.FinishAssertion(context.Background(), firstDevice, action, fakeRequest())
		Expect(err).To(MatchError(ContainSubstring("noting the passkey's use")))
		Expect(err).To(MatchError(store.updateErr))
	})

	It("reports when it can't make an approval token", func() {
		store := newFakePasskeyStore()
		store.passkeys[string(fakeCredentialID)] = storedPasskey(firstDevice, fakeCredentialID, "This device", time.Now())
		service, _, _ := newAvailableService(store)
		beginAssertion(service, firstDevice, action)
		service.random = func([]byte) (int, error) { return 0, errors.New("fake random trouble") }

		_, _, err := service.FinishAssertion(context.Background(), firstDevice, action, fakeRequest())
		Expect(err).To(MatchError(ContainSubstring("making an approval token")))
	})

	It("refuses a credential that looks cloned without saving or approving anything", func() {
		store := newFakePasskeyStore()
		store.passkeys[string(fakeCredentialID)] = storedPasskey(firstDevice, fakeCredentialID, "This device", time.Now())
		service, ceremony, _ := newAvailableService(store)
		cloned := fakeCredential(fakeCredentialID, 2)
		cloned.Authenticator.CloneWarning = true
		ceremony.finishLoginCredential = &cloned
		beginAssertion(service, firstDevice, action)

		_, _, err := service.FinishAssertion(context.Background(), firstDevice, action, fakeRequest())

		Expect(err).To(MatchError(ErrRejected))
		Expect(store.updates).To(BeEmpty())
		Expect(service.approvals).To(BeEmpty())
	})

	It("noting the sign count and hands back a single-use token", func() {
		store := newFakePasskeyStore()
		store.passkeys[string(fakeCredentialID)] = storedPasskey(firstDevice, fakeCredentialID, "This device", time.Now())
		service, _, clock := newAvailableService(store)
		beginAssertion(service, firstDevice, action)

		token, expiresAt, err := service.FinishAssertion(context.Background(), firstDevice, action, fakeRequest())

		Expect(err).NotTo(HaveOccurred())
		Expect(token).NotTo(BeEmpty())
		Expect(expiresAt).To(BeTemporally("==", clock.now.Add(time.Minute)))
		Expect(store.updates).To(HaveLen(1))
		Expect(store.updates[0].credentialID).To(Equal(fakeCredentialID))
		Expect(store.updates[0].signCount).To(Equal(uint32(4)))
		Expect(store.updates[0].usedAt).To(BeTemporally("==", clock.now))

		Expect(service.ConsumeToken(token, firstDevice, action)).To(Succeed())
		Expect(service.ConsumeToken(token, firstDevice, action)).To(MatchError(ErrInvalidToken))
	})
})

var _ = Describe("approval tokens", func() {
	It("accepts a token once for the device and action it was issued to", func() {
		service, _, clock := newAvailableService(newFakePasskeyStore())
		service.approvals["fake-token"] = approval{
			deviceHash: firstDevice, action: "unlock", expires: clock.now.Add(time.Minute),
		}

		Expect(service.ConsumeToken("fake-token", firstDevice, "unlock")).To(Succeed())
		Expect(service.approvals).To(BeEmpty())
	})

	It("refuses a token it never issued", func() {
		service, _, _ := newAvailableService(newFakePasskeyStore())

		Expect(service.ConsumeToken("fake-token", firstDevice, "unlock")).To(MatchError(ErrInvalidToken))
	})

	It("refuses an expired token", func() {
		service, _, clock := newAvailableService(newFakePasskeyStore())
		service.approvals["fake-token"] = approval{
			deviceHash: firstDevice, action: "unlock", expires: clock.now.Add(-time.Second),
		}

		Expect(service.ConsumeToken("fake-token", firstDevice, "unlock")).To(MatchError(ErrExpired))
		Expect(service.approvals).To(BeEmpty())
	})

	It("refuses a token issued to another device", func() {
		service, _, clock := newAvailableService(newFakePasskeyStore())
		service.approvals["fake-token"] = approval{
			deviceHash: firstDevice, action: "unlock", expires: clock.now.Add(time.Minute),
		}

		Expect(service.ConsumeToken("fake-token", secondDevice, "unlock")).To(MatchError(ErrInvalidToken))
	})

	It("refuses a token issued for another action", func() {
		service, _, clock := newAvailableService(newFakePasskeyStore())
		service.approvals["fake-token"] = approval{
			deviceHash: firstDevice, action: "unlock", expires: clock.now.Add(time.Minute),
		}

		Expect(service.ConsumeToken("fake-token", firstDevice, "start")).To(MatchError(ErrInvalidToken))
	})
})

var _ = Describe("listing and deleting", func() {
	It("lists a device's passkeys without the credentials", func() {
		store := newFakePasskeyStore()
		createdAt := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
		lastUsedAt := createdAt.Add(time.Hour)
		saved := storedPasskey(firstDevice, fakeCredentialID, "This device", createdAt)
		saved.LastUsedAt = &lastUsedAt
		store.passkeys[string(fakeCredentialID)] = saved
		store.passkeys["other"] = storedPasskey(secondDevice, []byte("other"), "That device", createdAt)
		service, _, _ := newAvailableService(store)

		views, err := service.List(context.Background(), firstDevice)

		Expect(err).NotTo(HaveOccurred())
		Expect(views).To(HaveLen(1))
		Expect(views[0].ID).To(Equal(base64.RawURLEncoding.EncodeToString(fakeCredentialID)))
		Expect(views[0].Name).To(Equal("This device"))
		Expect(views[0].CreatedAt).To(BeTemporally("==", createdAt))
		Expect(views[0].LastUsedAt).NotTo(BeNil())
		Expect(*views[0].LastUsedAt).To(BeTemporally("==", lastUsedAt))
	})

	It("lists nothing for a device without passkeys", func() {
		service, _, _ := newAvailableService(newFakePasskeyStore())

		views, err := service.List(context.Background(), firstDevice)

		Expect(err).NotTo(HaveOccurred())
		Expect(views).To(BeEmpty())
	})

	It("reports a store that can't list", func() {
		store := newFakePasskeyStore()
		store.listErr = errors.New("fake store trouble")
		service, _, _ := newAvailableService(store)

		_, err := service.List(context.Background(), firstDevice)
		Expect(err).To(MatchError(ContainSubstring("reading the device's passkeys")))
	})

	It("forgets the device's own passkey", func() {
		store := newFakePasskeyStore()
		store.passkeys[string(fakeCredentialID)] = storedPasskey(firstDevice, fakeCredentialID, "This device", time.Now())
		service, _, _ := newAvailableService(store)
		id := base64.RawURLEncoding.EncodeToString(fakeCredentialID)

		Expect(service.Delete(context.Background(), firstDevice, id)).To(Succeed())

		Expect(store.deletes).To(HaveLen(1))
		Expect(store.deletes[0].credentialID).To(Equal(fakeCredentialID))
		Expect(store.deletes[0].deviceHash).To(Equal(firstDevice))
	})

	It("won't forget another device's passkey", func() {
		store := newFakePasskeyStore()
		store.passkeys[string(fakeCredentialID)] = storedPasskey(firstDevice, fakeCredentialID, "This device", time.Now())
		service, _, _ := newAvailableService(store)
		id := base64.RawURLEncoding.EncodeToString(fakeCredentialID)

		Expect(service.Delete(context.Background(), secondDevice, id)).To(MatchError(ErrNotFound))
		Expect(store.deletes).To(BeEmpty())
	})

	It("refuses a credential id that isn't base64url", func() {
		service, _, _ := newAvailableService(newFakePasskeyStore())

		Expect(service.Delete(context.Background(), firstDevice, "not base64!!!")).To(MatchError(ErrNotFound))
	})

	It("reports a store that can't list while deleting", func() {
		store := newFakePasskeyStore()
		store.listErr = errors.New("fake store trouble")
		service, _, _ := newAvailableService(store)
		id := base64.RawURLEncoding.EncodeToString(fakeCredentialID)

		Expect(service.Delete(context.Background(), firstDevice, id)).To(MatchError(ContainSubstring("reading the device's passkeys")))
	})

	It("reports a store that can't forget", func() {
		store := newFakePasskeyStore()
		store.passkeys[string(fakeCredentialID)] = storedPasskey(firstDevice, fakeCredentialID, "This device", time.Now())
		store.deleteErr = errors.New("fake store trouble")
		service, _, _ := newAvailableService(store)
		id := base64.RawURLEncoding.EncodeToString(fakeCredentialID)

		err := service.Delete(context.Background(), firstDevice, id)
		Expect(err).To(MatchError(ContainSubstring("forgetting the passkey")))
		Expect(err).To(MatchError(store.deleteErr))
	})

	It("forgets every passkey a device registered", func() {
		store := newFakePasskeyStore()
		store.passkeys[string(fakeCredentialID)] = storedPasskey(firstDevice, fakeCredentialID, "This device", time.Now())
		service, _, _ := newAvailableService(store)

		Expect(service.DeleteForDevice(context.Background(), firstDevice)).To(Succeed())

		Expect(store.deletedDevices).To(HaveLen(1))
		Expect(store.deletedDevices[0]).To(Equal(firstDevice))
		Expect(store.passkeys).To(BeEmpty())
	})

	It("reports a store that can't forget a device's passkeys", func() {
		store := newFakePasskeyStore()
		store.deleteDeviceErr = errors.New("fake store trouble")
		service, _, _ := newAvailableService(store)

		err := service.DeleteForDevice(context.Background(), firstDevice)
		Expect(err).To(MatchError(ContainSubstring("forgetting the device's passkeys")))
		Expect(err).To(MatchError(store.deleteDeviceErr))
	})
})

var _ = Describe("expired ceremonies", func() {
	It("lets go of registrations, assertions and approvals nobody came back for", func() {
		service, _, clock := newAvailableService(newFakePasskeyStore())
		service.registrations["old"] = ceremonySession{expires: clock.now.Add(-time.Second)}
		service.registrations["new"] = ceremonySession{expires: clock.now.Add(time.Minute)}
		service.assertions[ceremonyKey{device: "old", action: "unlock"}] = ceremonySession{expires: clock.now.Add(-time.Second)}
		service.assertions[ceremonyKey{device: "new", action: "unlock"}] = ceremonySession{expires: clock.now.Add(time.Minute)}
		service.approvals["old"] = approval{expires: clock.now.Add(-time.Second)}
		service.approvals["new"] = approval{expires: clock.now.Add(time.Minute)}

		service.removeExpired(clock.now)

		Expect(service.registrations).To(HaveKey("new"))
		Expect(service.registrations).NotTo(HaveKey("old"))
		Expect(service.assertions).To(HaveKey(ceremonyKey{device: "new", action: "unlock"}))
		Expect(service.assertions).NotTo(HaveKey(ceremonyKey{device: "old", action: "unlock"}))
		Expect(service.approvals).To(HaveKey("new"))
		Expect(service.approvals).NotTo(HaveKey("old"))
	})
})

var _ = Describe("the passkey user", func() {
	It("presents the device as ram-connect to the library", func() {
		user := passkeyUser{
			id:          firstDevice,
			credentials: []webauthn.Credential{fakeCredential(fakeCredentialID, 1)},
		}

		Expect(user.WebAuthnID()).To(Equal(firstDevice))
		Expect(user.WebAuthnName()).To(Equal("ram-connect"))
		Expect(user.WebAuthnDisplayName()).To(Equal("ram-connect"))
		Expect(user.WebAuthnCredentials()).To(HaveLen(1))
	})
})
