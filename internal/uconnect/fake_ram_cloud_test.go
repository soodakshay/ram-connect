package uconnect_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"

	"ram-connect/internal/uconnect"
)

const (
	bootstrapPath = "/gigya/accounts.webSdkBootstrap"
	loginPath     = "/gigya/accounts.login"
	getJWTPath    = "/gigya/accounts.getJWT"
	tokenPath     = "/token"
	cognitoPath   = "/cognito/"
)

// recordedRequest is what the fake cloud saw of one request.
type recordedRequest struct {
	Method  string
	URL     *url.URL
	Header  http.Header
	Body    []byte
	Cookies []*http.Cookie
}

func (r recordedRequest) Form() url.Values {
	form, _ := url.ParseQuery(string(r.Body))
	return form
}

func (r recordedRequest) JSON() map[string]any {
	var decoded map[string]any
	_ = json.Unmarshal(r.Body, &decoded)
	return decoded
}

func (r recordedRequest) Cookie(name string) string {
	for _, cookie := range r.Cookies {
		if cookie.Name == name {
			return cookie.Value
		}
	}
	return ""
}

// fakeRamCloud stands in for Gigya, the token exchange, Cognito, the
// vehicle API (under /api) and the PIN check (under /mfa). The login paths
// answer like the real service does on success until a test swaps in another
// handler with Answer. Vehicle API paths answer 404 until a test sets them.
type fakeRamCloud struct {
	server       *httptest.Server
	devicesSoFar atomic.Int64

	mutex    sync.Mutex
	handlers map[string]http.HandlerFunc
	requests map[string]recordedRequest
}

func newFakeRamCloud() *fakeRamCloud {
	cloud := &fakeRamCloud{
		requests: map[string]recordedRequest{},
	}
	cloud.handlers = map[string]http.HandlerFunc{
		bootstrapPath: cloud.bootstrap,
		loginPath: func(writer http.ResponseWriter, _ *http.Request) {
			http.SetCookie(writer, &http.Cookie{Name: "glt_fake-login-api-key", Value: "fake-login-token", Path: "/"})
			writeJSON(writer, `{"statusCode": 200, "errorCode": 0, "UID": "fake-uid",
				"sessionInfo": {"login_token": "fake-login-token"}}`)
		},
		getJWTPath: answerWith(`{"statusCode": 200, "errorCode": 0, "id_token": "fake-id-token"}`),
		tokenPath:  answerWith(`{"IdentityId": "us-east-1:fake-identity", "Token": "fake-cognito-token"}`),
		cognitoPath: answerWith(`{"Credentials": {"AccessKeyId": "FAKEACCESSKEY",
			"SecretKey": "fake-secret-key", "SessionToken": "fake-session-token",
			"Expiration": 1765238400.5}}`),
	}
	cloud.server = httptest.NewServer(http.HandlerFunc(cloud.serve))
	return cloud
}

// bootstrap hands out a new device ID (gmid) only to a caller that doesn't
// have one yet, like Gigya does.
func (c *fakeRamCloud) bootstrap(writer http.ResponseWriter, request *http.Request) {
	if _, err := request.Cookie("gmid"); err != nil {
		device := "fake-gmid-" + strconv.FormatInt(c.devicesSoFar.Add(1), 10)
		http.SetCookie(writer, &http.Cookie{Name: "gmid", Value: device, Path: "/"})
	}
	writeJSON(writer, `{"statusCode": 200, "errorCode": 0}`)
}

func (c *fakeRamCloud) serve(writer http.ResponseWriter, request *http.Request) {
	body, _ := io.ReadAll(request.Body)

	c.mutex.Lock()
	c.requests[request.URL.Path] = recordedRequest{
		Method:  request.Method,
		URL:     request.URL,
		Header:  request.Header.Clone(),
		Body:    body,
		Cookies: request.Cookies(),
	}
	handler, found := c.handlers[request.URL.Path]
	c.mutex.Unlock()

	if !found {
		http.NotFound(writer, request)
		return
	}
	handler(writer, request)
}

// Brand points every endpoint at the fake.
func (c *fakeRamCloud) Brand() uconnect.Brand {
	return uconnect.Brand{
		Name:        "FAKE",
		LoginURL:    c.server.URL + "/gigya",
		LoginAPIKey: "fake-login-api-key",
		TokenURL:    c.server.URL + tokenPath,
		CognitoURL:  c.server.URL + cognitoPath,
		APIURL:      c.server.URL + "/api",
		APIKey:      "fake-api-key",
		PINURL:      c.server.URL + "/mfa",
		PINAPIKey:   "fake-pin-api-key",
		BrandCode:   "ALL",
		AWSRegion:   "us-east-1",
		Locale:      "en_us",
	}
}

// Answer replaces how the fake answers on path.
func (c *fakeRamCloud) Answer(path string, handler http.HandlerFunc) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.handlers[path] = handler
}

// Request returns the last request the fake got on path.
func (c *fakeRamCloud) Request(path string) (recordedRequest, bool) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	request, found := c.requests[path]
	return request, found
}

func (c *fakeRamCloud) Close() {
	c.server.Close()
}

func answerWith(body string) http.HandlerFunc {
	return func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(writer, body)
	}
}

func answerWithStatus(status int) http.HandlerFunc {
	return func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(status)
	}
}

func writeJSON(writer http.ResponseWriter, body string) {
	writer.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(writer, body)
}
