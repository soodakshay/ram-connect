package uconnect

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// requestedSessionLength is how long we ask Gigya to keep the session.
// py-uconnect asks for 300 seconds and signs in with the password every
// hour; we want to sign in once and keep only the session. Not yet confirmed
// for this account: see scripts/check_long_session.py.
const requestedSessionLength = 90 * 24 * time.Hour

// Authenticator signs in to Ram's login site and turns the resulting session
// into AWS credentials for the vehicle API.
type Authenticator struct {
	brand      Brand
	httpClient *http.Client
}

// NewAuthenticator makes its own copy of httpClient so it can refuse
// redirects without changing the caller's client.
func NewAuthenticator(brand Brand, httpClient *http.Client) *Authenticator {
	noRedirectClient := *httpClient
	noRedirectClient.CheckRedirect = refuseRedirect
	return &Authenticator{brand: brand, httpClient: &noRedirectClient}
}

// refuseRedirect keeps the password and tokens on the host they were sent
// to.
func refuseRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// SignIn logs in with the email and password and returns the session. The
// password isn't kept anywhere. A wrong email or password gives an error
// matching ErrSignInRejected.
func (a *Authenticator) SignIn(ctx context.Context, email, password string) (Session, error) {
	cookies := newCookieJar()
	flow, err := startGigyaFlow(ctx, a.brand, a.httpClient, cookies)
	if err != nil {
		return Session{}, fmt.Errorf("signing in: %w", err)
	}

	answer, err := flow.post(ctx, "accounts.login", url.Values{
		"loginID":           {email},
		"password":          {password},
		"sessionExpiration": {strconv.Itoa(int(requestedSessionLength.Seconds()))},
		"include":           {"profile,data,emails,subscriptions,preferences"},
	})
	if err != nil {
		return Session{}, fmt.Errorf("signing in: %w", markGigyaRejection(ErrSignInRejected, err))
	}
	if answer.UID == "" || answer.SessionInfo.LoginToken == "" {
		return Session{}, errors.New("signing in: accounts.login answered without a session")
	}
	return Session{UID: answer.UID, LoginToken: answer.SessionInfo.LoginToken, cookies: cookies, cookieSite: flow.site}, nil
}

// MintCredentials turns the session into fresh AWS credentials without the
// password. If Gigya no longer accepts the session, the error matches
// ErrSessionExpired.
func (a *Authenticator) MintCredentials(ctx context.Context, session Session) (Credentials, error) {
	idToken, err := a.fetchIDToken(ctx, session)
	if err != nil {
		return Credentials{}, fmt.Errorf("minting credentials: %w", err)
	}
	identity, err := a.exchangeIDToken(ctx, idToken)
	if err != nil {
		return Credentials{}, fmt.Errorf("minting credentials: %w", err)
	}
	credentials, err := a.fetchAWSCredentials(ctx, identity)
	if err != nil {
		return Credentials{}, fmt.Errorf("minting credentials: %w", err)
	}
	return credentials, nil
}

// fetchIDToken asks Gigya for a JWT that proves who the session belongs to,
// from the same cookies (and so the same device) the session signed in with.
func (a *Authenticator) fetchIDToken(ctx context.Context, session Session) (string, error) {
	flow, err := startGigyaFlow(ctx, a.brand, a.httpClient, session.cookieJar())
	if err != nil {
		return "", err
	}

	answer, err := flow.post(ctx, "accounts.getJWT", url.Values{
		"login_token": {session.LoginToken},
		"fields":      {jwtFields},
	})
	if err != nil {
		return "", markGigyaRejection(ErrSessionExpired, err)
	}
	if answer.IDToken == "" {
		return "", errors.New("accounts.getJWT answered without an id_token")
	}
	return answer.IDToken, nil
}

// cognitoIdentity is what the brand's token URL gives for a Gigya JWT.
type cognitoIdentity struct {
	IdentityID string `json:"IdentityId"`
	Token      string `json:"Token"`
}

func (a *Authenticator) exchangeIDToken(ctx context.Context, idToken string) (cognitoIdentity, error) {
	header := portalHeaders(a.brand.APIKey, a.brand.Locale)
	payload := map[string]string{"gigya_token": idToken}

	var identity cognitoIdentity
	if err := postJSON(ctx, a.httpClient, a.brand.TokenURL, header, payload, &identity); err != nil {
		return cognitoIdentity{}, fmt.Errorf("token exchange: %w", err)
	}
	if identity.IdentityID == "" || identity.Token == "" {
		return cognitoIdentity{}, errors.New("token exchange answered without an identity")
	}
	return identity, nil
}

type getCredentialsForIdentityRequest struct {
	IdentityID string            `json:"IdentityId"`
	Logins     map[string]string `json:"Logins"`
}

type getCredentialsForIdentityAnswer struct {
	Credentials struct {
		AccessKeyID  string  `json:"AccessKeyId"`
		SecretKey    string  `json:"SecretKey"`
		SessionToken string  `json:"SessionToken"`
		Expiration   float64 `json:"Expiration"`
	} `json:"Credentials"`
}

// fetchAWSCredentials calls Cognito's GetCredentialsForIdentity. It's an
// unsigned AWS JSON call: the Cognito token is the proof.
func (a *Authenticator) fetchAWSCredentials(ctx context.Context, identity cognitoIdentity) (Credentials, error) {
	header := http.Header{}
	header.Set("Content-Type", "application/x-amz-json-1.1")
	header.Set("X-Amz-Target", "AWSCognitoIdentityService.GetCredentialsForIdentity")
	payload := getCredentialsForIdentityRequest{
		IdentityID: identity.IdentityID,
		Logins:     map[string]string{"cognito-identity.amazonaws.com": identity.Token},
	}

	var answer getCredentialsForIdentityAnswer
	if err := postJSON(ctx, a.httpClient, a.brand.CognitoURL, header, payload, &answer); err != nil {
		return Credentials{}, fmt.Errorf("GetCredentialsForIdentity: %w", err)
	}

	awsCredentials := answer.Credentials
	if awsCredentials.AccessKeyID == "" || awsCredentials.SecretKey == "" ||
		awsCredentials.SessionToken == "" || awsCredentials.Expiration == 0 {
		return Credentials{}, errors.New("GetCredentialsForIdentity answered without complete credentials")
	}
	return Credentials{
		AccessKeyID:     awsCredentials.AccessKeyID,
		SecretAccessKey: awsCredentials.SecretKey,
		SessionToken:    awsCredentials.SessionToken,
		ExpiresAt:       time.UnixMilli(int64(awsCredentials.Expiration * 1000)),
	}, nil
}
