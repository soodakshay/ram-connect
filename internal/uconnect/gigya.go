package uconnect

import (
	"context"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
)

// webSDKParams are what the Gigya web SDK sends with every login call.
var webSDKParams = url.Values{
	"targetEnv": {"jssdk"},
	"loginMode": {"standard"},
	"sdk":       {"js_latest"},
	"authMode":  {"cookie"},
	"sdkBuild":  {"12234"},
	"format":    {"json"},
}

// jwtFields are the account fields the official portal asks Gigya to put
// in the JWT; the token exchange expects them.
const jwtFields = "profile.firstName,profile.lastName,profile.email,country,locale," +
	"data.disclaimerCodeGSDP"

// gigyaAnswer has the fields of every Gigya answer we read.
type gigyaAnswer struct {
	StatusCode   int    `json:"statusCode"`
	ErrorCode    int    `json:"errorCode"`
	ErrorMessage string `json:"errorMessage"`
	ErrorDetails string `json:"errorDetails"`
	UID          string `json:"UID"`
	SessionInfo  struct {
		LoginToken string `json:"login_token"`
	} `json:"sessionInfo"`
	IDToken string `json:"id_token"`
}

// gigyaFlow is one conversation with the login site. Gigya keeps state in
// cookies, so a flow runs on the cookie jar of the sign-in it belongs to.
type gigyaFlow struct {
	brand      Brand
	httpClient *http.Client
	// site is the login site the flow talks to, where its cookies belong.
	site *url.URL
}

// newCookieJar ignores the error because cookiejar.New only fails when
// given a bad public suffix list.
func newCookieJar() http.CookieJar {
	jar, _ := cookiejar.New(nil)
	return jar
}

// startGigyaFlow bootstraps a flow the way the web login does before any
// other call.
func startGigyaFlow(ctx context.Context, brand Brand, httpClient *http.Client, cookies http.CookieJar) (*gigyaFlow, error) {
	flowClient := *httpClient
	flowClient.Jar = cookies

	flow := &gigyaFlow{brand: brand, httpClient: &flowClient}
	bootstrapParams := url.Values{"apiKey": {brand.LoginAPIKey}}
	if _, err := flow.send(ctx, http.MethodGet, "accounts.webSdkBootstrap", bootstrapParams); err != nil {
		return nil, err
	}
	return flow, nil
}

// post sends a login call with the web SDK params and the brand's API key.
func (f *gigyaFlow) post(ctx context.Context, call string, params url.Values) (gigyaAnswer, error) {
	allParams := url.Values{"APIKey": {f.brand.LoginAPIKey}}
	for name, values := range webSDKParams {
		allParams[name] = values
	}
	for name, values := range params {
		allParams[name] = values
	}
	return f.send(ctx, http.MethodPost, call, allParams)
}

func (f *gigyaFlow) send(ctx context.Context, method, call string, params url.Values) (gigyaAnswer, error) {
	request, err := newGigyaRequest(ctx, method, f.brand.LoginURL+"/"+call, params)
	if err != nil {
		return gigyaAnswer{}, fmt.Errorf("%s: %w", call, err)
	}
	f.site = &url.URL{Scheme: request.URL.Scheme, Host: request.URL.Host, Path: "/"}

	var answer gigyaAnswer
	if err := doJSON(f.httpClient, request, &answer); err != nil {
		return gigyaAnswer{}, fmt.Errorf("%s: %w", call, err)
	}
	if answer.StatusCode != http.StatusOK || answer.ErrorCode != 0 {
		return gigyaAnswer{}, &GigyaError{
			Call:    call,
			Code:    answer.ErrorCode,
			Message: answer.ErrorMessage,
			Details: answer.ErrorDetails,
		}
	}
	return answer, nil
}

// newGigyaRequest puts POST params in the body, never the URL: they hold
// the password or a session token, and URLs end up in logs and errors. The
// only GET is the bootstrap, whose one param is the public API key.
func newGigyaRequest(ctx context.Context, method, endpoint string, params url.Values) (*http.Request, error) {
	target := endpoint
	body := params.Encode()
	if method == http.MethodGet {
		target += "?" + body
		body = ""
	}

	request, err := http.NewRequestWithContext(ctx, method, target, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", browserUserAgent)
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return request, nil
}
