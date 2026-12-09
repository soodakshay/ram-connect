package uconnect

import (
	"context"
	"errors"
	"net/http"
	"net/url"
)

var (
	// ErrNoSavedSession means there's nothing to restore: nobody has signed
	// in, or the last session was signed out.
	ErrNoSavedSession = errors.New("no saved ram session")

	// ErrSessionNotSaved means Ram took the sign-in but the session couldn't
	// be saved, so it doesn't count.
	ErrSessionNotSaved = errors.New("couldn't save the ram session")
)

// SessionStore keeps the signed-in session across restarts. Stores must
// keep it encrypted: it holds the login token, Gigya's cookies and the PIN.
type SessionStore interface {
	LoadSession(ctx context.Context) (SavedSession, error)
	SaveSession(ctx context.Context, saved SavedSession) error
	DeleteSession(ctx context.Context) error
}

// SavedSession is what a restart needs to carry on without signing in: the
// session, the cookies of the device it signed in from, and the PIN.
type SavedSession struct {
	UID        string        `json:"uid"`
	LoginToken string        `json:"loginToken"`
	CookieSite string        `json:"cookieSite,omitempty"`
	Cookies    []SavedCookie `json:"cookies,omitempty"`
	PIN        string        `json:"pin"`
}

// SavedCookie is one of Gigya's cookies.
type SavedCookie struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// String keeps the token, cookies and PIN out of logs.
func (s SavedSession) String() string {
	return "uconnect.SavedSession{redacted}"
}

// GoString covers %#v, which ignores String.
func (s SavedSession) GoString() string {
	return s.String()
}

// String keeps the cookie's value out of logs.
func (c SavedCookie) String() string {
	return "uconnect.SavedCookie{redacted}"
}

// GoString covers %#v, which ignores String.
func (c SavedCookie) GoString() string {
	return c.String()
}

// savedSession is what to keep of a session, with the PIN for commands.
func savedSession(session Session, pin string) SavedSession {
	saved := SavedSession{UID: session.UID, LoginToken: session.LoginToken, PIN: pin}
	if session.cookies == nil || session.cookieSite == nil {
		return saved
	}
	saved.CookieSite = session.cookieSite.String()
	for _, cookie := range session.cookies.Cookies(session.cookieSite) {
		saved.Cookies = append(saved.Cookies, SavedCookie{Name: cookie.Name, Value: cookie.Value})
	}
	return saved
}

// restoredSession rebuilds a session, putting its cookies back in a jar for
// the same login site so minting goes out as the same device.
func restoredSession(saved SavedSession) Session {
	session := Session{UID: saved.UID, LoginToken: saved.LoginToken}
	site, err := url.Parse(saved.CookieSite)
	if saved.CookieSite == "" || err != nil {
		return session
	}

	cookies := make([]*http.Cookie, 0, len(saved.Cookies))
	for _, cookie := range saved.Cookies {
		cookies = append(cookies, &http.Cookie{Name: cookie.Name, Value: cookie.Value, Path: "/"})
	}
	jar := newCookieJar()
	jar.SetCookies(site, cookies)
	session.cookies = jar
	session.cookieSite = site
	return session
}
