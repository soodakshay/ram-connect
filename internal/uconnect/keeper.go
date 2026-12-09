package uconnect

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// ErrSignedOut means nobody has signed in since the server started, or the
// user signed out.
var ErrSignedOut = errors.New("not signed in to ram")

// refreshMargin is how early credentials are minted again, so an API call
// never goes out with credentials about to lapse.
const refreshMargin = 5 * time.Minute

// RamLogin is what the keeper needs from Ram's login services.
// *Authenticator is the real one.
type RamLogin interface {
	SignIn(ctx context.Context, email, password string) (Session, error)
	MintCredentials(ctx context.Context, session Session) (Credentials, error)
}

// Clock tells the time, so tests can control it.
type Clock interface {
	Now() time.Time
}

// SystemClock is the real clock.
type SystemClock struct{}

func (SystemClock) Now() time.Time {
	return time.Now()
}

// Access is everything an API call needs: whose account it is, credentials
// to sign with, and the PIN for commands.
type Access struct {
	UID         string
	Credentials Credentials
	PIN         string
}

// String keeps the credentials and PIN out of logs.
func (a Access) String() string {
	return "uconnect.Access{redacted}"
}

// GoString covers %#v, which ignores String.
func (a Access) GoString() string {
	return a.String()
}

// SessionKeeper holds the signed-in Ram session and keeps its credentials
// fresh. It saves the session to its store, so a restart picks up where it
// left off; signing out or an expired session delete it.
type SessionKeeper struct {
	ramLogin RamLogin
	clock    Clock
	store    SessionStore
	logger   *slog.Logger

	mutex           sync.Mutex
	session         *Session
	credentials     Credentials
	pin             string
	signedOutReason error
}

func NewSessionKeeper(ramLogin RamLogin, clock Clock, store SessionStore, logger *slog.Logger) *SessionKeeper {
	return &SessionKeeper{ramLogin: ramLogin, clock: clock, store: store, logger: logger, signedOutReason: ErrSignedOut}
}

// Restore picks up the session saved before a restart, if there is one.
// Its credentials are minted on the first Access, which is also where Ram
// says if the session has run out meanwhile.
func (k *SessionKeeper) Restore(ctx context.Context) (bool, error) {
	saved, err := k.store.LoadSession(ctx)
	if errors.Is(err, ErrNoSavedSession) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("restoring the ram session: %w", err)
	}

	session := restoredSession(saved)
	k.mutex.Lock()
	defer k.mutex.Unlock()
	k.session = &session
	k.credentials = Credentials{}
	k.pin = saved.PIN
	return true, nil
}

// SignIn logs in and mints credentials straight away, so a session that
// can't actually be used is caught here rather than on the first command.
// The session only counts as signed in once it's saved. It has no PIN
// until SetPIN, so commands wait for one.
func (k *SessionKeeper) SignIn(ctx context.Context, email, password string) error {
	session, err := k.ramLogin.SignIn(ctx, email, password)
	if err != nil {
		return err
	}
	credentials, err := k.ramLogin.MintCredentials(ctx, session)
	if err != nil {
		return firstMintError(err)
	}
	if err := k.store.SaveSession(ctx, savedSession(session, "")); err != nil {
		return fmt.Errorf("%w: %w", ErrSessionNotSaved, err)
	}

	k.mutex.Lock()
	defer k.mutex.Unlock()
	k.session = &session
	k.credentials = credentials
	k.pin = ""
	return nil
}

// SetPIN keeps the PIN commands are sent with, saving it with the session
// so a restart keeps it. The caller checks it with Ram first; a PIN that
// can't be saved isn't kept, so the old one stays.
func (k *SessionKeeper) SetPIN(ctx context.Context, pin string) error {
	k.mutex.Lock()
	defer k.mutex.Unlock()
	if k.session == nil {
		return k.signedOutReason
	}
	if err := k.store.SaveSession(ctx, savedSession(*k.session, pin)); err != nil {
		return fmt.Errorf("%w: %w", ErrSessionNotSaved, err)
	}
	k.pin = pin
	return nil
}

