package alexa_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net/http"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/alexa"
)

// fakeAmazon is a made-up certificate authority and a signing certificate
// issued by it, standing in for Amazon's.
type fakeAmazon struct {
	roots      *x509.CertPool
	signingKey *rsa.PrivateKey
	chainPEM   []byte
}

func newFakeAmazon(signingName string, notAfter time.Time) fakeAmazon {
	rootKey, err := rsa.GenerateKey(rand.Reader, 2048)
	Expect(err).NotTo(HaveOccurred())
	rootTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Fake Root"},
		NotBefore: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), NotAfter: time.Date(2036, 1, 1, 0, 0, 0, 0, time.UTC),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTemplate, rootTemplate, &rootKey.PublicKey, rootKey)
	Expect(err).NotTo(HaveOccurred())
	root, err := x509.ParseCertificate(rootDER)
	Expect(err).NotTo(HaveOccurred())

	signingKey, err := rsa.GenerateKey(rand.Reader, 2048)
	Expect(err).NotTo(HaveOccurred())
	signingTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: signingName},
		DNSNames:  []string{signingName},
		NotBefore: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), NotAfter: notAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	signingDER, err := x509.CreateCertificate(rand.Reader, signingTemplate, root, &signingKey.PublicKey, rootKey)
	Expect(err).NotTo(HaveOccurred())

	roots := x509.NewCertPool()
	roots.AddCert(root)
	chain := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: signingDER})
	chain = append(chain, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER})...)
	return fakeAmazon{roots: roots, signingKey: signingKey, chainPEM: chain}
}

func (a fakeAmazon) sign(body []byte) string {
	digest := sha256.Sum256(body)
	signature, err := rsa.SignPKCS1v15(rand.Reader, a.signingKey, crypto.SHA256, digest[:])
	Expect(err).NotTo(HaveOccurred())
	return base64.StdEncoding.EncodeToString(signature)
}

// s3 answers every request with one fixed body and counts them.
type s3 struct {
	status  int
	body    []byte
	err     error
	fetches atomic.Int32
}

func (s *s3) RoundTrip(*http.Request) (*http.Response, error) {
	s.fetches.Add(1)
	if s.err != nil {
		return nil, s.err
	}
	return &http.Response{StatusCode: s.status, Body: io.NopCloser(bytes.NewReader(s.body)), Header: http.Header{}}, nil
}

const chainURL = "https://s3.amazonaws.com/echo.api/echo-api-cert.pem"

