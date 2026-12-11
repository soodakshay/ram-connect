package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// The errors a caller can tell apart with errors.Is.
var (
	ErrUnavailable  = errors.New("passkeys are unavailable")
	ErrNoPasskeys   = errors.New("no passkeys are registered")
	ErrRejected     = errors.New("the passkey was rejected")
	ErrExpired      = errors.New("the passkey ceremony expired")
	ErrInvalidToken = errors.New("the approval token is invalid")
	ErrNotFound     = errors.New("the passkey was not found")
)

const (
	relyingPartyName = "ram-connect"
	newPasskeyName   = "This device"

	ceremonyLifetime      = 5 * time.Minute
	approvalTokenLifetime = 60 * time.Second
	approvalTokenBytes    = 32
)

// Passkey is a credential a device registered. Credential is the WebAuthn
// library's own JSON, kept opaque here.
type Passkey struct {
	CredentialID []byte
	DeviceHash   []byte
	Name         string
	Credential   []byte
	CreatedAt    time.Time
	LastUsedAt   *time.Time
}

// PasskeyView is a passkey as the app sees it. The credential itself never
// leaves the server.
type PasskeyView struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
}

// PasskeyStore is the part of the store this package needs.
type PasskeyStore interface {
	SavePasskey(ctx context.Context, passkey Passkey) error
	PasskeysForDevice(ctx context.Context, deviceHash []byte) ([]Passkey, error)
	UpdatePasskeyUse(ctx context.Context, credentialID []byte, signCount uint32, usedAt time.Time) error
	DeletePasskey(ctx context.Context, credentialID, deviceHash []byte) error
	DeletePasskeysForDevice(ctx context.Context, deviceHash []byte) error
}

// ceremony is the library's registration and assertion work, behind an
// interface so the service can be tested without a browser.
type ceremony interface {
	BeginRegistration(user webauthn.User, opts ...webauthn.RegistrationOption) (*protocol.CredentialCreation, *webauthn.SessionData, error)
	FinishRegistration(user webauthn.User, session webauthn.SessionData, request *http.Request) (*webauthn.Credential, error)
	BeginLogin(user webauthn.User, opts ...webauthn.LoginOption) (*protocol.CredentialAssertion, *webauthn.SessionData, error)
	FinishLogin(user webauthn.User, session webauthn.SessionData, request *http.Request) (*webauthn.Credential, error)
}

// Service registers passkeys and checks them before a risky command.
type Service struct {
	store     PasskeyStore
	ceremony  ceremony
	logger    *slog.Logger
	available bool
	origin    string
	now       func() time.Time
	random    func([]byte) (int, error)

	mutex         sync.Mutex
	registrations map[string]ceremonySession
	assertions    map[ceremonyKey]ceremonySession
	approvals     map[string]approval
}

type ceremonySession struct {
	session webauthn.SessionData
	expires time.Time
}

type ceremonyKey struct {
	device string
	action string
}

type approval struct {
	deviceHash []byte
	action     string
	expires    time.Time
}

