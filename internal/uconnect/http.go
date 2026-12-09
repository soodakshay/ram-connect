package uconnect

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
)

// The API keys belong to the web portal, so requests look like they come
// from a desktop browser.
const browserUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) " +
	"AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"

// No answer we read is anywhere near this; the cap stops a broken or
// hostile server from filling memory.
const maxAnswerBytes = 1 << 20

// postJSON sends payload as JSON and decodes a 2xx answer into answer.
func postJSON(ctx context.Context, client *http.Client, endpoint string, header http.Header, payload, answer any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, jsonBody(payload))
	if err != nil {
		return err
	}
	for name, values := range header {
		request.Header[name] = values
	}
	return doJSON(client, request, answer)
}

// HTTPError is an answer with a status other than 2xx.
type HTTPError struct {
	StatusCode int
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("HTTP %d", e.StatusCode)
}

// hasStatus reports whether err is an HTTPError with one of the codes.
func hasStatus(err error, codes ...int) bool {
	var httpError *HTTPError
	return errors.As(err, &httpError) && slices.Contains(codes, httpError.StatusCode)
}

// doJSON sends the request and decodes a 2xx answer into answer.
func doJSON(client *http.Client, request *http.Request, answer any) error {
	response, err := client.Do(request)
	if err != nil {
		return withoutPath(request, err)
	}
	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode > 299 {
		return &HTTPError{StatusCode: response.StatusCode}
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, maxAnswerBytes)).Decode(answer); err != nil {
		return fmt.Errorf("decoding the answer: %w", err)
	}
	return nil
}

// withoutPath rewrites a transport error to name only the host. The
// client's error quotes the whole URL, and vehicle API paths hold the
// account ID and VIN, which mustn't end up in logs. client.Do's errors are
// always *url.Error, so unwrapping gives the cause.
func withoutPath(request *http.Request, err error) error {
	return fmt.Errorf("%s %s: %w", request.Method, request.URL.Host, errors.Unwrap(err))
}

// jsonBody ignores the marshal error because it's only given structs of
// strings and string maps, which always marshal.
func jsonBody(payload any) io.Reader {
	encoded, _ := json.Marshal(payload)
	return bytes.NewReader(encoded)
}

// portalHeaders are the headers the Uconnect API gateways expect from the
// web portal.
func portalHeaders(apiKey, locale string) http.Header {
	header := http.Header{}
	header.Set("User-Agent", browserUserAgent)
	header.Set("Content-Type", "application/json")
	header.Set("X-Clientapp-Name", "CWP")
	header.Set("X-Clientapp-Version", "1.0")
	header.Set("X-Originator-Type", "web")
	header.Set("Clientrequestid", newClientRequestID())
	header.Set("X-Api-Key", apiKey)
	header.Set("Locale", locale)
	return header
}

// newClientRequestID ignores the error because crypto/rand.Read never fails
// since Go 1.24.
func newClientRequestID() string {
	randomBytes := make([]byte, 8)
	_, _ = rand.Read(randomBytes)
	return strings.ToUpper(hex.EncodeToString(randomBytes))
}