var _ = Describe("Checking that a request came from Amazon", func() {
	var (
		amazon  fakeAmazon
		storage *s3
		now     time.Time
		checker *alexa.SignatureChecker
		body    []byte
		ctx     context.Context
	)

	BeforeEach(func() {
		amazon = newFakeAmazon("echo-api.amazon.com", time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC))
		storage = &s3{status: http.StatusOK, body: amazon.chainPEM}
		now = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
		checker = alexa.NewSignatureCheckerWithRoots(&http.Client{Transport: storage}, amazon.roots, func() time.Time { return now })
		body = []byte(`{"request":{"type":"LaunchRequest"}}`)
		ctx = context.Background()
	})

	It("takes a request signed with Amazon's certificate, fetching the certificate once", func() {
		Expect(checker.Check(ctx, chainURL, amazon.sign(body), body)).To(Succeed())
		Expect(checker.Check(ctx, chainURL, amazon.sign(body), body)).To(Succeed())

		Expect(storage.fetches.Load()).To(BeEquivalentTo(1))
	})

	It("takes the certificate's URL in another case, with port 443, or with a path that cleans into the folder", func() {
		for _, allowed := range []string{
			"HTTPS://S3.AMAZONAWS.COM/echo.api/echo-api-cert.pem",
			"https://s3.amazonaws.com:443/echo.api/echo-api-cert.pem",
			"https://s3.amazonaws.com/echo.api/../echo.api/echo-api-cert.pem",
		} {
			Expect(checker.Check(ctx, allowed, amazon.sign(body), body)).To(Succeed(), allowed)
		}
	})

	DescribeTable("turns away a certificate from anywhere but Amazon's folder, without fetching it",
		func(otherURL string) {
			err := checker.Check(ctx, otherURL, amazon.sign(body), body)

			Expect(err).To(MatchError(alexa.ErrNotFromAmazon))
			Expect(storage.fetches.Load()).To(BeZero())
		},
		Entry("plain http", "http://s3.amazonaws.com/echo.api/echo-api-cert.pem"),
		Entry("another host", "https://notamazon.com/echo.api/echo-api-cert.pem"),
		Entry("another port", "https://s3.amazonaws.com:563/echo.api/echo-api-cert.pem"),
		Entry("another folder", "https://s3.amazonaws.com/EcHo.aPi/echo-api-cert.pem"),
		Entry("a path that climbs out", "https://s3.amazonaws.com/echo.api/../invalid.path/echo-api-cert.pem"),
		Entry("a URL that doesn't parse", "https://s3.amazonaws.com/%zz"),
	)

	It("turns away a body that isn't the one signed", func() {
		signature := amazon.sign(body)

		err := checker.Check(ctx, chainURL, signature, []byte(`{"request":{"type":"IntentRequest"}}`))

		Expect(err).To(MatchError(alexa.ErrNotFromAmazon))
	})

	DescribeTable("turns away a signature that's missing or not base64",
		func(signature string) {
			Expect(checker.Check(ctx, chainURL, signature, body)).To(MatchError(alexa.ErrNotFromAmazon))
		},
		Entry("missing", ""),
		Entry("not base64", "%%%"),
	)

	It("turns away a certificate that has run out", func() {
		now = time.Date(2027, 7, 1, 0, 0, 0, 0, time.UTC)

		Expect(checker.Check(ctx, chainURL, amazon.sign(body), body)).To(MatchError(alexa.ErrNotFromAmazon))
	})

	It("turns away a certificate for another name", func() {
		other := newFakeAmazon("echo-api.example.com", time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC))
		storage.body = other.chainPEM
		checker = alexa.NewSignatureCheckerWithRoots(&http.Client{Transport: storage}, other.roots, func() time.Time { return now })

		Expect(checker.Check(ctx, chainURL, other.sign(body), body)).To(MatchError(alexa.ErrNotFromAmazon))
	})

	It("turns away a certificate no trusted root issued", func() {
		checker = alexa.NewSignatureCheckerWithRoots(&http.Client{Transport: storage}, x509.NewCertPool(), func() time.Time { return now })

		Expect(checker.Check(ctx, chainURL, amazon.sign(body), body)).To(MatchError(alexa.ErrNotFromAmazon))
	})

	It("turns away a signing certificate whose key isn't RSA", func() {
		roots, chain := ecdsaAmazon()
		storage.body = chain
		checker = alexa.NewSignatureCheckerWithRoots(&http.Client{Transport: storage}, roots, func() time.Time { return now })

		Expect(checker.Check(ctx, chainURL, "AAAA", body)).To(MatchError(alexa.ErrNotFromAmazon))
	})

	DescribeTable("turns away an answer from S3 that isn't a certificate",
		func(answer []byte) {
			storage.body = answer

			Expect(checker.Check(ctx, chainURL, amazon.sign(body), body)).To(MatchError(alexa.ErrNotFromAmazon))
		},
		Entry("nothing", []byte("not a certificate")),
		Entry("a broken certificate", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("broken")})),
	)

	It("says when S3 can't be reached or doesn't have the certificate, naming only the host", func() {
		storage.err = errors.New("connection refused")
		err := checker.Check(ctx, chainURL, amazon.sign(body), body)
		Expect(err).To(MatchError(ContainSubstring("from s3.amazonaws.com")))
		Expect(err.Error()).NotTo(ContainSubstring("echo-api-cert.pem"))

		storage.err = nil
		storage.status = http.StatusForbidden
		Expect(checker.Check(ctx, chainURL, amazon.sign(body), body)).To(MatchError(ContainSubstring("HTTP 403")))
	})

	It("doesn't follow a redirect away from Amazon's folder", func() {
		checker = alexa.NewSignatureCheckerWithRoots(&http.Client{Transport: redirecting{}}, amazon.roots, func() time.Time { return now })

		Expect(checker.Check(ctx, chainURL, amazon.sign(body), body)).To(MatchError(ContainSubstring("HTTP 302")))
	})

	It("says when S3's answer breaks off", func() {
		storage.body = nil
		checker = alexa.NewSignatureCheckerWithRoots(&http.Client{Transport: brokenBody{}}, amazon.roots, func() time.Time { return now })

		Expect(checker.Check(ctx, chainURL, amazon.sign(body), body)).To(MatchError(ContainSubstring("reading Amazon's certificate")))
	})

	It("checks against the system's roots outside specs, refusing a made-up root", func() {
		real := alexa.NewSignatureChecker(&http.Client{Transport: storage}, func() time.Time { return now })

		Expect(real.Check(ctx, chainURL, amazon.sign(body), body)).To(MatchError(alexa.ErrNotFromAmazon))
	})
})

// ecdsaAmazon is a made-up root with a signing certificate whose key is
// ECDSA, which Amazon doesn't use.
func ecdsaAmazon() (*x509.CertPool, []byte) {
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	Expect(err).NotTo(HaveOccurred())
	rootTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Fake Root"},
		NotBefore: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), NotAfter: time.Date(2036, 1, 1, 0, 0, 0, 0, time.UTC),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTemplate, rootTemplate, &rootKey.PublicKey, rootKey)
	Expect(err).NotTo(HaveOccurred())
	root, err := x509.ParseCertificate(rootDER)
	Expect(err).NotTo(HaveOccurred())
	signingTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2), DNSNames: []string{"echo-api.amazon.com"},
		NotBefore: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), NotAfter: time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	signingDER, err := x509.CreateCertificate(rand.Reader, signingTemplate, root, &rootKey.PublicKey, rootKey)
	Expect(err).NotTo(HaveOccurred())
	roots := x509.NewCertPool()
	roots.AddCert(root)
	return roots, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: signingDER})
}

// redirecting sends the certificate request somewhere else, once.
type redirecting struct{}

func (redirecting) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL.Host != "s3.amazonaws.com" {
		return nil, errors.New("followed the redirect")
	}
	header := http.Header{"Location": []string{"https://attacker.example/cert.pem"}}
	return &http.Response{StatusCode: http.StatusFound, Body: io.NopCloser(bytes.NewReader(nil)), Header: header, Request: request}, nil
}

type brokenBody struct{}

func (brokenBody) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(failingReader{}), Header: http.Header{}}, nil
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("connection reset")
}