// New sets up passkeys for publicURL's origin. An empty URL turns them off:
// every method then answers ErrUnavailable.
func New(store PasskeyStore, publicURL string, logger *slog.Logger) (*Service, error) {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	service := &Service{
		store:         store,
		logger:        logger,
		now:           time.Now,
		random:        rand.Read,
		registrations: map[string]ceremonySession{},
		assertions:    map[ceremonyKey]ceremonySession{},
		approvals:     map[string]approval{},
	}
	if publicURL == "" {
		return service, nil
	}
	relyingParty, err := relyingPartyFrom(publicURL)
	if err != nil {
		return nil, err
	}
	service.origin = relyingParty.origin
	library, err := webauthn.New(&webauthn.Config{
		RPID:          relyingParty.id,
		RPDisplayName: relyingPartyName,
		RPOrigins:     []string{relyingParty.origin},
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			AuthenticatorAttachment: protocol.Platform,
			ResidentKey:             protocol.ResidentKeyRequirementPreferred,
			UserVerification:        protocol.VerificationRequired,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("setting up passkeys: %w", err)
	}
	service.ceremony = library
	service.available = true
	return service, nil
}

type relyingParty struct {
	id     string
	origin string
}

func relyingPartyFrom(publicURL string) (relyingParty, error) {
	parsed, err := url.Parse(publicURL)
	if err != nil {
		return relyingParty{}, fmt.Errorf("reading the public URL: %w", err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" || parsed.Hostname() == "" {
		return relyingParty{}, errors.New("the public URL must be an https URL with a host")
	}
	return relyingParty{id: parsed.Hostname(), origin: scheme + "://" + parsed.Host}, nil
}

// Available reports whether a public URL was configured.
func (s *Service) Available() bool {
	return s.available
}

// Origin is the configured HTTPS origin, or empty when passkeys are off.
func (s *Service) Origin() string {
	return s.origin
}

// BeginRegistration starts registering a passkey for the device. Its
// existing credentials go along so the library asks the browser not to
// register the same authenticator twice.
func (s *Service) BeginRegistration(ctx context.Context, deviceHash []byte) (*protocol.CredentialCreation, error) {
	if !s.available {
		return nil, ErrUnavailable
	}
	now := s.now()
	s.removeExpired(now)
	passkeys, err := s.store.PasskeysForDevice(ctx, deviceHash)
	if err != nil {
		return nil, fmt.Errorf("reading the device's passkeys: %w", err)
	}
	user, err := userFor(deviceHash, passkeys)
	if err != nil {
		return nil, err
	}
	creation, session, err := s.ceremony.BeginRegistration(user,
		webauthn.WithExclusions(credentialDescriptors(user.credentials)))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRejected, err)
	}
	s.mutex.Lock()
	s.registrations[string(deviceHash)] = ceremonySession{session: *session, expires: now.Add(ceremonyLifetime)}
	s.mutex.Unlock()
	return creation, nil
}

// FinishRegistration keeps the passkey the browser just made.
func (s *Service) FinishRegistration(ctx context.Context, deviceHash []byte, request *http.Request) error {
	if !s.available {
		return ErrUnavailable
	}
	now := s.now()
	session, ok := s.takeRegistration(string(deviceHash), now)
	if !ok {
		return ErrExpired
	}
	credential, err := s.ceremony.FinishRegistration(passkeyUser{id: deviceHash}, session, request)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrRejected, err)
	}
	// A WebAuthn credential is plain data, so it always marshals.
	marshalled, _ := json.Marshal(credential)
	passkey := Passkey{
		CredentialID: credential.ID,
		DeviceHash:   deviceHash,
		Name:         newPasskeyName,
		Credential:   marshalled,
		CreatedAt:    now,
	}
	if err := s.store.SavePasskey(ctx, passkey); err != nil {
		return fmt.Errorf("keeping the new passkey: %w", err)
	}
	return nil
}

// BeginAssertion asks the device to confirm one of its passkeys for action.
func (s *Service) BeginAssertion(ctx context.Context, deviceHash []byte, action string) (*protocol.CredentialAssertion, error) {
	if !s.available {
		return nil, ErrUnavailable
	}
	now := s.now()
	s.removeExpired(now)
	passkeys, err := s.store.PasskeysForDevice(ctx, deviceHash)
	if err != nil {
		return nil, fmt.Errorf("reading the device's passkeys: %w", err)
	}
	if len(passkeys) == 0 {
		return nil, ErrNoPasskeys
	}
	user, err := userFor(deviceHash, passkeys)
	if err != nil {
		return nil, err
	}
	assertion, session, err := s.ceremony.BeginLogin(user,
		webauthn.WithAllowedCredentials(credentialDescriptors(user.credentials)),
		webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRejected, err)
	}
	s.mutex.Lock()
	s.assertions[ceremonyKey{device: string(deviceHash), action: action}] = ceremonySession{
		session: *session,
		expires: now.Add(ceremonyLifetime),
	}
	s.mutex.Unlock()
	return assertion, nil
}

