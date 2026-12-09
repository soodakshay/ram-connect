package uconnect

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const signingAlgorithm = "AWS4-HMAC-SHA256"

// The vehicle API sits behind AWS API Gateway.
const signingService = "execute-api"

// signRequest adds the AWS Signature Version 4 headers the API gateway
// checks. Like the official web portal (and py-uconnect), it signs the host
// and the x-amz-* headers only.
func signRequest(request *http.Request, body []byte, credentials Credentials, region string, now time.Time) {
	now = now.UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")

	request.Header.Set("X-Amz-Date", amzDate)
	if credentials.SessionToken != "" {
		request.Header.Set("X-Amz-Security-Token", credentials.SessionToken)
	}

	signedHeaders, headerBlock := canonicalHeaders(request)
	canonicalRequest := strings.Join([]string{
		request.Method,
		awsEscape(canonicalPath(request.URL), true),
		canonicalQuery(request.URL.RawQuery),
		headerBlock,
		signedHeaders,
		sha256Hex(body),
	}, "\n")

	scope := dateStamp + "/" + region + "/" + signingService + "/aws4_request"
	stringToSign := strings.Join([]string{signingAlgorithm, amzDate, scope, sha256Hex([]byte(canonicalRequest))}, "\n")
	key := signingKey(credentials.SecretAccessKey, dateStamp, region)
	signature := hex.EncodeToString(hmacSHA256(key, stringToSign))

	request.Header.Set("Authorization", fmt.Sprintf("%s Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		signingAlgorithm, credentials.AccessKeyID, scope, signedHeaders, signature))
}

// canonicalHeaders returns the signed header names and the header block, both
// sorted by lowercase name.
func canonicalHeaders(request *http.Request) (string, string) {
	values := map[string]string{"host": signingHost(request.URL)}
	for name := range request.Header {
		lowerName := strings.ToLower(name)
		if strings.HasPrefix(lowerName, "x-amz-") {
			values[lowerName] = strings.Join(strings.Fields(request.Header.Get(name)), " ")
		}
	}

	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)

	var block strings.Builder
	for _, name := range names {
		block.WriteString(name + ":" + values[name] + "\n")
	}
	return strings.Join(names, ";"), block.String()
}

// signingHost leaves out the default ports, as the gateway does.
func signingHost(target *url.URL) string {
	port := target.Port()
	if port == "" || port == "80" || port == "443" {
		return target.Hostname()
	}
	return target.Hostname() + ":" + port
}

func canonicalPath(target *url.URL) string {
	path := target.EscapedPath()
	if path == "" {
		return "/"
	}
	return path
}

// canonicalQuery sorts the decoded query pairs by name, then value, before
// escaping them, the way py-uconnect does.
func canonicalQuery(rawQuery string) string {
	type queryPair struct{ name, value string }

	parsed, _ := url.ParseQuery(rawQuery)
	pairs := make([]queryPair, 0, len(parsed))
	for name, values := range parsed {
		for _, value := range values {
			pairs = append(pairs, queryPair{name: name, value: value})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].name != pairs[j].name {
			return pairs[i].name < pairs[j].name
		}
		return pairs[i].value < pairs[j].value
	})

	encoded := make([]string, len(pairs))
	for i, pair := range pairs {
		encoded[i] = awsEscape(pair.name, false) + "=" + awsEscape(pair.value, false)
	}
	return strings.Join(encoded, "&")
}

// awsEscape percent-encodes everything but the unreserved characters, and
// the slash when keepSlash is set.
func awsEscape(text string, keepSlash bool) string {
	var escaped strings.Builder
	for _, character := range []byte(text) {
		if isUnreserved(character) || (keepSlash && character == '/') {
			escaped.WriteByte(character)
		} else {
			fmt.Fprintf(&escaped, "%%%02X", character)
		}
	}
	return escaped.String()
}

func isUnreserved(character byte) bool {
	return ('A' <= character && character <= 'Z') || ('a' <= character && character <= 'z') ||
		('0' <= character && character <= '9') || strings.IndexByte("-_.~", character) >= 0
}

func signingKey(secretAccessKey, dateStamp, region string) []byte {
	key := hmacSHA256([]byte("AWS4"+secretAccessKey), dateStamp)
	key = hmacSHA256(key, region)
	key = hmacSHA256(key, signingService)
	return hmacSHA256(key, "aws4_request")
}

func hmacSHA256(key []byte, message string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(message))
	return mac.Sum(nil)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
