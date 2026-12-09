package uconnect

import (
	"bytes"
	"net/http"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The expected signatures were made by py-uconnect's own signer
// (py_uconnect/sigv4.py, 1.0.5) for the same inputs, so the Go port signs
// exactly like the client known to work with the API.
var _ = Describe("signRequest", func() {
	signedAt := time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC)
	exampleCredentials := Credentials{
		AccessKeyID:     "AKIDEXAMPLE",
		SecretAccessKey: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY",
	}

	sign := func(method, target string, header http.Header, body string, credentials Credentials) *http.Request {
		request, err := http.NewRequest(method, target, bytes.NewReader([]byte(body)))
		Expect(err).NotTo(HaveOccurred())
		for name, values := range header {
			request.Header[name] = values
		}
		signRequest(request, []byte(body), credentials, "us-east-1", signedAt)
		return request
	}

	signatureOf := func(request *http.Request) string {
		return strings.SplitN(request.Header.Get("Authorization"), "Signature=", 2)[1]
	}

	It("signs a plain GET like py-uconnect", func() {
		request := sign(http.MethodGet, "https://example.amazonaws.com/", nil, "", exampleCredentials)

		Expect(request.Header.Get("X-Amz-Date")).To(Equal("20150830T123600Z"))
		Expect(request.Header.Get("Authorization")).To(Equal("AWS4-HMAC-SHA256 " +
			"Credential=AKIDEXAMPLE/20150830/us-east-1/execute-api/aws4_request, " +
			"SignedHeaders=host;x-amz-date, " +
			"Signature=0b42ea2cbe5587460c2dc01f388964c0834d1cf82281963872548698c270aeb6"))
		Expect(request.Header.Get("X-Amz-Security-Token")).To(BeEmpty())
	})

	It("sorts and escapes the query like py-uconnect, and leaves other headers unsigned", func() {
		request := sign(http.MethodGet,
			"https://channels.example.com/v4/accounts/fake-uid/vehicles/?stage=ALL&sdp=ALL&brand=ALL&a-=1&a=2&sp%20ace=x%2Fy",
			http.Header{"X-Api-Key": {"k"}}, "", exampleCredentials)

		Expect(signatureOf(request)).To(Equal("b1a68c13382175c658ee073521a86bb13f1867895ec7bf4f5f71b43b5a406f0f"))
		Expect(request.Header.Get("Authorization")).To(ContainSubstring("SignedHeaders=host;x-amz-date,"))
	})

	It("orders a repeated query name by value like py-uconnect", func() {
		request := sign(http.MethodGet, "https://example.amazonaws.com/?b=2&b=1&a=3", nil, "", exampleCredentials)

		Expect(signatureOf(request)).To(Equal("112c3ef4898ba9c7b529a2fb995cf81f218b11e9cab6836f9e2d025e35bbaf67"))
	})

	It("signs a POST body, a non-default port, the session token and other x-amz headers like py-uconnect", func() {
		withToken := exampleCredentials
		withToken.SessionToken = "FAKE/SESSION+TOKEN=="

		request := sign(http.MethodPost,
			"https://channels.example.com:8443/v1/accounts/fake-uid/vehicles/FAKEVIN/remote/",
			http.Header{"X-Amz-Extra": {"  two   spaces "}}, `{"command":"RDL","pinAuth":"t"}`, withToken)

		Expect(request.Header.Get("X-Amz-Security-Token")).To(Equal("FAKE/SESSION+TOKEN=="))
		Expect(request.Header.Get("Authorization")).To(ContainSubstring(
			"SignedHeaders=host;x-amz-date;x-amz-extra;x-amz-security-token,"))
		Expect(signatureOf(request)).To(Equal("381be3870518bd6a53302dc397e8a6db6a09665e9625d61b53be5ddf96024bab"))
	})

	It("treats an empty path as /", func() {
		withPath := sign(http.MethodGet, "https://example.amazonaws.com/", nil, "", exampleCredentials)
		withoutPath := sign(http.MethodGet, "https://example.amazonaws.com", nil, "", exampleCredentials)

		Expect(signatureOf(withoutPath)).To(Equal(signatureOf(withPath)))
	})
})