// FinishAssertion checks the device's answer and, when it passes, returns a
// single-use token for that action.
func (s *Service) FinishAssertion(ctx context.Context, deviceHash []byte, action string, request *http.Request) (string, time.Time, error) {
	if !s.available {
		return "", time.Time{}, ErrUnavailable
	}
	now := s.now()
	session, ok := s.takeAssertion(ceremonyKey{device: string(deviceHash), action: action}, now)
	if !ok {
		return "", time.Time{}, ErrExpired
	}
	passkeys, err := s.store.PasskeysForDevice(ctx, deviceHash)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("reading the device's passkeys: %w", err)
	}
	if len(passkeys) == 0 {
		return "", time.Time{}, ErrNoPasskeys
	}
	user, err := userFor(deviceHash, passkeys)
	if err != nil {
		return "", time.Time{}, err
	}
	credential, err := s.ceremony.FinishLogin(user, session, request)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("%w: %v", ErrRejected, err)
	}
	if credential.Authenticator.CloneWarning {
		// A falling sign count can mean the credential's private key was
		// copied. The action doesn't go ahead, and nothing about the
		// credential is saved.
		s.logger.Warn("a passkey reported a possible clone", "action", action)
		return "", time.Time{}, ErrRejected
	}
	if err := s.store.UpdatePasskeyUse(ctx, credential.ID, credential.Authenticator.SignCount, now); err != nil {
		return "", time.Time{}, fmt.Errorf("noting the passkey's use: %w", err)
	}
	return s.issueApproval(deviceHash, action, now)
}

// ConsumeToken uses an approval once, and only for the device and action it
// was issued to.
func (s *Service) ConsumeToken(token string, deviceHash []byte, action string) error {
	if !s.available {
		return ErrUnavailable
	}
	now := s.now()
	s.mutex.Lock()
	kept, found := s.approvals[token]
	delete(s.approvals, token)
	s.mutex.Unlock()
	if !found {
		return ErrInvalidToken
	}
	if !now.Before(kept.expires) {
		return ErrExpired
	}
	if !bytes.Equal(kept.deviceHash, deviceHash) || kept.action != action {
		return ErrInvalidToken
	}
	return nil
}

// List returns a device's passkeys, without the credentials themselves.
func (s *Service) List(ctx context.Context, deviceHash []byte) ([]PasskeyView, error) {
	if !s.available {
		return nil, ErrUnavailable
	}
	passkeys, err := s.store.PasskeysForDevice(ctx, deviceHash)
	if err != nil {
		return nil, fmt.Errorf("reading the device's passkeys: %w", err)
	}
	views := make([]PasskeyView, 0, len(passkeys))
	for _, passkey := range passkeys {
		views = append(views, PasskeyView{
			ID:         base64.RawURLEncoding.EncodeToString(passkey.CredentialID),
			Name:       passkey.Name,
			CreatedAt:  passkey.CreatedAt,
			LastUsedAt: passkey.LastUsedAt,
		})
	}
	return views, nil
}

// DeleteForDevice forgets every passkey a device registered, as on sign-out.
func (s *Service) DeleteForDevice(ctx context.Context, deviceHash []byte) error {
	if !s.available {
		return ErrUnavailable
	}
	if err := s.store.DeletePasskeysForDevice(ctx, deviceHash); err != nil {
		return fmt.Errorf("forgetting the device's passkeys: %w", err)
	}
	return nil
}

