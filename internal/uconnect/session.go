package uconnect

import (
	"net/http"
	"net/url"
	"time"
)

// Session is what ram-connect keeps after signing in. It's enough to mint
// fresh AWS credentials without the password.
type Session struct {
	UID        string
	LoginToken string

	// cookies are Gigya's cookies from the sign-in, including the device ID
	// (gmid) the session is tied to. A browser keeps them between visits,
	// and refreshing from a different device gets refused.
	cookies http.CookieJar
	// cookieSite is the login site's address, to read the cookies back out
	// of the jar when saving the session.
	cookieSite *url.URL
}

// cookieJar returns the sign-in's cookies, or an empty jar for a session
// that didn't come from SignIn.
func (s Session) cookieJar() http.CookieJar {
	if s.cookies == nil {
		return newCookieJar()
	}
	return s.cookies
}

// String keeps the login token out of logs and error messages.
func (s Session) String() string {
	return "uconnect.Session{redacted}"
}

// GoString covers %#v, which ignores String.
func (s Session) GoString() string {
	return s.String()
}

// Credentials are the short-lived AWS credentials that sign API calls.
type Credentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
	ExpiresAt       time.Time
}

// ExpiresWithin reports whether the credentials run out before now+margin.
func (c Credentials) ExpiresWithin(margin time.Duration, now time.Time) bool {
	return !now.Add(margin).Before(c.ExpiresAt)
}

// String keeps the secret key and session token out of logs.
func (c Credentials) String() string {
	return "uconnect.Credentials{redacted, expires " + c.ExpiresAt.UTC().Format(time.RFC3339) + "}"
}

// GoString covers %#v, which ignores String.
func (c Credentials) GoString() string {
	return c.String()
}