// firstMintError explains a failure to mint right after signing in. Ram
// refusing a brand-new session isn't an expired session, so it becomes
// ErrSignInIncomplete, keeping Ram's reason in the text only.
func firstMintError(err error) error {
	if errors.Is(err, ErrSessionExpired) {
		return fmt.Errorf("%w: %v", ErrSignInIncomplete, err)
	}
	return fmt.Errorf("trying out the new session: %w", err)
}

// SignOut forgets the session, its credentials and the PIN. It's signed out
// at once either way; the error says the saved copy couldn't be deleted, so
// a restart would bring it back.
func (k *SessionKeeper) SignOut(ctx context.Context) error {
	k.mutex.Lock()
	defer k.mutex.Unlock()
	return k.forget(ctx, ErrSignedOut)
}

// ForgetRejectedPIN drops a PIN Ram turned down, keeping the session.
// Trying the same PIN again could lock remote commands, so commands wait
// until the user sets the right one.
func (k *SessionKeeper) ForgetRejectedPIN(ctx context.Context) {
	k.mutex.Lock()
	defer k.mutex.Unlock()
	if k.session == nil {
		return
	}
	k.pin = ""
	if err := k.store.SaveSession(ctx, savedSession(*k.session, "")); err != nil {
		k.logger.Error("Couldn't save the Ram session without the PIN Ram turned down", "error", err)
	}
}

// Access returns what an API call needs, minting fresh credentials first if
// they're about to expire. When signed out it returns ErrSignedOut, or
// ErrSessionExpired if Ram stopped accepting the session. Any other error is
// trouble reaching Ram, and the session is kept for the next try.
func (k *SessionKeeper) Access(ctx context.Context) (Access, error) {
	k.mutex.Lock()
	defer k.mutex.Unlock()

	if k.session == nil {
		return Access{}, k.signedOutReason
	}
	if k.credentials.ExpiresWithin(refreshMargin, k.clock.Now()) {
		if err := k.refreshCredentials(ctx); err != nil {
			return Access{}, err
		}
	}
	return Access{UID: k.session.UID, Credentials: k.credentials, PIN: k.pin}, nil
}

// refreshCredentials must be called with the mutex held. Holding it while
// Ram answers means concurrent callers wait for one refresh instead of each
// starting their own.
func (k *SessionKeeper) refreshCredentials(ctx context.Context) error {
	credentials, err := k.ramLogin.MintCredentials(ctx, *k.session)
	if errors.Is(err, ErrSessionExpired) {
		if forgetErr := k.forget(ctx, ErrSessionExpired); forgetErr != nil {
			k.logger.Error("Couldn't delete the saved Ram session after it ran out", "error", forgetErr)
		}
		return err
	}
	if err != nil {
		return fmt.Errorf("refreshing credentials: %w", err)
	}
	k.credentials = credentials
	k.saveRefreshedSession(ctx)
	return nil
}

// saveRefreshedSession saves the session again after minting, in case Gigya
// changed a cookie. The credentials are good either way, so trouble saving
// is only logged.
func (k *SessionKeeper) saveRefreshedSession(ctx context.Context) {
	if err := k.store.SaveSession(ctx, savedSession(*k.session, k.pin)); err != nil {
		k.logger.Warn("Couldn't save the refreshed Ram session", "error", err)
	}
}

// forget must be called with the mutex held.
func (k *SessionKeeper) forget(ctx context.Context, reason error) error {
	k.session = nil
	k.credentials = Credentials{}
	k.pin = ""
	k.signedOutReason = reason
	if err := k.store.DeleteSession(ctx); err != nil {
		return fmt.Errorf("deleting the saved ram session: %w", err)
	}
	return nil
}