// Delete forgets one of the device's passkeys.
func (s *Service) Delete(ctx context.Context, deviceHash []byte, credentialID string) error {
	if !s.available {
		return ErrUnavailable
	}
	id, err := base64.RawURLEncoding.DecodeString(credentialID)
	if err != nil {
		return ErrNotFound
	}
	passkeys, err := s.store.PasskeysForDevice(ctx, deviceHash)
	if err != nil {
		return fmt.Errorf("reading the device's passkeys: %w", err)
	}
	if !hasCredential(passkeys, id) {
		return ErrNotFound
	}
	if err := s.store.DeletePasskey(ctx, id, deviceHash); err != nil {
		return fmt.Errorf("forgetting the passkey: %w", err)
	}
	return nil
}

func (s *Service) takeRegistration(device string, now time.Time) (webauthn.SessionData, bool) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	session, found := s.registrations[device]
	if !found {
		return webauthn.SessionData{}, false
	}
	delete(s.registrations, device)
	if !now.Before(session.expires) {
		return webauthn.SessionData{}, false
	}
	return session.session, true
}

func (s *Service) takeAssertion(key ceremonyKey, now time.Time) (webauthn.SessionData, bool) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	session, found := s.assertions[key]
	if !found {
		return webauthn.SessionData{}, false
	}
	delete(s.assertions, key)
	if !now.Before(session.expires) {
		return webauthn.SessionData{}, false
	}
	return session.session, true
}

func (s *Service) issueApproval(deviceHash []byte, action string, now time.Time) (string, time.Time, error) {
	raw := make([]byte, approvalTokenBytes)
	if _, err := s.random(raw); err != nil {
		return "", time.Time{}, fmt.Errorf("making an approval token: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	expiresAt := now.Add(approvalTokenLifetime)
	s.mutex.Lock()
	s.approvals[token] = approval{deviceHash: bytes.Clone(deviceHash), action: action, expires: expiresAt}
	s.mutex.Unlock()
	return token, expiresAt, nil
}

// removeExpired lets go of ceremonies and approvals nobody came back for.
func (s *Service) removeExpired(now time.Time) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	for device, session := range s.registrations {
		if !now.Before(session.expires) {
			delete(s.registrations, device)
		}
	}
	for key, session := range s.assertions {
		if !now.Before(session.expires) {
			delete(s.assertions, key)
		}
	}
	for token, kept := range s.approvals {
		if !now.Before(kept.expires) {
			delete(s.approvals, token)
		}
	}
}

func userFor(deviceHash []byte, passkeys []Passkey) (passkeyUser, error) {
	credentials := make([]webauthn.Credential, 0, len(passkeys))
	for _, passkey := range passkeys {
		var credential webauthn.Credential
		if err := json.Unmarshal(passkey.Credential, &credential); err != nil {
			return passkeyUser{}, fmt.Errorf("reading a saved passkey: %w", err)
		}
		credentials = append(credentials, credential)
	}
	return passkeyUser{id: deviceHash, credentials: credentials}, nil
}

func credentialDescriptors(credentials []webauthn.Credential) []protocol.CredentialDescriptor {
	descriptors := make([]protocol.CredentialDescriptor, 0, len(credentials))
	for _, credential := range credentials {
		descriptors = append(descriptors, credential.Descriptor())
	}
	return descriptors
}

func hasCredential(passkeys []Passkey, credentialID []byte) bool {
	for _, passkey := range passkeys {
		if bytes.Equal(passkey.CredentialID, credentialID) {
			return true
		}
	}
	return false
}

// passkeyUser is the device as the WebAuthn library sees it: its hash is the
// user handle.
type passkeyUser struct {
	id          []byte
	credentials []webauthn.Credential
}

func (u passkeyUser) WebAuthnID() []byte {
	return u.id
}

func (u passkeyUser) WebAuthnName() string {
	return relyingPartyName
}

func (u passkeyUser) WebAuthnDisplayName() string {
	return relyingPartyName
}

func (u passkeyUser) WebAuthnCredentials() []webauthn.Credential {
	return u.credentials
}
